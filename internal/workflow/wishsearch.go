package workflow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// What a wish is compared with (REQ-881, AC-881.4). The intake used to get every
// open criterion of the project (requests.criteria, 77,000 characters on the
// measured merge) and found each wish "already captured" in it. Now it gets, per
// typed message, the issues, ideas and pains the project's search finds for it
// (by words and, where an embedding server is configured, by meaning), and the
// issues the turns of the message worked on themselves. The same searches are
// read tools of an own prompt (issue.search, idea.search, pain.search).

// writeRef reads the entry a line of SessionText.Writes names.
var writeRef = regexp.MustCompile(`^(REQ|IDEA|PAIN|KN|AC)-(\d+)`)

// WishesRelatedInput is the input of the intake that holds the candidates.
const WishesRelatedInput = "wishes.related"

// Bounds of the candidates.
const (
	maxWishQueries       = 24
	wishIssuesPerQuery   = 3
	wishIdeasPerQuery    = 2
	wishPainsPerQuery    = 2
	maxWishIssues        = 15
	maxWishIdeas         = 10
	maxWishPains         = 10
	maxWishCriteria      = 15
	wishQueryRunes       = 300
	shortMessageRunes    = 40
	wishContextRunes     = 200
	maxSearchToolResults = 10
)

// wishQueries are the texts the candidates are searched with: each typed
// message, and for a short one ("machen", "2.") the agent's proposal before it,
// which is where the wish stands.
func wishQueries(sessions []SessionText) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range sessions {
		for i, m := range s.Messages {
			q := cutRunes(strings.TrimSpace(m), wishQueryRunes)
			if utf8.RuneCountInString(q) < shortMessageRunes && i < len(s.Previous) {
				q = strings.TrimSpace(q + " " + cutRunes(s.Previous[i], wishContextRunes))
			}
			if q == "" || seen[q] {
				continue
			}
			seen[q] = true
			out = append(out, q)
			if len(out) == maxWishQueries {
				return out
			}
		}
	}
	return out
}

// wishesRelated is the input wishes.related: the issues of the package and of
// the turns read, then what the search finds for each message, every entry as
// far as every member of the project reads it.
func (a *assembler) wishesRelated(ctx context.Context) string {
	sessions := a.sessions()
	if len(sessions) == 0 || a.pa == nil {
		return ""
	}
	var issues []int64
	seenIssue := map[int64]bool{}
	addIssue := func(id int64) {
		if id > 0 && !seenIssue[id] && len(issues) < maxWishIssues && a.membersReadRequest(id) {
			seenIssue[id] = true
			issues = append(issues, id)
		}
	}
	t := a.target()
	for id := range t.members {
		addIssue(id)
	}
	var ideas []idea.Idea
	var pains []pain.Pain
	seenIdea, seenPain := map[int64]bool{}, map[int64]bool{}
	// First what the sessions recorded themselves in these turns: the likeliest
	// place a wish is already captured.
	var recorded []string
	for _, s := range sessions {
		for _, id := range s.Worked {
			addIssue(id)
		}
		for _, line := range s.Writes {
			m := writeRef.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n, _ := strconv.ParseInt(m[2], 10, 64)
			switch m[1] {
			case "REQ":
				addIssue(n)
				continue
			case "IDEA":
				seenIdea[n] = true
			case "PAIN":
				seenPain[n] = true
			}
			if !slices.Contains(recorded, line) {
				recorded = append(recorded, line)
			}
		}
	}
	for _, q := range wishQueries(sessions) {
		if ctx.Err() != nil {
			break
		}
		for _, id := range a.searchIssues(ctx, q, wishIssuesPerQuery) {
			addIssue(id)
		}
		for _, i := range a.searchIdeas(q, wishIdeasPerQuery) {
			if !seenIdea[i.ID] && len(ideas) < maxWishIdeas {
				seenIdea[i.ID] = true
				ideas = append(ideas, i)
			}
		}
		for _, p := range a.searchPains(q, wishPainsPerQuery) {
			if !seenPain[p.ID] && len(pains) < maxWishPains {
				seenPain[p.ID] = true
				pains = append(pains, p)
			}
		}
	}
	var b strings.Builder
	for _, line := range recorded {
		b.WriteString(line + "\n")
	}
	for _, id := range issues {
		d, err := a.st.RequestByID(id)
		if err != nil || d.Request.State == "dropped" {
			continue
		}
		fmt.Fprintf(&b, "REQ-%d [%s] %s\n", d.Request.ID, d.Request.State, cut(oneLine(d.Request.Title), 200))
		for n, c := range d.Criteria {
			if n == maxWishCriteria {
				fmt.Fprintf(&b, "  (%d more criteria: issue.read REQ-%d)\n", len(d.Criteria)-n, d.Request.ID)
				break
			}
			fmt.Fprintf(&b, "  AC-%d.%d [%s] %s\n", d.Request.ID, c.Number, c.State, cut(oneLine(c.Description), 240))
		}
	}
	for _, i := range ideas {
		fmt.Fprintf(&b, "IDEA-%d [%s] %s — %s\n", i.ID, idea.EffectivePhase(i.State, i.Phase), cut(oneLine(i.Title), 200), cut(oneLine(i.Body), 200))
	}
	for _, p := range pains {
		fmt.Fprintf(&b, "PAIN-%d [%s] %s — %s\n", p.ID, p.State, cut(oneLine(p.Title), 200), cut(oneLine(p.Body), 200))
	}
	return strings.TrimSpace(b.String())
}

// searchIssues finds issues of the project for a text, by the hybrid search of
// the store, read with the run's rights and kept as far as every member reads
// them.
func (a *assembler) searchIssues(ctx context.Context, q string, k int) []int64 {
	if a.pa == nil || strings.TrimSpace(q) == "" {
		return nil
	}
	page, err := a.st.SearchRequestsWithContext(ctx, a.pa.RequestFilter(requestdomain.SearchFilter{Scope: scope.Axes{Project: a.run.Project}, Query: q, Limit: 2 * k}), store.SearchAuto)
	if err != nil {
		return nil
	}
	var out []int64
	for _, h := range page.Results {
		if h.Request.Scope.Project != a.run.Project || h.Request.State == "dropped" || !a.membersReadRequest(h.Request.ID) {
			continue
		}
		out = append(out, h.Request.ID)
		if len(out) == k {
			break
		}
	}
	return out
}

func (a *assembler) searchIdeas(q string, k int) []idea.Idea {
	if a.pa == nil || strings.TrimSpace(q) == "" {
		return nil
	}
	list, err := a.pa.SearchIdeas(idea.Filter{Project: a.run.Project, State: "all", Query: q, Limit: 2 * k})
	if err != nil {
		return nil
	}
	var out []idea.Idea
	for _, i := range list {
		if a.membersReadIdea(i) {
			out = append(out, i)
		}
		if len(out) == k {
			break
		}
	}
	return out
}

func (a *assembler) searchPains(q string, k int) []pain.Pain {
	if a.pa == nil || strings.TrimSpace(q) == "" {
		return nil
	}
	list, err := a.pa.SearchPains(pain.Filter{Project: a.run.Project, State: "all", Query: q, Limit: 2 * k})
	if err != nil {
		return nil
	}
	var out []pain.Pain
	for _, p := range list {
		if a.membersReadPain(p) {
			out = append(out, p)
		}
		if len(out) == k {
			break
		}
	}
	return out
}

// The read tools over the same searches.

func searchQuery(in toolArgs) (string, error) {
	q := cut(strings.TrimSpace(in.Query), 200)
	if q == "" {
		return "", errors.New("query is empty")
	}
	return q, nil
}

func toolIssueSearch(ctx context.Context, tb *Toolbox, in toolArgs) (string, error) {
	q, err := searchQuery(in)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, id := range tb.asm.searchIssues(ctx, q, maxSearchToolResults) {
		d, err := tb.asm.st.RequestByID(id)
		if err != nil {
			continue
		}
		open := 0
		for _, c := range d.Criteria {
			if c.State == "open" {
				open++
			}
		}
		lines = append(lines, fmt.Sprintf("REQ-%d [%s, %d open criteria] %s", d.Request.ID, d.Request.State, open, cut(oneLine(d.Request.Title), 200)))
	}
	if len(lines) == 0 {
		return "no issues found", nil
	}
	return strings.Join(lines, "\n"), nil
}

func toolIdeaSearch(_ context.Context, tb *Toolbox, in toolArgs) (string, error) {
	q, err := searchQuery(in)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, i := range tb.asm.searchIdeas(q, maxSearchToolResults) {
		lines = append(lines, fmt.Sprintf("IDEA-%d [%s] %s — %s", i.ID, idea.EffectivePhase(i.State, i.Phase), cut(oneLine(i.Title), 200), cut(oneLine(i.Body), 200)))
	}
	if len(lines) == 0 {
		return "no ideas found", nil
	}
	return strings.Join(lines, "\n"), nil
}

func toolPainSearch(_ context.Context, tb *Toolbox, in toolArgs) (string, error) {
	q, err := searchQuery(in)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, p := range tb.asm.searchPains(q, maxSearchToolResults) {
		lines = append(lines, fmt.Sprintf("PAIN-%d [%s] %s — %s", p.ID, p.State, cut(oneLine(p.Title), 200), cut(oneLine(p.Body), 200)))
	}
	if len(lines) == 0 {
		return "no pains found", nil
	}
	return strings.Join(lines, "\n"), nil
}
