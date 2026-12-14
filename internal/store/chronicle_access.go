package store

import (
	"strconv"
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
	read := a.chronicleRefReader(project)
	for _, e := range list {
		if a.ChronicleBranchVisible(project, e.Branch) {
			out = append(out, read.filter(e))
		}
	}
	return out, nil
}

// chronicleRefs says which references of an entry the viewer may read. It is the one place
// every way out of the chronicle (page, API, feed, MCP, CLI, inbox) goes through, so that
// none shows a reference the viewer could not open: a feature through FeatureView, a package
// through the packages of the project the viewer sees, a pull request through PullRequestView.
type chronicleRefs struct {
	a       *ProjectAccess
	project string
	pkgs    map[int64]bool
	cache   map[string]bool
}

func (a *ProjectAccess) chronicleRefReader(project string) *chronicleRefs {
	return &chronicleRefs{a: a, project: project, cache: map[string]bool{}}
}

// Readable says whether the viewer may see the reference.
func (c *chronicleRefs) Readable(ref string) bool {
	if ok, seen := c.cache[ref]; seen {
		return ok
	}
	ok := false
	n, err := strconv.ParseInt(strings.TrimLeft(ref, "FEATPKGR-#"), 10, 64)
	if err == nil && n > 0 && ChronicleRefOK(ref) {
		switch {
		case strings.HasPrefix(ref, "FEAT-"):
			f, err := c.a.FeatureView(n)
			ok = err == nil && f.Project == c.project
		case strings.HasPrefix(ref, "PKG-"):
			if c.pkgs == nil {
				c.pkgs = map[int64]bool{}
				if list, err := c.a.PackagesOfProject(c.project, ""); err == nil {
					for _, p := range list {
						c.pkgs[p.ID] = true
					}
				}
			}
			ok = c.pkgs[n]
		default:
			_, err := c.a.PullRequestView(c.project, n)
			ok = err == nil
		}
	}
	c.cache[ref] = ok
	return ok
}

// filter returns the entry with the references the viewer may read.
func (c *chronicleRefs) filter(e ChronicleEntryRow) ChronicleEntryRow {
	var refs []string
	for _, r := range e.Refs {
		if c.Readable(r) {
			refs = append(refs, r)
		}
	}
	e.Refs = refs
	return e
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
	return a.chronicleRefReader(e.Project).filter(e), nil
}

// ChronicleVersions reads the versions of an entry; only an owner (chronicle.edit) may.
func (a *ProjectAccess) ChronicleVersions(id int64) ([]ChronicleVersion, error) {
	e, err := a.ChronicleEntry(id)
	if err != nil {
		return nil, err
	}
	// Earlier texts are for those who may edit: what an owner took out stays out for everybody else.
	if !a.CanEditChronicle(e.Project) {
		return nil, ErrAccessForbidden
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

// WithdrawChronicle takes an entry back as the viewer, an owner: the entry and its
// versions are gone (KN-5766: entries are published without acceptance, so an owner needs
// a way back).
func (a *ProjectAccess) WithdrawChronicle(id int64) error {
	e, err := a.ChronicleEntry(id)
	if err != nil {
		return err
	}
	if !a.CanEditChronicle(e.Project) {
		return ErrAccessForbidden
	}
	return a.st.RetireChronicle(id)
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
	readers := map[string]*chronicleRefs{}
	for _, e := range list {
		if a.ChronicleReadable(e.Project) && a.ChronicleBranchVisible(e.Project, e.Branch) {
			if readers[e.Project] == nil {
				readers[e.Project] = a.chronicleRefReader(e.Project)
			}
			out = append(out, readers[e.Project].filter(e))
		}
	}
	return out, nil
}
