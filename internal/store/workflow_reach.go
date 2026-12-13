package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Reach says whether a run of a project could reach a model through an alias
// now. A workflow that passes the check can still fail every run when the
// organization has no connection, the server's connection is not released to
// it, or the alias points at one it may not use (KN-5614): the pages say so
// before the workflow is switched on.
type Reach string

const (
	// ReachOK: the alias resolves to a connection the owner may use and a
	// budget is left.
	ReachOK Reach = "ok"
	// ReachNoConnection: the organization has no connection at all, its own,
	// lent or released from the server.
	ReachNoConnection Reach = "no_connection"
	// ReachNoAlias: no level (repository, owner, server) names the alias.
	ReachNoAlias Reach = "no_alias"
	// ReachNotUsable: the alias exists but its connection is not one the owner
	// may use, or it does not serve the model.
	ReachNotUsable Reach = "not_usable"
	// ReachBudget: a cap leaves nothing for a run.
	ReachBudget Reach = "budget"
)

// AliasReach resolves what a workflow asks for as a run would, without a run:
// an alias, "connection/model" or a model by its name (AIRouteFor decides, so
// the answer is the run's), under the caps of the owner and, for a named
// workflow, its own caps. An empty model asks for connections only.
func (s *Store) AliasReach(project, model, workflow string) Reach {
	if s.reader != nil {
		return s.reader.AliasReach(project, model, workflow)
	}
	p, ok := projectTx(s.db, project)
	if !ok {
		return ReachNoConnection
	}
	if conns, err := s.AIConnectionsFor(p.OrgID); err != nil || len(conns) == 0 {
		return ReachNoConnection
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return ReachOK
	}
	run := WorkflowRun{OrgID: p.OrgID, Project: project, Workflow: workflow}
	_, err := s.AIRouteFor(run, model)
	var budget *AIBudgetError
	switch {
	case err == nil:
		return ReachOK
	case errors.As(err, &budget):
		return ReachBudget
	}
	// Not routable: say "no such alias" for a bare word nothing names, and
	// "not usable" when something names it but the owner may not use it.
	if _, isAlias := s.aiAliasOf(run, strings.ToLower(model)); !isAlias && !strings.Contains(model, "/") && !s.modelOnACandidate(p.OrgID, model) {
		return ReachNoAlias
	}
	return ReachNotUsable
}

// modelOnACandidate says whether a connection the owner or the server has
// serves a model of that name.
func (s *Store) modelOnACandidate(orgID int64, model string) bool {
	for _, c := range s.aiCandidates(orgID) {
		if _, ok := aiHasModel(c, model); ok {
			return true
		}
	}
	return false
}

// GardenFallback says whether the server has a connection that lives in
// llm.json (the gardener's key). "ctx garden run-due" falls back to it when
// the server's proxy gives no way to a model, so a missing alias or release
// does not stop the gardener where it exists.
func (s *Store) GardenFallback() bool {
	if s.reader != nil {
		return s.reader.GardenFallback()
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ai_connections WHERE org_id=0 AND from_file=1`).Scan(&n)
	return n > 0
}

// GardenActivity says what the gardener did for a namespace since a time: whether
// a run was recorded (garden_runs), and how many descriptions and notes it
// wrote with its harness outside any recorded run. The second number is the
// sign of a gardener that runs by a path the settings do not govern.
func (s *Store) GardenActivity(orgID int64, since time.Time) (recorded bool, outside int) {
	if s.reader != nil {
		return s.reader.GardenActivity(orgID, since)
	}
	from := since.UTC().Format(time.RFC3339)
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM garden_runs WHERE org_id=? AND started_at>=?`, orgID, from).Scan(&n)
	recorded = n > 0
	const covered = ` AND NOT EXISTS (SELECT 1 FROM garden_runs g WHERE g.org_id=? AND g.started_at<=%s AND (g.finished_at='' OR g.finished_at>=%s))`
	var ghosts, notes int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ghost_files WHERE harness='gardener' AND described_at>=? AND project IN (SELECT remote FROM projects WHERE org_id=?)`+
		fmt.Sprintf(covered, "described_at", "described_at"), from, orgID, orgID).Scan(&ghosts)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM knowledge WHERE harness='gardener' AND created_at>=? AND project IN (SELECT remote FROM projects WHERE org_id=?)`+
		fmt.Sprintf(covered, "created_at", "created_at"), from, orgID, orgID).Scan(&notes)
	return recorded, ghosts + notes
}

// PullRequestBranches are what the pull requests of a project tell about its
// branches: the default branch GitHub reported with the newest one ("" when
// none did) and the branches they were opened against.
func (s *Store) PullRequestBranches(project string) (def string, bases []string) {
	if s.reader != nil {
		return s.reader.PullRequestBranches(project)
	}
	_ = s.db.QueryRow(`SELECT default_branch FROM git_pull_requests WHERE project=? AND default_branch<>'' ORDER BY updated_at DESC, number DESC LIMIT 1`, project).Scan(&def)
	rows, err := s.db.Query(`SELECT DISTINCT base_ref FROM git_pull_requests WHERE project=? AND base_ref<>'' ORDER BY base_ref`, project)
	if err != nil {
		return def, nil
	}
	defer rows.Close()
	for rows.Next() {
		var b string
		if rows.Scan(&b) == nil {
			bases = append(bases, b)
		}
	}
	return def, bases
}

// SystemWorkflows are the blocks the server runs for a whole namespace; the
// tab Workflows marks and pins them.
var SystemWorkflows = []string{GardenBlock, DistillBlock}

// DistillBlock is the distiller of finished sessions among the system
// workflows. It runs as a service of its own and records no runs yet.
const DistillBlock = "ghosttree/distill"
