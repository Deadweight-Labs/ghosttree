package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/chronicle"
	"github.com/Deadweight-Labs/ghosttree/internal/links"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The chronicle of a repository (REQ-836): the entries of a branch as JSON and as an Atom
// feed. Whoever may read the requests of the repository reads them, on the branches they see
// (ProjectAccess.ChronicleList); there is no public repository here, so there is no feed
// without a token or a session either.
var chronicleRoutes = map[string]routeClass{
	"GET /api/projects/{p}/chronicle":      classProject,
	"GET /api/projects/{p}/chronicle.atom": classProject,
}

func init() {
	for pattern, class := range chronicleRoutes {
		accessRoutes[pattern] = class
	}
}

func (a *api) registerChronicleRoutes(mux *http.ServeMux) {
	a.routeFunc(mux, "GET /api/projects/{p}/chronicle", a.projectChronicle)
	a.routeFunc(mux, "GET /api/projects/{p}/chronicle.atom", a.projectChronicleFeed)
}

// ChronicleResponse is the answer of GET /api/projects/{p}/chronicle.
type ChronicleResponse struct {
	Project string                    `json:"project"`
	Branch  string                    `json:"branch,omitempty"`
	Entries []store.ChronicleEntryRow `json:"entries"`
}

// chronicleEntries reads the entries a request asks for, after the gate; ok is false when the
// answer was written already.
func (a *api) chronicleEntries(w http.ResponseWriter, r *http.Request, limit int) (store.Project, string, []store.ChronicleEntryRow, bool) {
	p, ok := a.insightsProject(r)
	if !ok {
		a.access(r).Filtered()
		denyAccess(w, store.ErrAccessNotFound)
		return p, "", nil, false
	}
	if !a.listGate(w, r, p.Remote, store.ResRequest) {
		return p, "", nil, false
	}
	pa := a.access(r)
	if !pa.ChronicleReadable(p.Remote) {
		denyAccess(w, store.ErrAccessNotFound)
		return p, "", nil, false
	}
	q := r.URL.Query()
	f := store.ChronicleFilter{Branch: strings.TrimSpace(q.Get("branch")), Kind: q.Get("kind"), Limit: limit}
	if f.Kind != "" && f.Kind != store.ChronicleEntry && f.Kind != store.ChronicleChapter {
		writeCoded(w, http.StatusBadRequest, "invalid_input", "kind is entry or chapter")
		return p, "", nil, false
	}
	var err error
	if f.Since, err = chronicle.Since(q.Get("since"), time.Now()); err != nil {
		writeCoded(w, http.StatusBadRequest, "invalid_input", err.Error())
		return p, "", nil, false
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || n > 200 {
			writeCoded(w, http.StatusBadRequest, "invalid_input", "limit is a number from 1 to 200")
			return p, "", nil, false
		}
		f.Limit = n
	}
	list, err := pa.ChronicleList(p.Remote, f)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return p, "", nil, false
	}
	if list == nil {
		list = []store.ChronicleEntryRow{}
	}
	return p, f.Branch, list, true
}

func (a *api) projectChronicle(w http.ResponseWriter, r *http.Request) {
	p, branch, list, ok := a.chronicleEntries(w, r, 30)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, ChronicleResponse{Project: p.Remote, Branch: branch, Entries: list})
}

func (a *api) projectChronicleFeed(w http.ResponseWriter, r *http.Request) {
	p, branch, list, ok := a.chronicleEntries(w, r, 50)
	if !ok {
		return
	}
	base := "/ui/" + links.ProjectPath(p.Remote)
	if a.repoHref != nil {
		base = a.repoHref(p.Remote)
	}
	title := p.Remote
	if branch != "" {
		title += ": " + branch
	}
	self := "/api/projects/" + url.PathEscape(p.Remote) + "/chronicle.atom"
	if branch != "" {
		self += "?branch=" + url.QueryEscape(branch)
	}
	out, err := chronicle.Atom(chronicle.AtomInput{Title: title, Self: self, Page: base + "/chronicle?branch=" + url.QueryEscape(branch), Base: a.requestBaseURL(r),
		ID: "urn:ghosttree:chronicle:" + p.Remote + ":" + branch,
		Link: func(e store.ChronicleEntryRow) string {
			return base + "/chronicle?branch=" + url.QueryEscape(e.Branch) + "#e" + strconv.FormatInt(e.ID, 10)
		}}, list)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(out)
}
