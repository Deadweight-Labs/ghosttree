package main

import (
	"context"
	"errors"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// githubCode reads the default branch of a project through the GitHub App, for
// the gardener check (KN-5767): the server has no checkout of its own. It
// answers only for a project that has an installation.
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

func (g githubCode) Head(ctx context.Context, project string) (string, string, error) {
	inst, err := g.installation(project)
	if err != nil {
		return "", "", err
	}
	return g.app.DefaultBranchHead(ctx, inst, project)
}

func (g githubCode) File(ctx context.Context, project, sha, path string) ([]byte, bool, error) {
	inst, err := g.installation(project)
	if err != nil {
		return nil, false, err
	}
	content, _, err := g.app.FileAt(ctx, inst, project, sha, path)
	switch {
	case errors.Is(err, forge.ErrFileMissing):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	}
	return content, true, nil
}

// Symbol: GitHub has no search of the code at a commit that proves an absence
// (its code search is an index that lags), so a check that needs one does not hold.
func (g githubCode) Symbol(context.Context, string, string, string) (bool, bool, error) {
	return false, false, nil
}
