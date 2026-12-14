package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The chronicle block (REQ-836): after a merge into a followed branch it writes
// one entry of the repository's story, and, when a work package of three
// requests or more is merged (or a person starts the run as a chapter), one
// chapter that sums up the entries since the last one.
//
// What it may name is not up to the model. The references an entry carries are
// FEAT-n, PKG-n and PR#n; the machine puts together the ones that exist and that
// every member reads (chronicle.context), the block keeps only those from the
// model's answer, and the gate checks again that each exists in the project.
// The pull request and its package are added by the block itself, since the entry
// is about them. The text is model text from foreign text (a pull request from
// GitHub), and the chronicle is a small newsletter: the gate applies it at once and those who
// follow the repository get it (KN-5766). Only what came from a private session waits for its
// owner. An owner edits an entry or takes it back.
// The text names features and packages by number, never by title (numbersOnly).

// ChronicleName is the block of the chronicle.
const ChronicleName = "ghosttree/chronicle"

// ChronicleRefPrefix starts the ref of a result that wrote a chronicle entry.
const ChronicleRefPrefix = "chronicle:"

// ChapterMinRequests is how many requests a merged package has to hold for the
// merge to close a chapter.
const ChapterMinRequests = 3

//go:embed prompts/chronicle.txt
var promptChronicle string

// ChronicleData is what the machine assembled for the chronicle block.
type ChronicleData struct {
	Branch string
	PR     int64
	// Allowed are the references the run may name, by form (FEAT-n, PKG-n, PR#n),
	// with what they are called, as every member reads it.
	Allowed map[string]string
	// Fixed are the references the block adds itself: the pull request and its package.
	Fixed []string
	// Requests is how many requests the package of the pull request holds that
	// the members read; Chapter says a chapter is due.
	Requests int
	Chapter  bool
	// Recent are the entries of the branch since its last chapter, oldest first.
	Recent []store.ChronicleEntryRow
	// Have: the branch already has an entry for this pull request.
	Have bool
	// Hidden are further objects the text may not name by title, by reference (KN-n): what
	// readers of the chronicle, guests included, may not be able to read.
	Hidden map[string]string
}

// ChronicleAnswer is the JSON object the prompt asks for.
type chronicleText struct {
	Headline string   `json:"headline"`
	Body     string   `json:"body"`
	Refs     []string `json:"refs"`
	Open     []string `json:"open_after"`
	Evidence []string `json:"evidence"`
}

// Chronicle is the block behind ChronicleName.
var Chronicle = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Data == nil || in.Data.Chronicle == nil {
		return store.WorkflowRunOutcome{}, errNoDefinition
	}
	cd := in.Data.Chronicle
	if cd.Branch == "" {
		return done("", "", "no target branch in the event; nothing written"), nil
	}
	if cd.Have && !cd.Chapter {
		return done("", "", fmt.Sprintf("PR #%d is already in the chronicle of %s, or proposed and waiting; nothing written", cd.PR, cd.Branch)), nil
	}
	task := promptChronicle
	if cd.Chapter {
		task += "\n\nA chapter is due: fill \"chapter\" as well, from the input chronicle.recent and this merge."
	} else {
		task += "\n\nNo chapter is due: leave \"chapter\" null."
	}
	var ans struct {
		Entry   *chronicleText `json:"entry"`
		Chapter *chronicleText `json:"chapter"`
	}
	prompt, answer, err := callJSON(ctx, in, task, &ans)
	if err != nil {
		return store.WorkflowRunOutcome{Inputs: prompt, Output: answer}, err
	}
	dropped := 0
	if ans.Entry != nil && !cd.Have {
		refs, n := cd.keepRefs(ans.Entry.Refs)
		dropped += n
		in.Propose(Result{Kind: ResultChronicle, Type: store.ChronicleEntry, Title: LimitHeadline(cd.numbersOnly(ans.Entry.Headline)), Body: LimitSentences(cd.numbersOnly(ans.Entry.Body)),
			Refs: append(append([]string{}, cd.Fixed...), refs...), Open: cd.numbersOnlyAll(limitOpen(ans.Entry.Open)), Branch: cd.Branch, PR: cd.PR, Evidence: ans.Entry.Evidence})
	}
	if ans.Chapter != nil && cd.Chapter {
		refs := chapterRefs(cd.Recent)
		for _, r := range cd.Fixed {
			if !hasStr(refs, r) {
				refs = append(refs, r)
			}
		}
		in.Propose(Result{Kind: ResultChronicle, Type: store.ChronicleChapter, Title: LimitHeadline(cd.numbersOnly(ans.Chapter.Headline)), Body: LimitSentences(cd.numbersOnly(ans.Chapter.Body)),
			Refs: refs, Open: cd.numbersOnlyAll(limitOpen(ans.Chapter.Open)), Branch: cd.Branch, PR: cd.PR, Evidence: ans.Chapter.Evidence})
	}
	text := "entry for " + cd.Branch
	if cd.Chapter {
		text += " and a chapter"
	}
	if dropped > 0 {
		text += fmt.Sprintf("; %d invented references dropped", dropped)
	}
	return done(prompt, answer, text), nil
})

// numbersOnly replaces the title of a feature or package, where the text repeats it, with its
// number. The model reads the titles in the context; the entry is read by people who may not
// read the object, and a number tells them nothing they could not guess.
func (d *ChronicleData) numbersOnly(text string) string {
	type pair struct{ ref, label string }
	var list []pair
	for ref, label := range d.Allowed {
		if strings.HasPrefix(ref, "PR#") || len([]rune(label)) < 3 || label == "work package" {
			continue
		}
		list = append(list, pair{ref, label})
	}
	for ref, label := range d.Hidden {
		if len([]rune(label)) >= 3 {
			list = append(list, pair{ref, label})
		}
	}
	// Longer titles first, so that a title that contains another is replaced whole.
	sort.Slice(list, func(i, j int) bool { return len(list[i].label) > len(list[j].label) })
	for _, p := range list {
		// Only at word boundaries: a title is not cut out of the middle of a longer word.
		re := regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(p.label) + `($|[^\p{L}\p{N}_])`)
		// Two titles side by side share their boundary, so a second pass takes the other.
		for i := 0; i < 2; i++ {
			text = re.ReplaceAllString(text, "${1}"+p.ref+"${2}")
		}
	}
	return text
}

func (d *ChronicleData) numbersOnlyAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = d.numbersOnly(s)
	}
	return out
}

// keepRefs keeps the references of an answer that the run may name, once each,
// and says how many it dropped.
func (d *ChronicleData) keepRefs(in []string) (kept []string, dropped int) {
	for _, r := range in {
		r = normalizeRef(r)
		switch {
		case !store.ChronicleRefOK(r) || d.Allowed[r] == "":
			dropped++
		case !hasStr(kept, r) && !hasStr(d.Fixed, r):
			kept = append(kept, r)
		}
	}
	return kept, dropped
}

// normalizeRef reads "feat 5", "FEAT-05", "PR #12" and "pr#12" as FEAT-5 and PR#12.
func normalizeRef(r string) string {
	r = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(r), " ", ""))
	for _, p := range []string{"FEAT", "PKG"} {
		if n, ok := strings.CutPrefix(r, p); ok {
			if v, err := strconv.ParseInt(strings.TrimPrefix(n, "-"), 10, 64); err == nil && v > 0 {
				return fmt.Sprintf("%s-%d", p, v)
			}
		}
	}
	if n, ok := strings.CutPrefix(r, "PR"); ok {
		if v, err := strconv.ParseInt(strings.TrimPrefix(n, "#"), 10, 64); err == nil && v > 0 {
			return fmt.Sprintf("PR#%d", v)
		}
	}
	return r
}

func hasStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// chapterRefs are the references of the entries a chapter sums up, once each.
func chapterRefs(entries []store.ChronicleEntryRow) []string {
	var out []string
	for _, e := range entries {
		for _, r := range e.Refs {
			if !hasStr(out, r) {
				out = append(out, r)
			}
		}
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

// LimitHeadline shortens a headline to the limit at a word, with an ellipsis,
// and puts it on one line.
func LimitHeadline(s string) string {
	s = oneLine(s)
	if utf8.RuneCountInString(s) <= store.ChronicleHeadlineMax {
		return s
	}
	r := []rune(s)[:store.ChronicleHeadlineMax-1]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > store.ChronicleHeadlineMax/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// LimitSentences keeps the first sentences of a text, as many as an entry may have.
func LimitSentences(s string) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	for store.ChronicleSentences(s) > store.ChronicleSentenceMax {
		// Cut at the last sentence stop that is left.
		cut := -1
		for i := len(s) - 2; i > 0; i-- {
			if (s[i] == '.' || s[i] == '!' || s[i] == '?') && s[i+1] == ' ' {
				cut = i + 1
				break
			}
		}
		if cut < 0 {
			break
		}
		s = strings.TrimSpace(s[:cut])
	}
	if utf8.RuneCountInString(s) > store.ChronicleBodyRunes {
		r := []rune(s)[:store.ChronicleBodyRunes-1]
		s = strings.TrimSpace(string(r)) + "…"
	}
	return s
}

func limitOpen(in []string) []string {
	var out []string
	for _, o := range in {
		o = oneLine(o)
		if o == "" {
			continue
		}
		if utf8.RuneCountInString(o) > store.ChronicleOpenRunes {
			o = strings.TrimSpace(string([]rune(o)[:store.ChronicleOpenRunes-1])) + "…"
		}
		out = append(out, o)
		if len(out) == store.ChronicleOpenMax {
			break
		}
	}
	return out
}

// validChronicle is the gate's own check of a chronicle result: the limits of the
// text, and that every reference exists in the project. The block has dropped
// what the model invented; this stands behind it, since a result may also come
// from a prompt of a team.
func validChronicle(st *store.Store, project string, r Result) string {
	if r.Type != store.ChronicleEntry && r.Type != store.ChronicleChapter {
		return store.ResultInvalid
	}
	if strings.TrimSpace(r.Branch) == "" || store.CheckChronicleText(r.Title, r.Body, r.Open) != nil {
		return store.ResultInvalid
	}
	// An owner took this entry back: it is not written again (a tombstone, KN-5766).
	if r.PR > 0 && st.ChronicleWithdrawn(project, r.Branch, r.PR, r.Type) {
		return store.ResultBadTarget
	}
	for _, ref := range r.Refs {
		n, err := strconv.ParseInt(strings.TrimLeft(ref, "FEATPKGR-#"), 10, 64)
		if !store.ChronicleRefOK(ref) || err != nil {
			return store.ResultBadTarget
		}
		ok := false
		switch {
		case strings.HasPrefix(ref, "FEAT-"):
			p, found := st.FeatureProjectOf(n)
			ok = found && p == project
		case strings.HasPrefix(ref, "PKG-"):
			p, err := st.PackageRef(n)
			ok = err == nil && p == project
		default:
			ok = st.ChroniclePRExists(project, n)
		}
		if !ok {
			return store.ResultBadTarget
		}
	}
	return ""
}

// chronicleNote is the title and the body of the entry on the review page that
// stands for a chronicle result a person has to accept.
func chronicleNote(r Result) (title, body string) {
	what := "Chronik"
	if r.Type == store.ChronicleChapter {
		what = "Kapitel"
	}
	title = fmt.Sprintf("%s%s? %s: %s", ResultTitlePrefix, what, r.Branch, r.Title)
	body = r.Body
	if len(r.Refs) > 0 {
		body += "\n\nVerweise: " + strings.Join(r.Refs, ", ")
	}
	if len(r.Open) > 0 {
		body += "\n\nOffen danach:\n- " + strings.Join(r.Open, "\n- ")
	}
	return title, body
}

// applyChronicle writes the entry. It is not marked "automatic, unchecked", since the chronicle
// is published without an acceptance (KN-5766); the mark stays for old rows.
func (w writer) applyChronicle(r Result, _ int64) (string, error) {
	if w.run.DryRun {
		return "", errDryRunWrite
	}
	id, err := w.st.InsertChronicle(store.ChronicleEntryRow{Project: w.run.Project, Branch: r.Branch, Kind: r.Type, Headline: r.Title, Body: r.Body, Refs: r.Refs,
		OpenAfter: r.Open, PR: r.PR, RunID: w.run.ID})
	if err != nil {
		return "", err
	}
	return ChronicleRefPrefix + strconv.FormatInt(id, 10), nil
}

// chronicle assembles the inputs of the chronicle block with the rights of the
// account the run acts for, and the typed data the block decides on.
func (a *assembler) chronicle() *ChronicleData {
	if a.loaded["chronicle"] {
		return a.data.Chronicle
	}
	a.loaded["chronicle"] = true
	pr := a.pr()
	if pr == nil || a.pa == nil {
		return nil
	}
	cd := &ChronicleData{Branch: strings.TrimSpace(pr.Base), PR: pr.Number, Allowed: map[string]string{}}
	if cd.Branch == "" {
		cd.Branch = strings.TrimSpace(a.ev.Data["base"])
	}
	project := a.run.Project
	known := pr.Known || a.st.ChroniclePRExists(project, pr.Number)
	if known {
		cd.Allowed[fmt.Sprintf("PR#%d", pr.Number)] = "pull request"
		cd.Fixed = append(cd.Fixed, fmt.Sprintf("PR#%d", pr.Number))
	}
	// The package of the pull request, with the name only where every member may read it
	// (PackageNameView: a name that is a branch name stays out) and only the requests the
	// members read.
	if d, err := a.st.PackageForPR(project, pr.Number); err == nil && d.Project == project {
		if list, err := a.pa.PackagesOfProject(project, ""); err == nil {
			for _, s := range list {
				if s.ID != d.ID {
					continue
				}
				ref := fmt.Sprintf("PKG-%d", d.ID)
				name := ""
				if s.Name != s.Branch && s.Branch == a.pa.DefaultBranch(project) {
					name = s.Name
				}
				cd.Allowed[ref] = name
				if name == "" {
					cd.Allowed[ref] = "work package"
				}
				cd.Fixed = append(cd.Fixed, ref)
				for _, m := range d.Members {
					if a.membersReadRequest(m.RequestID) {
						cd.Requests++
					}
				}
			}
		}
	}
	if checks, err := a.pa.FeatureChecklist(project, pr.Number); err == nil {
		for _, c := range checks {
			cd.Allowed[fmt.Sprintf("FEAT-%d", c.Feature)] = c.Name
		}
	}
	// The titles of the entries written on the pull request: named by number only.
	cd.Hidden = map[string]string{}
	for _, k := range pr.Knowledge {
		cd.Hidden[fmt.Sprintf("KN-%d", k.ID)] = k.Title
	}
	cd.Chapter = a.ev.Data["chapter"] == "1" || cd.Requests >= ChapterMinRequests
	// An owner took the entry of this pull request back: a rerun does not publish it again.
	if a.st.ChronicleWithdrawn(project, cd.Branch, pr.Number, store.ChronicleEntry) {
		cd.Have = true
	}
	if a.st.ChronicleWithdrawn(project, cd.Branch, pr.Number, store.ChronicleChapter) {
		cd.Chapter = false
	}
	if e, err := a.st.ChronicleList(project, store.ChronicleFilter{Branch: cd.Branch, Limit: 500}); err == nil {
		for _, x := range e {
			switch {
			case x.PR != pr.Number:
			case x.Kind == store.ChronicleEntry:
				cd.Have = true
			case x.Kind == store.ChronicleChapter:
				// This merge closed a chapter already: a second run does not write another.
				cd.Chapter = false
			}
		}
	}
	// A proposal that still waits for a person counts like an entry: a rerun for the same pull
	// request does not pile up a second one.
	if open, err := a.st.OpenWorkflowResultsOfKind(project, ResultChronicle); err == nil {
		for _, res := range open {
			var r Result
			if json.Unmarshal([]byte(res.Payload), &r) != nil || r.PR != pr.Number || r.Branch != cd.Branch {
				continue
			}
			if r.Type == store.ChronicleChapter {
				cd.Chapter = false
			} else {
				cd.Have = true
			}
		}
	}
	if cd.Chapter {
		cd.Recent, _ = a.st.ChronicleSinceChapter(project, cd.Branch, 60)
	}
	a.data.Chronicle = cd
	return cd
}

// chronicleValue is the text of the two assembled inputs of the block.
func (a *assembler) chronicleValue(name string) (string, bool) {
	cd := a.chronicle()
	if cd == nil {
		return "", false
	}
	var b strings.Builder
	switch name {
	case "chronicle.context":
		fmt.Fprintf(&b, "branch: %s\nPR#%d merged into %s\n", cd.Branch, cd.PR, cd.Branch)
		if cd.Requests > 0 {
			fmt.Fprintf(&b, "requests in the package: %d\n", cd.Requests)
		}
		var refs []string
		for r := range cd.Allowed {
			refs = append(refs, r)
		}
		sortRefs(refs)
		for _, r := range refs {
			switch label := cd.Allowed[r]; {
			case strings.HasPrefix(r, "PR#"):
			default:
				fmt.Fprintf(&b, "%s \"%s\"\n", r, label)
			}
		}
		fmt.Fprintf(&b, "references you may name: %s\n", strings.Join(refs, ", "))
	case "chronicle.recent":
		if !cd.Chapter {
			return "", false
		}
		for _, e := range cd.Recent {
			fmt.Fprintf(&b, "[%s] %s", e.CreatedAt[:10], e.Headline)
			if e.Body != "" {
				b.WriteString(" — " + cut(oneLine(e.Body), 400))
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String()), true
}

func sortRefs(refs []string) {
	rank := func(r string) int {
		switch {
		case strings.HasPrefix(r, "PR#"):
			return 0
		case strings.HasPrefix(r, "PKG-"):
			return 1
		}
		return 2
	}
	for i := 1; i < len(refs); i++ {
		for j := i; j > 0 && (rank(refs[j]) < rank(refs[j-1]) || (rank(refs[j]) == rank(refs[j-1]) && refs[j] < refs[j-1])); j-- {
			refs[j], refs[j-1] = refs[j-1], refs[j]
		}
	}
}
