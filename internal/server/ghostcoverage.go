package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The coverage of the descriptions of a project (REQ-433): how many files are
// described, out of date, exempt (permanent or temporary) or missing, overall
// and per directory, and the exemptions with their reasons.

const coverageListMax = 500

// putGhostInventory takes the file list of a checkout. Only the paths and the
// blobs leave the machine, never contents.
func (a *api) putGhostInventory(w http.ResponseWriter, r *http.Request) {
	var in store.GhostInventory
	if err := readJSON(r, &in); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	if in.Project == "" {
		writeErr(w, http.StatusBadRequest, "project is required")
		return
	}
	if len(in.Entries) > store.MaxGhostInventory {
		writeErr(w, http.StatusRequestEntityTooLarge, "inventory too large")
		return
	}
	in.Project = scope.NormalizeRemote(in.Project)
	if !a.gateProject(w, r, in.Project) {
		return
	}
	if denyAccess(w, a.access(r).Check(in.Project, store.ResGhost, store.ActCreate, store.Object{})) {
		return
	}
	in.At = ""
	if err := a.st.PutGhostInventory(in); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, 200, map[string]int{"files": len(in.Entries)})
}

func (a *api) ghostCoverage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project := scope.NormalizeRemote(q.Get("project"))
	if project == "" {
		writeErr(w, http.StatusBadRequest, "project is required")
		return
	}
	if !a.listGate(w, r, project, store.ResGhost) {
		return
	}
	cov, err := ghost.LoadCoverage(a.st, project, time.Now().UTC())
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	// A guest reads the numbers and nothing that names a file or a person.
	guest := a.access(r).IsProjectGuest(project)
	if guest && q.Get("state") != "" {
		writeErr(w, http.StatusForbidden, "the lists of paths are for members")
		return
	}
	prefix := strings.Trim(q.Get("prefix"), "/")
	totals, kids := ghost.Summarize(cov.Paths, prefix)
	out := ghost.CoverageAnswer{Project: project, Prefix: prefix, Inventory: len(cov.Inventory.Entries) > 0,
		Branch: cov.Inventory.Branch, AsOf: cov.Inventory.At, Share: totals.Share(), Totals: totals, Children: kids}
	state := q.Get("state")
	for _, p := range cov.Paths {
		if prefix != "" && !strings.HasPrefix(p.Path, prefix+"/") {
			continue
		}
		if guest {
			continue
		}
		if p.Expired {
			out.Expired = append(out.Expired, p)
		}
		if state != "" && coverageSelects(state, p) && len(out.Paths) < coverageListMax {
			out.Paths = append(out.Paths, p)
		}
	}
	writeJSON(w, 200, out)
}

// coverageSelects: state= names a state, or permanent and temporary for the two
// kinds of exemption.
func coverageSelects(state string, p ghost.PathCoverage) bool {
	switch state {
	case "permanent", "temporary":
		return p.State == ghost.StateExempt && p.ExemptKind == state
	}
	return p.State == state
}

func (a *api) putGhostExemption(w http.ResponseWriter, r *http.Request) {
	var in ghost.ExemptionRequest
	if err := readJSON(r, &in); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	in.Project = scope.NormalizeRemote(in.Project)
	if in.Project == "" {
		writeErr(w, http.StatusBadRequest, "project is required")
		return
	}
	if in.Kind == store.ExemptTemporary && in.GitBlob == "" && in.ExpiresAt == "" && in.RequestID == 0 {
		writeErr(w, http.StatusBadRequest, "a temporary exemption needs the version of the file, an expiry date or a request")
		return
	}
	if in.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, in.ExpiresAt); err != nil {
			writeErr(w, http.StatusBadRequest, "expires_at is an RFC 3339 time")
			return
		}
	}
	if ghost.IsBroadPattern(in.Pattern) {
		writeErr(w, http.StatusBadRequest, "a pattern that names every file is no exemption; name a path, a directory or a kind of file")
		return
	}
	if !a.gateProject(w, r, in.Project) {
		return
	}
	pa := a.access(r)
	if denyAccess(w, pa.Check(in.Project, store.ResGhost, store.ActCreate, store.Object{})) {
		return
	}
	if in.RequestID != 0 && !a.requestInProject(pa, in.Project, in.RequestID) {
		// Same answer for "no such request", "another project" and "not yours to see".
		writeErr(w, http.StatusBadRequest, "request_id names no request of this project")
		return
	}
	// Seed first, so a project's own pattern is never taken for a default.
	if _, err := ghost.LoadCoverage(a.st, in.Project, time.Now().UTC()); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	id, err := a.st.AddGhostExemption(store.GhostExemption{Project: in.Project, Pattern: in.Pattern, Kind: in.Kind,
		Reason: in.Reason, Person: personOf(r), GitBlob: in.GitBlob, ExpiresAt: in.ExpiresAt, RequestID: in.RequestID})
	if err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": id})
}

func (a *api) ghostExemptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project := scope.NormalizeRemote(q.Get("project"))
	if project == "" {
		writeErr(w, http.StatusBadRequest, "project is required")
		return
	}
	if !a.listGate(w, r, project, store.ResGhost) {
		return
	}
	if a.access(r).IsProjectGuest(project) {
		writeErr(w, http.StatusForbidden, "the exemptions and their reasons are for members")
		return
	}
	if _, err := ghost.LoadCoverage(a.st, project, time.Now().UTC()); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	path := strings.Trim(q.Get("path"), "/")
	// With path= the answer is what covers that path, also what has ended or was
	// taken back: the next agent to meet the file sees what was decided before.
	all, err := a.st.GhostExemptionsOf(project, q.Get("revoked") == "1" || path != "")
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	if path != "" {
		out := []store.GhostExemption{}
		for _, e := range all {
			if ghost.MatchPattern(e.Pattern, path) {
				out = append(out, e)
			}
		}
		all = out
	}
	writeJSON(w, 200, all)
}

func (a *api) revokeGhostExemption(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Project string `json:"project"`
		ID      int64  `json:"id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	in.Project = scope.NormalizeRemote(in.Project)
	if in.Project == "" || in.ID <= 0 {
		writeErr(w, http.StatusBadRequest, "project and id are required")
		return
	}
	if !a.gateProject(w, r, in.Project) {
		return
	}
	if denyAccess(w, a.access(r).Check(in.Project, store.ResGhost, store.ActEdit, store.Object{})) {
		return
	}
	ok, err := a.st.RevokeGhostExemption(in.Project, in.ID)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no exemption in force with number "+strconv.FormatInt(in.ID, 10))
		return
	}
	writeJSON(w, 200, map[string]int64{"id": in.ID})
}

// requestInProject: the request exists in that project and the caller may read it.
func (a *api) requestInProject(pa *store.ProjectAccess, project string, id int64) bool {
	ref, err := a.st.RequestRef(store.RefRequest, id)
	return err == nil && ref.Project == project && requestVisibleTo(pa, ref)
}
