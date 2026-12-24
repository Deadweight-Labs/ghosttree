package web

import (
	"context"
	"github.com/Deadweight-Labs/ghosttree/internal/actor"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/query"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Features in der Oberfläche (REQ-599, REQ-612): der Reiter „Features“ eines
// Repositorys mit der Liste, die Seite eines Features unter
// /ui/{org}/{repo}/features/{n} und die Kurzform /ui/f/{n}. Alles liest, was
// die Store-Funktionen dem Betrachter geben; ein Feature eines fremden Projekts
// ist hier so unbekannt wie eines, das es nicht gibt.

// featureListMax begrenzt die Liste; mehr Features hat kein Projekt.
const featureListMax = 200

var featureStateTone = map[string]string{feature.Active: "p-ok", feature.Retired: "p-mute"}

var featureStateKeys = map[string]string{feature.Active: "features.state.active", feature.Retired: "features.state.retired"}

// featureUsage nennt die vier Wege der Bedienung in der Reihenfolge der Seite.
var featureUsage = []struct{ Key, Label string }{
	{"cli", "features.usage.cli"}, {"mcp", "features.usage.mcp"}, {"api", "features.usage.api"}, {"ui", "features.usage.ui"},
}

type featuresView struct {
	Q, Base        string
	Tabs           []issueStateTab
	Menus          []issueMenu
	Unsupported    []string
	Rows           []uiRow
	Empty, NoMatch bool
	EmptyKey       string
	ClearHref      string
	// Gap lists the done issues no feature mentions (PAIN-89); nil for anyone
	// who is not a lead. A lead with nothing to list gets the one empty line.
	Gap *featureGap
	// Bar holds the button that makes a feature, Form the form behind it (lead only).
	Bar     manageBar
	Form    *featureForm
	NewHref string
}

// featureGap is the short list under the features of a lead.
type featureGap struct {
	Rows  []uiRow
	Count int
}

// featureGapShown is how many of those issues the tab lists.
const featureGapShown = 8

// featureAreaLine is one area of a feature: a folder or a single file. Icon is
// the folder or the file icon, Href the tree or the blob page of the code.
type featureAreaLine struct{ Path, Href, Icon string }

type featureRef struct{ Num, Title, Brief, Href string }

type featurePR struct{ Text, Title, Href string }

type featureView struct {
	// First is the head of the bubble that opens the timeline.
	First               firstHead
	ID                  int64
	Name, Summary       string
	State, StateLabel   string
	Tone                string
	Revision            int
	Person, Age         string
	Blocks              []bodyBlock
	Limits              []bodyBlock
	Usage               []featureUsageLine
	Areas               []featureAreaLine
	Reason              string
	Items               []tlItem
	Ideas, Origin, Reqs []featureRef
	Knowledge, Pains    []featureRef
	PRs                 []featurePR
	People              []string
	// Bar, Form and the rest are the lead's part: edit, link and unlink (REQ-712).
	Bar      manageBar
	Form     *featureForm
	Result   *requestResult
	Unlinks  []featureLinkOption
	EditHref string
	// LinkHref opens the link panel, Self is the page, Panel the panel the address asks for.
	LinkHref, Self, Panel string
	Base                  string
	// RelAffects and RelOrigin are the two relations the link form offers.
	RelAffects, RelOrigin string
	// Adopt: agents do not get the text, and the viewer may take it over.
	Adopt bool
}

type featureUsageLine struct {
	Label  string
	Blocks []bodyBlock
}

// registerNewPages hängt die Seiten dieser Datei, der Maschinen und der Werkstatt
// an den Router. Die Routen stehen in newWebRoutes (web_neu.go).
func (a *app) registerNewPages(mux *http.ServeMux) {
	a.handle(mux, "GET /ui/f/{n}", a.requirePerson(http.HandlerFunc(a.featureShort)))
	a.registerMachinePages(mux)
	a.registerWorkshopPages(mux)
	a.registerTaskPages(mux)
}

// featureListSpec is what the search field of the feature list understands
// (REQ-842): a feature is active or retired; is:open and is:closed say the same.
var featureListSpec = listSpec{
	Keys:    []string{query.KeyAuthor},
	States:  []string{feature.Active, feature.Retired},
	Aliases: map[string]string{"open": feature.Active, "closed": feature.Retired},
}

// featuresPage ist /ui/{org}/{repo}/features.
func (a *app) featuresPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	view := repoFrom(r)
	project := view.Project
	pa := a.access(r)
	if _, stop := a.gateList(w, r, pa, project, store.ResFeature); stop {
		return
	}
	line := cutRunes(strings.TrimSpace(r.URL.Query().Get("q")), 200)
	// The old parameter of the tab is folded into the text.
	if r.URL.Query().Get("state") == feature.Retired && !strings.Contains(line, "is:") {
		line = strings.TrimSpace(line + " is:retired")
	}
	now := overviewNow().UTC()
	ll := parseListLine(line, featureListSpec, now)
	listed, err := pa.SearchFeatures(feature.Filter{Project: project, State: "all", Query: ll.Q.Text, Limit: featureListMax})
	if err != nil {
		a.featureError(w, r, err)
		return
	}
	var authors []string
	var matching []feature.Feature
	for _, f := range listed {
		if f.Person != "" && !slices.Contains(authors, f.Person) && !strings.ContainsAny(f.Person, " \t:") {
			authors = append(authors, f.Person)
		}
		if ll.Q.Match(query.Facts{Kind: query.KindFeature, State: f.State, Author: f.Person}) {
			matching = append(matching, f)
		}
	}
	slices.Sort(authors)
	active, retired := 0, 0
	for _, f := range matching {
		if f.State == feature.Retired {
			retired++
		} else {
			active++
		}
	}
	state := ll.State
	base := view.Href + "/features"
	v := &featuresView{Q: ll.Raw, Base: base, EmptyKey: "features.empty", Unsupported: ll.Problems}
	v.Tabs = []issueStateTab{
		{Icon: "feature", Label: "features.tab.active", Count: strconv.Itoa(active), Href: ll.stateHref(base, feature.Active), On: state == feature.Active},
		{Icon: "drop", Label: "features.tab.retired", Count: strconv.Itoa(retired), Href: ll.stateHref(base, feature.Retired), On: state == feature.Retired},
	}
	if len(authors) > 0 || ll.Value(query.KeyAuthor) != "" {
		var cs []listChoice
		for _, name := range authors {
			cs = append(cs, listChoice{Value: name, Label: name})
		}
		v.Menus = append(v.Menus, ll.keyMenu(base, query.KeyAuthor, l.msg("knowledge.menu.author"), l.msg("knowledge.menu.any_author"), cs))
	}
	pkgs := a.featurePackages(l, pa, project)
	for _, f := range matching {
		if (f.State == feature.Retired) != (state == feature.Retired) {
			continue
		}
		v.Rows = append(v.Rows, a.featureRowOf(l, pa, view, f, pkgs, now))
	}
	narrowed := ll.Narrowed() || len(ll.Problems) > 0
	switch {
	case len(v.Rows) > 0:
	case narrowed:
		v.NoMatch, v.ClearHref = true, base
	case state == feature.Retired:
		v.EmptyKey = "features.empty_retired"
	}
	if !narrowed && state == feature.Active && pa.Allow(project, store.ResFeature, store.ActEdit, store.Object{}) {
		v.Gap = &featureGap{}
		list := pa.UncoveredFeatureIssues(project)
		v.Gap.Count = len(list)
		for i, c := range list {
			if i == featureGapShown {
				break
			}
			row := uiRow{Icon: "done", Tone: "closed", StateLabel: l.msg("requests.state.done"), Num: "#" + strconv.FormatInt(c.ID, 10),
				Title: c.Title, Href: view.Href + "/issues/" + strconv.FormatInt(c.ID, 10)}
			row.setAge(l, now, parseTime(c.UpdatedAt))
			v.Gap.Rows = append(v.Gap.Rows, row)
		}
	}
	v.Bar = a.leadBar(r, l, pa, project, store.ResFeature, store.ActCreate)
	v.NewHref = base + "?panel=new#new"
	if v.Bar.Can {
		form := newFeatureForm(v.Bar.Token, project)
		form.Action, form.Anchor, form.Title, form.Submit, form.Close = "/ui/features/create", "new", "features.new", "features.create", base
		form.Open = r.URL.Query().Get("panel") == "new"
		v.Form = form
	}
	a.renderBrowser(w, r, "features", pageData{Title: l.msg("repo.tab.features"), Project: project, FeaturesV: v})
}

// featureError antwortet auf einen Fehler der Store-Aufrufe: fremd und fehlend
// als 404, fehlendes Recht als 403.
func (a *app) featureError(w http.ResponseWriter, r *http.Request, err error) {
	if a.accessDenied(w, r, err) {
		return
	}
	http.NotFound(w, r)
}

// featurePackages ordnet die Pull-Request-Nummern der Pakete des Projekts zu:
// was der Betrachter an Paketen lesen darf, nicht mehr.
func (a *app) featurePackages(l lang, pa *store.ProjectAccess, project string) map[int64]string {
	out := map[int64]string{}
	list, err := pa.PackagesOfProject(project, "")
	if err != nil {
		return out
	}
	for _, p := range list {
		if p.PR > 0 {
			out[p.PR] = packageName(l, p.Package)
		}
	}
	return out
}

// featurePRs sind die Pull Requests, die Fassungen des Features getragen haben,
// aufsteigend und ohne Doppelte.
func featurePRs(versions []feature.Version) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, v := range versions {
		for _, pr := range v.PRs() {
			if !seen[pr] {
				seen[pr] = true
				out = append(out, pr)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (a *app) featureRowOf(l lang, pa *store.ProjectAccess, view *repoView, f feature.Feature, pkgs map[int64]string, now time.Time) uiRow {
	row := uiRow{Icon: "feature", Tone: "feat", StateLabel: label(l, featureStateKeys, f.State), Num: "#" + strconv.FormatInt(f.ID, 10),
		Title: f.Name, Href: view.Href + "/features/" + strconv.FormatInt(f.ID, 10), Kind: l.msg("features.rev", f.Revision),
		Age: shortAge(l, now, parseTime(f.UpdatedAt)), AgeTitle: fullStamp(l, parseTime(f.UpdatedAt)), AgeStamp: rfcStamp(parseTime(f.UpdatedAt)), Person: f.Person,
		Excerpt: plainSnippet(l, f.Summary, 180)}
	for _, ref := range f.Affects {
		if ref.Kind != feature.KindIdea {
			continue
		}
		row.Meta = append(row.Meta, template.HTML(`<a class="fm" href="`+html.EscapeString(view.Href+"/ideas/"+strconv.FormatInt(ref.ID, 10))+`" title="`+html.EscapeString(ref.Title)+`">`+string(mockIcon("idea"))+`#`+strconv.FormatInt(ref.ID, 10)+`</a>`))
	}
	if versions, err := pa.FeatureVersions(f.ID, false); err == nil {
		for _, pr := range featurePRs(versions) {
			title := pkgs[pr]
			row.Meta = append(row.Meta, template.HTML(`<span class="fm" title="`+html.EscapeString(title)+`">`+string(mockIcon("pr"))+`#`+strconv.FormatInt(pr, 10)+`</span>`))
		}
	}
	return row
}

// featureShort ist /ui/f/{n}: die globale Nummer führt auf die Adresse im
// Repository des Features (Entscheidung #4331).
func (a *app) featureShort(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := a.access(r).FeatureView(n)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, repoHref(f.Project)+"/features/"+strconv.FormatInt(n, 10), http.StatusFound)
}

// featureDetail ist /ui/{org}/{repo}/features/{n}.
func (a *app) featureDetail(w http.ResponseWriter, r *http.Request, remote, id string) {
	l := a.langFor(r)
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	pa := a.access(r)
	f, err := pa.FeatureView(n)
	if err != nil || f.Project != remote {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	q.Set("project", remote)
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	view := a.repoViewFor(r2, pa, a.shellBaseFor(r2).who.kind, remote, "features")
	r2 = r2.WithContext(context.WithValue(r2.Context(), repoCtxKey{}, view))
	now := overviewNow().UTC()
	v := &featureView{ID: f.ID, Name: f.Name, Summary: f.Summary, State: f.State, StateLabel: label(l, featureStateKeys, f.State),
		Tone: featureStateTone[f.State], Revision: f.Revision, Person: f.Person, Age: longAge(l, now, parseTime(f.UpdatedAt)),
		Blocks: bodyBlocks(f.Behavior, 0), Limits: bodyBlocks(f.Limits, 0), Reason: f.Reason}
	for _, u := range featureUsage {
		text := map[string]string{"cli": f.CLI, "mcp": f.MCP, "api": f.API, "ui": f.UI}[u.Key]
		if blocks := bodyBlocks(text, 0); len(blocks) > 0 {
			v.Usage = append(v.Usage, featureUsageLine{Label: l.msg(u.Label), Blocks: blocks})
		}
	}
	_, def := a.codeBranches(r2, pa, remote)
	links := codeLinks{base: view.Href, def: def}
	for _, area := range f.Areas {
		p := strings.TrimSuffix(area, "/")
		if file := !strings.HasSuffix(area, "/") && strings.Contains(path.Base(p), "."); file {
			v.Areas = append(v.Areas, featureAreaLine{Path: area, Href: links.blob(def, p), Icon: "file"})
			continue
		}
		v.Areas = append(v.Areas, featureAreaLine{Path: area, Href: links.tree(def, p), Icon: "folder"})
	}
	ideaRef := func(ref feature.Ref) featureRef {
		return featureRef{Num: "#" + strconv.FormatInt(ref.ID, 10), Title: ref.Title, Href: view.Href + "/ideas/" + strconv.FormatInt(ref.ID, 10),
			Brief: label(l, workshopPhaseKeys, ref.State)}
	}
	reqRef := func(ref feature.Ref) featureRef {
		return featureRef{Num: "#" + strconv.FormatInt(ref.ID, 10), Title: ref.Title, Href: view.Href + "/issues/" + strconv.FormatInt(ref.ID, 10), Brief: l.msg("ref.kind.issue")}
	}
	for _, ref := range f.Affects {
		if ref.Kind == feature.KindIdea {
			v.Ideas = append(v.Ideas, ideaRef(ref))
		} else {
			v.Reqs = append(v.Reqs, reqRef(ref))
		}
	}
	for _, ref := range f.Origin {
		if ref.Kind == feature.KindIdea {
			v.Origin = append(v.Origin, ideaRef(ref))
		} else {
			v.Origin = append(v.Origin, reqRef(ref))
		}
	}
	for _, ref := range f.Related {
		if ref.Kind == feature.KindKnowledge {
			v.Knowledge = append(v.Knowledge, featureRef{Num: "KN-" + strconv.FormatInt(ref.ID, 10), Title: ref.Title,
				Href: view.Href + "/knowledge/" + strconv.FormatInt(ref.ID, 10), Brief: label(l, typeKeys, ref.State)})
		} else {
			v.Pains = append(v.Pains, featureRef{Num: "PAIN-" + strconv.FormatInt(ref.ID, 10), Title: ref.Title,
				Href: view.Href + "/pains/" + strconv.FormatInt(ref.ID, 10), Brief: label(l, painStateKeys, ref.State)})
		}
	}
	versions, _ := pa.FeatureVersions(n, false)
	pkgs := a.featurePackages(l, pa, remote)
	for _, pr := range featurePRs(versions) {
		line := featurePR{Text: "#" + strconv.FormatInt(pr, 10), Title: pkgs[pr]}
		if view.External != "" {
			line.Href = view.External + "/pull/" + strconv.FormatInt(pr, 10)
		}
		v.PRs = append(v.PRs, line)
	}
	// The maker is whoever wrote the first version, as the stamp of the feature says.
	maker, madeAt := v.Person, f.UpdatedAt
	for _, ver := range versions {
		if ver.Revision <= 1 && ver.Person != "" {
			maker, madeAt = ver.Person, ver.CreatedAt
		}
	}
	makerView := a.actorViewOf(l, pa, actor.Feature, f.ID, maker, true)
	v.Items = a.featureItems(l, pa, view, versions, f, now, makerView)
	v.Adopt = pa.MayAdoptFeature(f)
	v.First = firstOf(l, makerView, maker, l.msg("features.described_ch"), longAge(l, now, parseTime(madeAt)), l.msg("features.rev", f.Revision), "")
	seen := map[string]bool{}
	for _, ver := range versions {
		if ver.Person != "" && !seen[ver.Person] {
			seen[ver.Person] = true
			v.People = append(v.People, ver.Person)
		}
	}
	v.Base, v.RelAffects, v.RelOrigin = view.Href+"/features", feature.RelAffects, feature.RelOrigin
	v.Result = featureResult(r, l)
	if v.Bar = a.leadBar(r2, l, pa, remote, store.ResFeature, store.ActWork); v.Bar.Can {
		here := featureLink(remote, f.ID)
		form := newFeatureForm(v.Bar.Token, remote)
		form.ID, form.Revision, form.Action, form.Anchor, form.Title, form.Submit, form.Close = f.ID, f.Revision, "/ui/features/"+strconv.FormatInt(f.ID, 10)+"/edit", "edit", "features.edit", "features.save", here
		form.Name, form.Summary, form.Behavior, form.Limits = f.Name, f.Summary, f.Behavior, f.Limits
		form.CLI, form.MCP, form.API, form.UI = f.CLI, f.MCP, f.API, f.UI
		form.Areas = strings.Join(f.Areas, "\n")
		form.UsageOpen = f.CLI+f.MCP+f.API+f.UI != ""
		form.Open = r.URL.Query().Get("panel") == "edit"
		v.Form, v.EditHref, v.LinkHref, v.Self, v.Panel = form, here+"?panel=edit#edit", here+"?panel=link#link", here, r.URL.Query().Get("panel")
		for _, ref := range f.Affects {
			kind, key, num := feature.KindRequest, "REQ", ref.ID
			if ref.Kind == feature.KindIdea {
				kind, key = feature.KindIdea, "IDEA"
			}
			v.Unlinks = append(v.Unlinks, featureLinkOption{Value: kind + ":" + strconv.FormatInt(num, 10) + ":" + feature.RelAffects, Label: key + "-" + strconv.FormatInt(num, 10) + " " + ref.Title})
		}
		for _, ref := range f.Origin {
			kind, key := feature.KindRequest, "REQ"
			if ref.Kind == feature.KindIdea {
				kind, key = feature.KindIdea, "IDEA"
			}
			v.Unlinks = append(v.Unlinks, featureLinkOption{Value: kind + ":" + strconv.FormatInt(ref.ID, 10) + ":" + feature.RelOrigin, Label: key + "-" + strconv.FormatInt(ref.ID, 10) + " " + ref.Title})
		}
		for _, ref := range f.Related {
			kind, key := feature.KindPain, "PAIN"
			if ref.Kind == feature.KindKnowledge {
				kind, key = feature.KindKnowledge, "KN"
			}
			v.Unlinks = append(v.Unlinks, featureLinkOption{Value: kind + ":" + strconv.FormatInt(ref.ID, 10) + ":", Label: key + "-" + strconv.FormatInt(ref.ID, 10) + " " + ref.Title})
		}
	}
	a.renderBrowser(w, r2, "feature", pageData{Title: f.Name, Project: remote, FeatureV: v})
}

// featureItems ist die Zeitleiste: jede Fassung ein Eintrag, dahinter, wenn das
// Feature eingestellt ist, das Einstellen.
func (a *app) featureItems(l lang, pa *store.ProjectAccess, view *repoView, versions []feature.Version, f feature.Feature, now time.Time, maker actorView) []tlItem {
	var items []tlItem
	for _, ver := range versions {
		it := tlItem{ID: "version-" + strconv.Itoa(ver.Revision), Act: "feature.version", Who: ver.Person, Icon: "pencil",
			Age: longAge(l, now, parseTime(ver.CreatedAt)), Body: mdText(ver.Message),
			Git: anchorViewOf(pa, view.Project, ver.GitAnchor, originVia(ver.OriginContext))}
		if ver.Revision <= 1 {
			if ver.Person == maker.Person {
				it.withActor(maker)
			}
			it.Icon, it.Head = "plus", template.HTML(html.EscapeString(l.msg("features.ev.created")))
		} else {
			it.Head = template.HTML(html.EscapeString(l.msg("features.ev.version", ver.Revision)))
		}
		var pills strings.Builder
		if ver.Idea > 0 {
			pills.WriteString(" " + string(longPill(l, "idea", ver.Idea, view.Href+"/ideas/"+strconv.FormatInt(ver.Idea, 10))))
		}
		for _, req := range ver.Requests {
			pills.WriteString(" " + string(longPill(l, "request", req, view.Href+"/issues/"+strconv.FormatInt(req, 10))))
		}
		it.Head += template.HTML(pills.String())
		items = append(items, it)
	}
	adoptions, _ := pa.FeatureAdoptions(f.ID)
	for _, ad := range adoptions {
		it := tlItem{ID: "adopted-" + strconv.Itoa(ad.Revision) + "-" + strconv.FormatInt(ad.AccountID, 10), Act: "feature.adopted", Who: ad.Person, Icon: "check",
			Age: longAge(l, now, parseTime(ad.CreatedAt)), Head: template.HTML(html.EscapeString(l.msg("features.ev.adopted", ad.Revision)))}
		// Behind its version, before the next one.
		at := slices.IndexFunc(versions, func(v feature.Version) bool { return v.Revision > ad.Revision })
		if at < 0 {
			at = len(items)
		}
		items = slices.Insert(items, at, it)
	}
	if f.State == feature.Retired {
		items = append(items, tlItem{ID: "retired", Act: "feature.retired", Icon: "drop", Head: template.HTML(html.EscapeString(l.msg("features.ev.retired"))),
			Age: longAge(l, now, parseTime(f.UpdatedAt)), Body: mdText(f.Reason)})
	}
	return items
}

// featureLink ist die Adresse eines Features im Repository (für Verweise aus
// anderen Seiten).
func featureLink(remote string, id int64) string {
	return repoHref(remote) + "/features/" + url.PathEscape(strconv.FormatInt(id, 10))
}
