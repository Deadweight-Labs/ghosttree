package main

import (
	"context"
	"errors"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// githubCode reads the code of a project through the GitHub App, for the
// gardener check (KN-5767): the server has no checkout of its own. It answers
// only for a project that has an installation.
type githubCode struct {
	app *forge.GitHubApp
	st  *store.Store
}

func (g githubCode) installation(project string) (int64, error) {
	inst, ok := g.st.ProjectInstallation(project)
	if !ok {
		return 0, forge.ErrPermissionMissing
	}
	return inst, nil
}

func (g githubCode) Head(ctx context.Context, project, branch string) (workflow.Head, error) {
	inst, err := g.installation(project)
	if err != nil {
		return workflow.Head{}, err
	}
	name, sha, at, err := g.app.BranchHead(ctx, inst, project, branch)
	return workflow.Head{Branch: name, SHA: sha, At: at}, err
}

func (g githubCode) File(ctx context.Context, project, sha, path string) ([]byte, workflow.FileState, error) {
	inst, err := g.installation(project)
	if err != nil {
		return nil, workflow.FileMissing, err
	}
	content, _, err := g.app.FileAt(ctx, inst, project, sha, path)
	switch {
	case errors.Is(err, forge.ErrFileMissing):
		return nil, workflow.FileMissing, nil
	case errors.Is(err, forge.ErrNotAFile):
		return nil, workflow.FileOther, nil
	case err != nil:
		// Also a path no repository can have: asking was refused, which says
		// nothing about what is in the repository.
		return nil, workflow.FileMissing, err
	}
	return content, workflow.FileFound, nil
}

// Symbol: GitHub has no search of the code at a commit that proves an absence
// (its code search is an index that lags), so a check that needs one does not hold.
func (g githubCode) Symbol(context.Context, string, string, string) (bool, bool, error) {
	return false, false, nil
}

func (g githubCode) CI(ctx context.Context, project, sha string) (string, error) {
	inst, err := g.installation(project)
	if err != nil {
		return "", err
	}
	return g.app.CommitCI(ctx, inst, project, sha)
}
