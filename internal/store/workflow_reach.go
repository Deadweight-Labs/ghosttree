package store

import (
	"errors"
	"strings"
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

// AliasReach resolves an alias for a project the way a run would, without a
// run. An empty alias asks for connections only.
func (s *Store) AliasReach(project, alias string) Reach {
	if s.reader != nil {
		return s.reader.AliasReach(project, alias)
	}
	p, ok := projectTx(s.db, project)
	if !ok {
		return ReachNoConnection
	}
	if conns, err := s.AIConnectionsFor(p.OrgID); err != nil || len(conns) == 0 {
		return ReachNoConnection
	}
	alias = strings.ToLower(strings.TrimSpace(alias))
	if alias == "" {
		return ReachOK
	}
	run := WorkflowRun{OrgID: p.OrgID, Project: project}
	if _, ok := s.aiAliasOf(run, alias); !ok {
		return ReachNoAlias
	}
	_, err := s.AIRouteFor(run, alias)
	var budget *AIBudgetError
	switch {
	case err == nil:
		return ReachOK
	case errors.As(err, &budget):
		return ReachBudget
	default:
		return ReachNotUsable
	}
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
