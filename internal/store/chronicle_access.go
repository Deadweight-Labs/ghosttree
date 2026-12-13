package store

import (
	"strings"
)

// Reading and editing the chronicle through the rights of a viewer (REQ-836). Whoever
// may read the requests of the repository reads its chronicle, on the branches they
// see: a viewer without all branches of the project (a guest) gets the default branch
// only, and no entry of another branch, so that no branch name reaches them through the
// story. Editing is for an owner of the project.

// ChronicleReadable says whether the viewer may read the chronicle of the project.
func (a *ProjectAccess) ChronicleReadable(project string) bool {
	return a != nil && a.GateList(project, ResRequest, true) == nil && a.Allow(project, ResRequest, ActRead, Object{})
}

// ChronicleBranchVisible says whether the viewer may see entries of the branch.
func (a *ProjectAccess) ChronicleBranchVisible(project, branch string) bool {
	return a.BranchView(project, branch) != ""
}

// ChronicleList reads the entries of a project the viewer may read.
func (a *ProjectAccess) ChronicleList(project string, f ChronicleFilter) ([]ChronicleEntryRow, error) {
	project = scopeNormalize(strings.TrimSpace(project))
	if err := a.GateList(project, ResRequest, true); err != nil {
		return nil, err
	}
	if !a.ChronicleReadable(project) {
		return nil, nil
	}
	if f.Branch != "" && !a.ChronicleBranchVisible(project, f.Branch) {
		return nil, nil
	}
	list, err := a.st.ChronicleList(project, f)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, e := range list {
		if a.ChronicleBranchVisible(project, e.Branch) {
			out = append(out, e)
		}
	}
	return out, nil
}

// ChronicleBranches are the branches with entries that the viewer sees.
func (a *ProjectAccess) ChronicleBranches(project string) ([]string, error) {
	project = scopeNormalize(strings.TrimSpace(project))
	if !a.ChronicleReadable(project) {
		return nil, nil
	}
	all, err := a.st.ChronicleBranches(project)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, b := range all {
		if a.ChronicleBranchVisible(project, b) {
			out = append(out, b)
		}
	}
	return out, nil
}

// ChronicleEntry reads one entry; an entry the viewer may not read is as unknown as one that
// does not exist.
func (a *ProjectAccess) ChronicleEntry(id int64) (ChronicleEntryRow, error) {
	e, err := a.st.ChronicleByID(id)
	if err != nil {
		a.Filtered()
		return e, ErrChronicleNotFound
	}
	if !a.ChronicleReadable(e.Project) || !a.ChronicleBranchVisible(e.Project, e.Branch) {
		a.Filtered()
		return ChronicleEntryRow{}, ErrChronicleNotFound
	}
	return e, nil
}

// ChronicleVersions reads the versions of an entry the viewer may read.
func (a *ProjectAccess) ChronicleVersions(id int64) ([]ChronicleVersion, error) {
	if _, err := a.ChronicleEntry(id); err != nil {
		return nil, err
	}
	return a.st.ChronicleVersions(id)
}

// CanEditChronicle says whether the viewer is a person who owns the project.
func (a *ProjectAccess) CanEditChronicle(project string) bool {
	return a != nil && strings.HasPrefix(a.principal.ID, "person:") && a.Can(scopeNormalize(project), RightChronicleEdit)
}

// EditChronicle changes the text of an entry as the viewer; a new version records them.
func (a *ProjectAccess) EditChronicle(id int64, headline, body string, open []string) error {
	e, err := a.ChronicleEntry(id)
	if err != nil {
		return err
	}
	if !a.CanEditChronicle(e.Project) {
		return ErrAccessForbidden
	}
	return a.st.EditChronicle(id, a.editorName(), headline, body, open)
}

// ConfirmChronicle marks an automatic entry as read by the viewer, an owner.
func (a *ProjectAccess) ConfirmChronicle(id int64) error {
	e, err := a.ChronicleEntry(id)
	if err != nil {
		return err
	}
	if !a.CanEditChronicle(e.Project) {
		return ErrAccessForbidden
	}
	return a.st.ConfirmChronicle(id, a.editorName())
}

func (a *ProjectAccess) editorName() string {
	if l := strings.TrimSpace(a.principal.Label); l != "" {
		return l
	}
	return a.principal.ID
}

// ChronicleInbox are the entries that are for the viewer by what they follow, readable by them.
func (a *ProjectAccess) ChronicleInbox(days, limit int) ([]ChronicleEntryRow, error) {
	list, err := a.st.ChronicleDeliveries(a.principal.ID, days, limit)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, e := range list {
		if a.ChronicleReadable(e.Project) && a.ChronicleBranchVisible(e.Project, e.Branch) {
			out = append(out, e)
		}
	}
	return out, nil
}
