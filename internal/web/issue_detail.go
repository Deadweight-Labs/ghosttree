package web

import (
	"context"
	"github.com/Deadweight-Labs/ghosttree/internal/actor"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The page of one issue in the repository (REQ-599): title, status, blocker box
// for open human tasks, the requirements as a checklist, a sidebar with the
// parent, what blocks it, branch or work package and the sessions, and the
// history. It shows what requestView holds; the POST actions are the ones of the
// old request page (/ui/requests/{id}/…) and lead back here.

var (
	prefixedID     = regexp.MustCompile(`\b(?:REQ|PAIN|TASK|IDEA)-(\d+)\b`)
	criterionHuman = regexp.MustCompile(`^AC-\d+\.(\d+)$`)
)

// blockerLine is an open human task the issue waits on.
type blockerLine struct {
	N                            int64
	Kind, Title, Where, Assignee string
	// Href is the page of the task in its repository.
	Href string
}

// issueLink is another issue this one is related to.
type issueLink struct {
	Rel, Label, Title, Href string
	N                       int64
}

// branchLine is the branch of the issue and, when it has one, its work package.
type branchLine struct {
	Name, Package, Progress string
	Percent                 int
	HasPackage              bool
}

// issueDetail is /ui/{org}/{repo}/issues/{n}. A request of another project is as
// unknown here as one that does not exist.
func (a *app) issueDetail(w http.ResponseWriter, r *http.Request, remote, id string) {
	r.SetPathValue("id", id)
	pa := a.access(r)
	q := r.URL.Query()
	q.Set("project", remote)
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	view := a.repoViewFor(r2, pa, a.shellBaseFor(r2).who.kind, remote, "issues")
	r2 = r2.WithContext(context.WithValue(r2.Context(), repoCtxKey{}, view))
	v, detail, ok := a.buildRequestView(w, r2)
	if !ok {
		return
	}
	if v.ProjectRemote != remote {
		// The issue was moved: its number is the same in the project it lives in now.
		// The old address leads there when the viewer can open that project, with
		// what the address carried (a notice, a panel).
		if home := a.requestRepo(r2); home != "" && home != remote {
			target := repoHref(home) + "/issues/" + url.PathEscape(id)
			rq := r.URL.Query()
			rq.Del("project")
			if len(rq) > 0 {
				target += "?" + rq.Encode()
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		http.NotFound(w, r)
		return
	}
	a.fillIssue(r2, pa, remote, view.Href+"/issues", view.Href, detail, v)
	a.renderBrowser(w, r2, "issue", pageData{Title: v.Title, Project: remote, IssueV: v})
}

// issueGlobal is the page of an issue that has no repository the viewer can
// open (a request without a project): the same page without the repository
// band, its actions under /ui/requests/{id}.
func (a *app) issueGlobal(w http.ResponseWriter, r *http.Request) {
	v, detail, ok := a.buildRequestView(w, r)
	if !ok {
		return
	}
	a.fillIssue(r, a.access(r), v.ProjectRemote, "/ui/requests", "", detail, v)
	a.renderBrowser(w, r, "issue", pageData{Title: v.Title, Project: v.ProjectRemote, IssueV: v})
}

// fillIssue adds what only the issue page shows. base is the address of the
// list the issue is in ("…/issues"), repo the address of its repository ("" when
// the page has none).
func (a *app) fillIssue(r *http.Request, pa *store.ProjectAccess, remote, base, repo string, detail requestdomain.Detail, v *requestView) {
	l := a.langFor(r)
	req := detail.Request
	v.Base = base
	var current []rowLabel
	for _, lb := range detail.Labels {
		current = append(current, rowLabel{Text: lb.Name, Class: labelClass(lb.Color), Href: base + "?q=" + url.QueryEscape("label:"+lb.Name)})
	}
	v.LabelBox = a.labelBox(r, pa, remote, store.CommentOnRequest, req.ID, current)
	v.Attach = a.attachBoxFor(r, l, pa, idea.SubjectRequest, req.ID, requestURL(req.ID)+"/attach")
	v.Back = v.Base
	v.Panel = r.URL.Query().Get("panel")
	if r.URL.Query().Get("edit") == "1" {
		v.Panel = "edit"
	}
	// The history names things by number only, like everywhere else.
	for i, act := range v.Activity {
		if m := criterionHuman.FindStringSubmatch(act.Text); m != nil && act.Code {
			v.Activity[i].Text = m[1]
		} else {
			v.Activity[i].Text = prefixedID.ReplaceAllString(act.Text, "#$1")
		}
	}
	for _, i := range detail.Ideas {
		v.Ideas = append(v.Ideas, ideaFact{Num: "#" + strconv.FormatInt(i.ID, 10), Title: i.Title, Brief: l.msg("ref.kind.idea"), Href: repo + "/ideas/" + strconv.FormatInt(i.ID, 10)})
	}
	if repo != "" {
		if list, err := pa.DecisionsOf(idea.SubjectRequest, req.ID); err == nil {
			for _, d := range list {
				v.Decisions = append(v.Decisions, ideaFact{Num: d.HumanID(), Title: d.Question, Brief: label(l, workshopDecisionKeys, d.State), Href: repo + "/decisions/" + strconv.FormatInt(d.ID, 10)})
			}
		}
	}
	// A commit proof leads to the commit on GitHub when the project lives there.
	if rest, ok := strings.CutPrefix(remote, "github.com/"); ok {
		for i := range v.Criteria {
			for j, e := range v.Criteria[i].Evidence {
				if e.Kind == "commit" && e.Href == "" && hexCommit.MatchString(e.Ref) {
					v.Criteria[i].Evidence[j].Href = "https://github.com/" + rest + "/commit/" + e.Ref
				}
			}
		}
	}
	if tasks, err := a.store.ListHumanTasks(pa, store.TaskFilter{Project: remote, State: humantask.Open, RequestID: req.ID, Limit: 50}); err == nil {
		for _, t := range tasks {
			if t.State == humantask.Open {
				v.Blockers = append(v.Blockers, blockerLine{N: t.ID, Kind: label(l, taskKindKeys, t.Kind), Title: t.Title, Where: t.Location, Assignee: firstNonEmpty(t.Assignee, req.Person), Href: taskHref(t)})
			}
		}
	}
	for _, rel := range detail.Relations {
		if rel.OtherRequestID == 0 || !a.requestReadable(pa, rel.OtherRequestID) {
			continue
		}
		other, err := a.store.RequestByID(rel.OtherRequestID)
		if err != nil {
			continue
		}
		v.Links = append(v.Links, issueLink{Rel: rel.Kind, Label: label(l, relationKeys, rel.Kind), N: other.Request.ID, Title: ellipsize(other.Request.Title, 80),
			Href: v.Base + "/" + strconv.FormatInt(other.Request.ID, 10)})
	}
	if name := req.Scope.Branch; name != "" {
		b := &branchLine{Name: name}
		if d, err := a.store.PackageForBranch(remote, name, nil); err == nil && slices.ContainsFunc(d.Members, func(m requestdomain.PackageMemberView) bool { return m.RequestID == req.ID }) {
			done, total := 0, 0
			view := pa.PackageView(d, false)
			for _, m := range view.Members {
				done += m.Met + m.Waived
				total += m.Open + m.Met + m.Waived
			}
			b.HasPackage, b.Package = true, packageName(l, view.Package)
			if total > 0 {
				b.Percent, b.Progress = done*100/total, strconv.Itoa(done)+"/"+strconv.Itoa(total)
			}
		}
		v.Branch = b
	}
	v.Side = a.issueSide(r, l, pa, remote, repo, v)
	a.watchSide(r, l, v.Side, pa, remote, store.WatchRequest, v.ID)
	now := overviewNow().UTC()
	assignees := map[int64]string{}
	for _, b := range v.Blockers {
		assignees[b.N] = b.Assignee
	}
	pkg := ""
	if v.Branch != nil {
		pkg = v.Branch.Package
	}
	ago := func(at string) string { return longAge(l, now, parseTime(at)) }
	acts := a.visibleActivity(pa, detail)
	v.Events = issueEvents(l, acts, v.Criteria, assignees, pkg, ago, repoHref(remote))
	a.stampEvents(l, v.Events, req.ID)
	anchors := map[int64]*anchorView{}
	for _, act := range acts {
		anchors[act.ID] = anchorViewOf(pa, remote, act.GitAnchor, act.Via)
	}
	for i := range v.Events {
		v.Events[i].Git = anchors[v.Events[i].ID]
	}
	comments := a.commentTimeline(r, l, pa, store.CommentOnRequest, req.ID, req.Person, v.Base+"/"+strconv.FormatInt(req.ID, 10), editingComment(r), ago)
	editHref := ""
	if v.CanEdit {
		editHref = v.Base + "/" + strconv.FormatInt(req.ID, 10) + "?panel=edit#edit"
	}
	v.First = firstOf(l, v.Actor, firstNonEmpty(v.Actor.Label, v.Person), l.msg("issue.commented"), longAge(l, now, parseTime(req.CreatedAt)), l.msg("issue.author"), editHref)
	events := withoutRepeatedNotes(v.Events, comments)
	if v.hasFirst() {
		for _, e := range events {
			if e.Act == "request.created" {
				v.First.Git = e.Git
			}
		}
		events = withoutCreated(events)
	}
	v.Timeline = mergeTimeline(timelineItems(l, events), comments)
	if v.Result == nil {
		v.Result = commentResult(r, l)
	}
	// A requirement leads to the entry that closed it; the entry leads back.
	for _, e := range v.Events {
		if e.Criterion == 0 || e.ID == 0 {
			continue
		}
		for i := range v.Criteria {
			if v.Criteria[i].Number == e.Criterion {
				v.Criteria[i].Event = "event-" + strconv.FormatInt(e.ID, 10)
			}
		}
	}
	if s, err := pa.Reactions(store.ReactOnRequest, req.ID); err == nil {
		v.Reactions = a.reactionsFor(r, l, store.ReactOnRequest, req.ID, s)
	}
	v.Composer = a.issueComposer(r, l, pa, v)
	// A request that is done or dropped has no one working on it right now, whatever the work lines still say.
	if req.State == "open" {
		v.Live = a.liveAgents(pa, v.Work, now, l)
	}
	for i := range v.Work {
		for _, la := range v.Live {
			if la.Live && la.External == v.Work[i].External && v.Work[i].External != "" {
				v.Work[i].LiveNow = true
			}
		}
	}
	if created := parseTime(req.CreatedAt); !created.IsZero() {
		if now.Sub(created) < time.Minute {
			v.Opened = l.msg("issue.opened_now")
		} else {
			v.Opened = l.msg("issue.opened", longAge(l, now, created))
		}
	}
}

// issueSide is the column of facts of an issue: who is on it, its labels, the work
// packages it is in, the features it touches, and the pull requests and branches
// tied to it.
func (a *app) issueSide(r *http.Request, l lang, pa *store.ProjectAccess, remote, repo string, v *requestView) *sideBar {
	s := newSideBar(l)
	var who []string
	for _, w := range v.Work {
		who = append(who, w.Owner)
	}
	for _, b := range v.Blockers {
		who = append(who, b.Assignee)
	}
	s.set(sideAssignees, sidePeople(who))
	s.labels(v.LabelBox)
	var branches []string
	if v.Branch != nil {
		branches = append(branches, v.Branch.Name)
	}
	pkgs, feats, dev := a.requestsSide(r, l, pa, remote, repo, []int64{v.ID}, branches)
	s.set(sidePackage, pkgs)
	s.set(sideFeatures, feats)
	s.set(sideDev, dev)
	return s
}

// issueComposer is the field at the foot of the history, the one place where the
// state of the issue is changed: the status row names every state it can go to,
// the state it is in carries the mark and only comments. Closing it names the
// proof in the fields (the words are the comment), dropping it needs the words as
// the reason. A viewer who may not edit the issue, but may comment, gets the field
// without the row; a closed issue can still be commented on.
func (a *app) issueComposer(r *http.Request, l lang, pa *store.ProjectAccess, v *requestView) *composerView {
	canComment := v.ProjectRemote != "" && pa.Allow(v.ProjectRemote, store.ResComment, store.ActCreate, store.Object{Own: true})
	canClose := v.Open && v.CanEdit
	if !canComment && !canClose {
		return nil
	}
	id := strconv.FormatInt(v.ID, 10)
	cv := &composerView{Action: "/ui/requests/" + id + "/close", Token: v.Token, Name: "reason", Avatar: browserPrincipal(r).Label,
		ModeLabel: l.msg("issue.cx.status"), Placeholder: l.msg("comments.cx.placeholder")}
	cv.Modes = append(cv.Modes, composerMode{Value: "comment", Label: l.msg("requests.state.open"), Current: true, Disabled: !canComment, Selected: canComment,
		Submit: l.msg("comments.cx.submit"), Class: "pri", Placeholder: l.msg("comments.cx.placeholder")})
	if canClose {
		var kinds []composerOption
		for _, k := range v.Kinds {
			kinds = append(kinds, composerOption{Value: k.Value, Label: k.Label, Selected: k.Selected})
		}
		done := composerMode{Value: "complete", Label: l.msg("requests.state.done"), Submit: l.msg("issue.cx.complete_btn"), SubmitText: l.msg("issue.cx.complete_text"),
			Placeholder: l.msg("issue.cx.complete_ph"), Class: "pri"}
		if v.CanComplete {
			cv.Fields = append(cv.Fields,
				composerField{Name: "evidence_kind", Label: l.msg("requests.field_evidence_kind"), Kind: "select", Show: "complete", Options: kinds},
				composerField{Name: "evidence_ref", Label: l.msg("requests.field_evidence"), Kind: "text", Show: "complete", Wide: true})
			if v.ReadyPR > 0 {
				cv.ModeNote = l.msg("issue.cx.complete_ready", v.ReadyPR)
			}
		} else {
			// The reason stands beside the row, in words (a tip on a greyed-out entry is not seen, and not on a phone).
			note := l.msg("issue.cx.complete_open", v.Total-v.Done, v.Total)
			done.Disabled, done.Hint, cv.ModeNote = true, note, note
		}
		drop := composerMode{Value: "drop", Label: l.msg("requests.state.dropped"), Submit: l.msg("issue.cx.drop_btn"), SubmitText: l.msg("issue.cx.drop_text"), Class: "dangerf",
			Placeholder: l.msg("issue.cx.drop_placeholder"), NeedsText: true}
		cv.Modes = append(cv.Modes, done, drop)
		if !canComment {
			cv.Modes[1].Selected = !done.Disabled
			cv.Modes[2].Selected = done.Disabled
		}
	}
	return cv
}

// requestClose is POST /ui/requests/{id}/close, the form of the composer under
// the history: mode "comment" writes a comment, mode "complete" completes with
// the proof named (or the text as the note) and mode "drop" drops with the text
// as the reason. A change of state with text also writes the text as a comment.
func (a *app) requestClose(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(r.Form.Get("reason"))
	switch r.FormValue("mode") {
	case "comment":
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		pa := a.access(r)
		c, err := pa.AddComment(store.CommentOnRequest, id, text, a.commentActor(r))
		if err != nil {
			a.commentFail(w, r, a.objectPage(pa, store.CommentOnRequest, id), err)
			return
		}
		a.stampActor(r, actor.Comment, c.ID)
		http.Redirect(w, r, commentAddedURL(pa, c), http.StatusSeeOther)
	case "complete":
		if strings.TrimSpace(r.Form.Get("evidence_ref")) == "" {
			r.Form.Set("evidence_ref", r.Form.Get("reason"))
		}
		r.Form.Set("comment", text)
		a.requestComplete(w, r)
	case "drop":
		r.Form.Set("comment", text)
		a.requestDrop(w, r)
	default:
		http.Error(w, "invalid input", http.StatusBadRequest)
	}
}

// alsoComment writes the form's "comment" as a comment on the issue once its
// change of state went through, and names the outcome for the redirect: nothing
// when there was no text or it was written, comment=failed when it was not.
func (a *app) alsoComment(r *http.Request, id int64) url.Values {
	text := strings.TrimSpace(r.FormValue("comment"))
	if text == "" {
		return nil
	}
	c, err := a.access(r).AddComment(store.CommentOnRequest, id, text, a.commentActor(r))
	if err != nil {
		return url.Values{"comment": {"failed"}}
	}
	a.stampActor(r, actor.Comment, c.ID)
	return nil
}

// hasFirst says whether the page opens with the bubble of the first object: a
// text, a summary, requirements, or the right to write them.
func (v *requestView) hasFirst() bool {
	return len(v.Blocks) > 0 || v.Explain != nil || len(v.Criteria) > 0 || v.CanEdit
}

// withoutCreated leaves out "created this issue": the head of the first object
// says it, with the time, once.
func withoutCreated(events []issueEvent) []issueEvent {
	return slices.DeleteFunc(slices.Clone(events), func(e issueEvent) bool { return e.Act == "request.created" })
}

// stampEvents gives the entries of the history the maker the stamps name: the
// requirement an agent met, the task an agent laid, the issue an agent closed
// is shown as that agent (with its owner in the corner), not as the person.
func (a *app) stampEvents(l lang, events []issueEvent, requestID int64) {
	kinds := map[string]map[int64]string{}
	add := func(kind string, id int64, person string) {
		if id <= 0 || person == "" {
			return
		}
		if kinds[kind] == nil {
			kinds[kind] = map[int64]string{}
		}
		kinds[kind][id] = person
	}
	for i := range events {
		events[i].StampKind, events[i].StampID = stampOf(events[i], requestID)
	}
	// Reopening the last open requirement of a done issue reopens the issue in the same step: that entry has
	// the maker of the requirement's, whoever the stamps say.
	for i := range events {
		if events[i].Act != "request.reopened" {
			continue
		}
		for _, o := range events {
			if o.Act == "criterion.reopened" && o.StampID > 0 && o.By == events[i].By && o.At == events[i].At {
				events[i].StampKind, events[i].StampID = o.StampKind, o.StampID
				break
			}
		}
	}
	for i := range events {
		add(events[i].StampKind, events[i].StampID, events[i].By)
	}
	views := map[string]map[int64]actorView{}
	for kind, persons := range kinds {
		views[kind] = a.stampedActors(l, kind, persons)
	}
	for i := range events {
		if v, ok := views[events[i].StampKind][events[i].StampID]; ok {
			events[i].Actor = v
		}
	}
}

// stampOf names the stamp behind an entry of the history: the kind of entry
// and its id. Entries nobody stamped (a link, a package) give 0.
func stampOf(e issueEvent, requestID int64) (kind string, id int64) {
	switch e.Act {
	case "request.created":
		return actor.Request, requestID
	case "request.done":
		return actor.RequestDone, requestID
	case "criterion.met", "criterion.waived", "criterion.reopened":
		return actor.Criterion, e.CriterionID
	case "task.created":
		return actor.Task, e.TaskID
	}
	return "", 0
}
