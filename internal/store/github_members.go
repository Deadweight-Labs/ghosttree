package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// The comparison of the members of a GitHub organization with the members of the
// ghosttree organization (REQ-613 AC-3). It only shows. Nothing in this file
// adds or removes a member, changes a role or sends an invitation: the owner of
// the organization reads the suggestions and acts on them with the usual forms,
// and an owner role is never a suggestion (KN-5670: what grants rights is
// decided by a person).
//
// Per connected source the owner switches the comparison on, loads the list of
// GitHub members once (the preview, before anything else), and from then on the
// webhook keeps the list current. A GitHub account is matched to a ghosttree
// account only through a link GitHub proved itself (verified, by the number),
// never by name or address.

// GitHubMember is a member of a GitHub organization.
type GitHubMember struct {
	ID    int64
	Login string
}

// Kinds of a row of the comparison.
const (
	// MemberInvite: on GitHub with a linked account that the organization here
	// does not know. The row says only that; the name stays with the account.
	MemberInvite = "invite"
	// MemberUnlinked: on GitHub, no ghosttree account is linked to the number.
	MemberUnlinked = "unlinked"
	// MemberLeft: in the organization here with a proven GitHub link, but no longer
	// on GitHub. The owner decides whether that matters here.
	MemberLeft = "left"
)

// MemberRow is one line of the comparison that wants a look.
type MemberRow struct {
	Kind string
	// Login is the GitHub login (empty for MemberLeft when the last known login
	// is gone); Name is the ghosttree account, empty for MemberUnlinked.
	Login, Name string
	// Role is the organization role of a MemberLeft account (owner or member).
	Role string
	// Account is the principal of the ghosttree account, for the owner's forms.
	Account string
}

// MemberComparison is the preview for one source.
type MemberComparison struct {
	Enabled   bool
	FetchedAt string
	// Matched counts members present on both sides.
	Matched int
	// GitHub is the size of the loaded list.
	GitHub int
	Rows   []MemberRow
}

const maxMemberRows = 200

func (s *Store) sourceForOwnerTx(tx *sql.Tx, actor, orgID int64, login string) (int64, error) {
	if !orgCanTx(tx, orgID, actor, RightOrgProjects) {
		return 0, ErrNotOrgOwner
	}
	var id int64
	err := tx.QueryRow(`SELECT id FROM git_sources WHERE org_id=? AND kind=? AND login=?`, orgID, SourceGitHub, strings.ToLower(strings.TrimSpace(login))).Scan(&id)
	if err != nil {
		return 0, ErrSourceNotFound
	}
	return id, nil
}

// SetSourceMemberCompare switches the comparison of a source on or off. Switched
// off, the list that was loaded is dropped.
func (s *Store) SetSourceMemberCompare(actorPrincipal string, orgID int64, login string, on bool) error {
	if s.writer != nil {
		return queueWrite(s, []any{actorPrincipal, orgID, login, on}, func(d *Store, p []any) error {
			return d.SetSourceMemberCompare(p[0].(string), p[1].(int64), p[2].(string), p[3].(bool))
		})
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := s.sourceForOwnerTx(tx, actor, orgID, login)
	if err != nil {
		return err
	}
	v := 0
	if on {
		v = 1
	}
	if _, err := tx.Exec(`UPDATE git_sources SET member_compare=? WHERE id=?`, v, id); err != nil {
		return err
	}
	if !on {
		if _, err := tx.Exec(`DELETE FROM github_org_members WHERE source_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE git_sources SET members_fetched_at='' WHERE id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceSourceMembers stores the list of members that was just read from GitHub
// (the preview). It needs the comparison to be switched on and the owner's right.
func (s *Store) ReplaceSourceMembers(actorPrincipal string, orgID int64, login string, list []GitHubMember) error {
	if s.writer != nil {
		return queueWrite(s, []any{actorPrincipal, orgID, login, list}, func(d *Store, p []any) error {
			return d.ReplaceSourceMembers(p[0].(string), p[1].(int64), p[2].(string), p[3].([]GitHubMember))
		})
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := s.sourceForOwnerTx(tx, actor, orgID, login)
	if err != nil {
		return err
	}
	var on int
	if err := tx.QueryRow(`SELECT member_compare FROM git_sources WHERE id=?`, id).Scan(&on); err != nil || on != 1 {
		return fmt.Errorf("%w: the comparison is switched off for this source", ErrInvalidInput)
	}
	// An empty list is no list: GitHub answering nothing (a failed read, a missing
	// permission shown as empty) must not blank a comparison.
	valid := 0
	for _, m := range list {
		if m.ID > 0 && ValidGitHubLogin(m.Login) {
			valid++
		}
	}
	if valid == 0 {
		return fmt.Errorf("%w: GitHub gave no members", ErrInvalidInput)
	}
	if _, err := tx.Exec(`DELETE FROM github_org_members WHERE source_id=?`, id); err != nil {
		return err
	}
	ts := now()
	for _, m := range list {
		if m.ID <= 0 || !ValidGitHubLogin(m.Login) {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO github_org_members(source_id, github_id, login, seen_at) VALUES(?,?,?,?)`, id, m.ID, m.Login, ts); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE git_sources SET members_fetched_at=? WHERE id=?`, ts, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ApplyGitHubMemberEvent keeps the loaded list current with a join or a leave
// that GitHub reports. It does nothing for an installation that is no source of
// the organization named in the event, for a source with the comparison off and
// for a source whose list was never loaded (the preview comes first). It changes
// no member of the ghosttree organization.
func (s *Store) ApplyGitHubMemberEvent(installationID int64, org, action string, m GitHubMember) error {
	if s.writer != nil {
		return queueWrite(s, []any{installationID, org, action, m}, func(d *Store, p []any) error {
			return d.ApplyGitHubMemberEvent(p[0].(int64), p[1].(string), p[2].(string), p[3].(GitHubMember))
		})
	}
	if installationID <= 0 || m.ID <= 0 || !ValidGitHubLogin(m.Login) || (action != "added" && action != "removed") {
		return nil
	}
	var id int64
	var on int
	var fetched string
	err := s.db.QueryRow(`SELECT id, member_compare, members_fetched_at FROM git_sources WHERE installation_id=? AND kind=? AND login=?`,
		installationID, SourceGitHub, strings.ToLower(org)).Scan(&id, &on, &fetched)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if on != 1 || fetched == "" {
		return nil
	}
	if action == "removed" {
		_, err = s.db.Exec(`DELETE FROM github_org_members WHERE source_id=? AND github_id=?`, id, m.ID)
		return err
	}
	_, err = s.db.Exec(`INSERT OR REPLACE INTO github_org_members(source_id, github_id, login, seen_at) VALUES(?,?,?,?)`, id, m.ID, m.Login, now())
	return err
}

// MemberCompare reads the comparison of one source for an owner of the
// organization. Only the owner sees it: it names GitHub logins.
func (s *Store) MemberCompare(actorPrincipal string, orgID int64, login string) (MemberComparison, error) {
	if s.reader != nil {
		return s.reader.MemberCompare(actorPrincipal, orgID, login)
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return MemberComparison{}, err
	}
	if !orgCanTx(s.db, orgID, actor, RightOrgProjects) {
		return MemberComparison{}, ErrNotOrgOwner
	}
	var id int64
	var on int
	var fetched string
	if err := s.db.QueryRow(`SELECT id, member_compare, members_fetched_at FROM git_sources WHERE org_id=? AND kind=? AND login=?`,
		orgID, SourceGitHub, strings.ToLower(strings.TrimSpace(login))).Scan(&id, &on, &fetched); err != nil {
		return MemberComparison{}, ErrSourceNotFound
	}
	out := MemberComparison{Enabled: on == 1, FetchedAt: fetched}
	if on != 1 || fetched == "" {
		return out, nil
	}
	// The GitHub side, with the ghosttree account a proven link names.
	rows, err := s.db.Query(`SELECT m.github_id, m.login, COALESCE(g.account_id,0), COALESCE(p.name,''), COALESCE(o.role,'')
		FROM github_org_members m
		LEFT JOIN account_github g ON g.github_id=m.github_id AND g.verified=1 AND g.github_id>0
		LEFT JOIN persons p ON p.id=g.account_id AND p.state='active'
		LEFT JOIN org_members o ON o.org_id=? AND o.account_id=g.account_id
		WHERE m.source_id=? ORDER BY lower(m.login)`, orgID, id)
	if err != nil {
		return out, err
	}
	onGitHub := map[int64]bool{}
	for rows.Next() {
		var gid, account int64
		var gl, name, role string
		if err := rows.Scan(&gid, &gl, &account, &name, &role); err != nil {
			rows.Close()
			return out, err
		}
		out.GitHub++
		switch {
		case account == 0 || name == "":
			out.Rows = append(out.Rows, MemberRow{Kind: MemberUnlinked, Login: gl})
		case role == "":
			// An account the organization does not know (no member, no guest) is not
			// named to its owner: only that a linked account exists.
			out.Rows = append(out.Rows, MemberRow{Kind: MemberInvite, Login: gl})
		default:
			out.Matched++
			onGitHub[account] = true
		}
	}
	rows.Close()
	// The ghosttree side: members with a proven link whose number is not in the list.
	left, err := s.db.Query(`SELECT o.account_id, p.name, o.role, g.login
		FROM org_members o
		JOIN persons p ON p.id=o.account_id AND p.state='active'
		JOIN account_github g ON g.account_id=o.account_id AND g.verified=1 AND g.github_id>0
		WHERE o.org_id=? AND g.github_id NOT IN (SELECT github_id FROM github_org_members WHERE source_id=?)
		ORDER BY lower(p.name)`, orgID, id)
	if err != nil {
		return out, err
	}
	defer left.Close()
	for left.Next() {
		var account int64
		var name, role, gl string
		if err := left.Scan(&account, &name, &role, &gl); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, MemberRow{Kind: MemberLeft, Login: gl, Name: name, Role: role, Account: principalOfID(account)})
	}
	if err := left.Err(); err != nil {
		return out, err
	}
	sort.SliceStable(out.Rows, func(i, j int) bool { return memberKindRank(out.Rows[i].Kind) < memberKindRank(out.Rows[j].Kind) })
	if len(out.Rows) > maxMemberRows {
		out.Rows = out.Rows[:maxMemberRows]
	}
	return out, nil
}

func memberKindRank(k string) int {
	switch k {
	case MemberInvite:
		return 0
	case MemberLeft:
		return 1
	}
	return 2
}
