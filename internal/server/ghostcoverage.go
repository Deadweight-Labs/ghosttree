package server

import (
	"errors"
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
	for _, e := range in.Entries {
		if len(e.Path) > ghost.MaxPathLen {
			writeErr(w, http.StatusBadRequest, "a path of the file list is longer than the limit")
			return
		}
	}
	in.Project = scope.NormalizeRemote(in.Project)
	if !a.gateProject(w, r, in.Project) {
		return
	}
	pa := a.access(r)
	if denyAccess(w, pa.Check(in.Project, store.ResGhost, store.ActCreate, store.Object{})) {
		return
	}
	// The file list is what the numbers and the limits of members' exemptions are
	// measured against: whoever may replace it may not also be the one limited by it.
	if !a.isLead(pa, in.Project) && !a.isGardener(r) {
		writeErr(w, http.StatusForbidden, "the file list is reported by a lead or the gardener")
		return
	}
	in.At = ""
	if err := ghost.SeedStartingExemptions(a.st, in.Project); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.st.PutGhostInventory(in); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	// What members exempted is judged again against the new list: what is too wide
	// now is paused, not deleted, and shows to the lead.
	exempt, err := a.st.GhostExemptionsOf(in.Project, false)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	paths := inventoryPaths(in.Entries)
	verdict := ghost.PauseMembersExemptions(exempt, paths)
	changed := map[int64]bool{}
	paused := 0
	for _, e := range exempt {
		if on, ok := verdict[e.ID]; ok {
			if on != e.Paused {
				changed[e.ID] = on
			}
			if on {
				paused++
			}
		}
	}
	if len(changed) > 0 {
		if err := a.st.SetGhostExemptionsPaused(in.Project, changed); err != nil {
			writeStoreError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, 200, map[string]int{"files": len(in.Entries), "paused": paused})
}

func inventoryPaths(entries []store.GhostInventoryEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	return out
}

// isGardener: the caller is the gardener's account.
func (a *api) isGardener(r *http.Request) bool {
	id, ok := accountOf(principalOf(r))
	return ok && id != 0 && id == a.st.GardenerAccountID()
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
	// A guest reads the numbers of the whole project and nothing that names a
	// file, a directory, a branch or a person.
	guest := a.access(r).IsProjectGuest(project)
	if guest && (q.Get("state") != "" || q.Get("prefix") != "") {
		writeErr(w, http.StatusForbidden, "directories and lists of paths are for members")
		return
	}
	prefix := strings.Trim(q.Get("prefix"), "/")
	totals, kids := ghost.Summarize(cov.Paths, prefix)
	out := ghost.CoverageAnswer{Project: project, Prefix: prefix, Inventory: len(cov.Inventory.Entries) > 0,
		AsOf: cov.Inventory.At, Share: totals.Share(), Totals: totals}
	if guest {
		out.Children = []ghost.Child{}
		writeJSON(w, 200, out)
		return
	}
	out.Branch, out.Children, out.Paused = cov.Inventory.Branch, kids, cov.Paused
	state := q.Get("state")
	for _, p := range cov.Paths {
		if prefix != "" && !strings.HasPrefix(p.Path, prefix+"/") {
			continue
		}
		if p.Expired {
			if len(out.Expired) < coverageListMax {
				out.Expired = append(out.Expired, p)
			} else {
				out.Truncated = true
			}
		}
		if state != "" && coverageSelects(state, p) {
			if len(out.Paths) < coverageListMax {
				out.Paths = append(out.Paths, p)
			} else {
				out.Truncated = true
			}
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
	pattern, err := ghost.CleanPath(in.Pattern, ghost.MaxPatternLen)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "pattern must be a repository-relative path or glob of at most 256 characters, without .. segments")
		return
	}
	in.Pattern = pattern
	if ghost.IsBroadPattern(in.Pattern) {
		writeErr(w, http.StatusBadRequest, "a pattern that names every file is no exemption; name a path, a directory or a kind of file")
		return
	}
	if in.Kind == store.ExemptTemporary {
		if ghost.HasGlob(in.Pattern) {
			writeErr(w, http.StatusBadRequest, "a temporary exemption is for one file, not a pattern")
			return
		}
		if in.GitBlob == "" && in.ExpiresAt == "" && in.RequestID == 0 {
			writeErr(w, http.StatusBadRequest, "a temporary exemption needs the version of the file, an expiry date or a request")
			return
		}
	}
	if in.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, in.ExpiresAt); err != nil {
			writeErr(w, http.StatusBadRequest, "expires_at is an RFC 3339 time")
			return
		}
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
	// What a member may exempt is limited (ghost.WideForMember, the share cap);
	// a lead is not. The list it is measured against is the lead's or the
	// gardener's to report, never the member's own.
	inv, err := a.st.GhostInventoryOf(in.Project)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	paths := inventoryPaths(inv.Entries)
	affected := ghost.CountMatches(ghost.CompilePattern(in.Pattern), paths)
	lead := a.isLead(pa, in.Project)
	if !lead {
		if ghost.WideForMember(in.Pattern, paths) {
			writeErr(w, http.StatusForbidden, "a lead sets an exemption for a glob or a directory (it covers "+strconv.Itoa(affected)+" of "+strconv.Itoa(len(paths))+" files); a member names single files")
			return
		}
		patterns := []string{in.Pattern}
		if cur, err := a.st.GhostExemptionsOf(in.Project, false); err == nil {
			for _, e := range cur {
				if !e.ByLead && !e.Default && !e.Paused && e.Pattern != in.Pattern {
					patterns = append(patterns, e.Pattern)
				}
			}
		}
		if ghost.MembersCoverTooMuch(patterns, paths) {
			writeErr(w, http.StatusForbidden, "the exemptions of members together would cover more than "+strconv.Itoa(ghost.MemberSharePercent)+" % of the files; a lead sets this one")
			return
		}
	}
	// Seed first, so a project's own pattern is never taken for a default.
	if err := ghost.SeedStartingExemptions(a.st, in.Project); err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	id, err := a.st.AddGhostExemption(store.GhostExemption{Project: in.Project, Pattern: in.Pattern, Kind: in.Kind,
		Reason: in.Reason, Person: personOf(r), GitBlob: in.GitBlob, ExpiresAt: in.ExpiresAt, RequestID: in.RequestID, ByLead: lead})
	if errors.Is(err, store.ErrTooManyExemptions) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": id, "affected": int64(affected)})
}

// exemptionsMax is the most one answer lists.
const exemptionsMax = 500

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
	path := strings.Trim(q.Get("path"), "/")
	// With path= the answer is what covers that path, also what has ended or was
	// taken back: the next agent to meet the file sees what was decided before.
	all, err := a.st.GhostExemptionsOf(project, q.Get("revoked") == "1" || path != "")
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	// Before the first write the starting list counts but is not stored.
	if seeded, err := a.st.GhostExemptionsSeeded(project); err == nil && !seeded {
		for _, d := range ghost.DefaultExemptions() {
			all = append(all, store.GhostExemption{Project: project, Pattern: d.Pattern, Kind: store.ExemptPermanent, Reason: d.Reason, Default: true})
		}
	}
	limit := exemptionsMax
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n < limit {
		limit = n
	}
	inv, _ := a.st.GhostInventoryOf(project)
	paths := inventoryPaths(inv.Entries)
	out := []store.GhostExemption{}
	for _, e := range all {
		m := ghost.CompilePattern(e.Pattern)
		if path != "" && !m.Match(path) {
			continue
		}
		if len(out) == limit {
			break
		}
		if e.RevokedAt == "" {
			e.Affected = ghost.CountMatches(m, paths)
		}
		out = append(out, e)
	}
	writeJSON(w, 200, out)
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

// isLead: the caller holds the lead rights of the project; where access is not
// enforced yet, as everywhere else, every caller does.
func (a *api) isLead(pa *store.ProjectAccess, project string) bool {
	return !a.st.AccessEnforced() || pa.Can(project, store.RightFeatureManage)
}
