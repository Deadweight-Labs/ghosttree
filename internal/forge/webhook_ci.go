package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CI results and member changes from GitHub (REQ-613). Both arrive as webhook
// events of the App and are passed on as plain values; what they mean is the
// store's business. Every text field is foreign data: the parsers only check
// the shape, the store cleans and bounds the text before it keeps any of it.

// CIEvent is a finished check run or check suite at a commit.
type CIEvent struct {
	InstallationID int64
	// Remote is the repository of the event (github.com/owner/repo, lower case).
	Remote  string
	HeadSHA string
	// Kind is check_run or check_suite. Name is the name of the check run, or the
	// name of the App that made the suite.
	Kind, Name string
	// ID is the number of the check run or suite at GitHub.
	ID int64
	// Conclusion is what GitHub reports (success, failure, neutral, ...).
	Conclusion string
	// AppID is the App that wrote the check. The checks of ghosttree itself are
	// left out by the receiver.
	AppID int64
}

// CISync takes a finished check run or suite.
type CISync func(CIEvent) error

// ParseCIEvent reads a check_run or check_suite event with the action completed.
// ok is false for everything else and for a body that does not have the shape.
func ParseCIEvent(event string, body []byte) (CIEvent, bool) {
	if event != "check_run" && event != "check_suite" {
		return CIEvent{}, false
	}
	var p struct {
		Action       string `json:"action"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		CheckRun struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			HeadSHA    string `json:"head_sha"`
			Conclusion string `json:"conclusion"`
			App        struct {
				ID int64 `json:"id"`
			} `json:"app"`
		} `json:"check_run"`
		CheckSuite struct {
			ID         int64  `json:"id"`
			HeadSHA    string `json:"head_sha"`
			Conclusion string `json:"conclusion"`
			App        struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"app"`
		} `json:"check_suite"`
	}
	if json.Unmarshal(body, &p) != nil || p.Action != "completed" {
		return CIEvent{}, false
	}
	ev := CIEvent{InstallationID: p.Installation.ID, Remote: remoteOf(p.Repository.FullName), Kind: event}
	if event == "check_run" {
		ev.ID, ev.Name, ev.HeadSHA, ev.Conclusion, ev.AppID = p.CheckRun.ID, p.CheckRun.Name, p.CheckRun.HeadSHA, p.CheckRun.Conclusion, p.CheckRun.App.ID
	} else {
		ev.ID, ev.Name, ev.HeadSHA, ev.Conclusion, ev.AppID = p.CheckSuite.ID, p.CheckSuite.App.Name, p.CheckSuite.HeadSHA, p.CheckSuite.Conclusion, p.CheckSuite.App.ID
	}
	ev.HeadSHA = strings.ToLower(ev.HeadSHA)
	if ev.Remote == "" || ev.InstallationID <= 0 || ev.ID <= 0 || ev.Name == "" || ev.Conclusion == "" || !hexSHA(ev.HeadSHA) {
		return CIEvent{}, false
	}
	return ev, true
}

// MemberEvent is a person joining or leaving a GitHub organization.
type MemberEvent struct {
	InstallationID int64
	// Org is the login of the organization, lower case.
	Org string
	// Action is added or removed.
	Action string
	Login  string
	ID     int64
}

// MemberSync takes a member change of an organization.
type MemberSync func(MemberEvent) error

// ParseMemberEvent reads an organization event with the action member_added or
// member_removed (member_invited is not a membership yet).
func ParseMemberEvent(event string, body []byte) (MemberEvent, bool) {
	if event != "organization" {
		return MemberEvent{}, false
	}
	var p struct {
		Action       string `json:"action"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Organization struct {
			Login string `json:"login"`
		} `json:"organization"`
		Membership struct {
			User struct {
				Login string `json:"login"`
				ID    int64  `json:"id"`
			} `json:"user"`
		} `json:"membership"`
	}
	if json.Unmarshal(body, &p) != nil {
		return MemberEvent{}, false
	}
	var action string
	switch p.Action {
	case "member_added":
		action = "added"
	case "member_removed":
		action = "removed"
	default:
		return MemberEvent{}, false
	}
	u := p.Membership.User
	if p.Installation.ID <= 0 || p.Organization.Login == "" || u.ID <= 0 || len(u.Login) < 1 || len(u.Login) > 39 || !loginSyntax.MatchString(u.Login) {
		return MemberEvent{}, false
	}
	return MemberEvent{InstallationID: p.Installation.ID, Org: strings.ToLower(p.Organization.Login), Action: action, Login: u.Login, ID: u.ID}, true
}

// SetCISync makes the webhook pass finished check runs and suites on. Call it
// before the handler serves.
func (g *GitHubApp) SetCISync(f CISync) { g.ciSync = f }

// SetMemberSync makes the webhook pass member changes of organizations on.
func (g *GitHubApp) SetMemberSync(f MemberSync) { g.memberSync = f }

// OrgMember is a member of a GitHub organization.
type OrgMember struct {
	Login string
	ID    int64
}

// maxOrgMemberPages bounds one read of the member list (100 per page).
const maxOrgMemberPages = 20

// OrgMembers lists the members of an organization through the installation,
// with a token limited to "Members: read" (an organization permission the App
// has to be granted). A missing permission is ErrPermissionMissing.
func (g *GitHubApp) OrgMembers(ctx context.Context, installationID int64, org string) ([]OrgMember, error) {
	if org == "" || strings.ContainsAny(org, "/ ?#") {
		return nil, fmt.Errorf("org members: not an organization login")
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"members": "read"})
	if err != nil {
		return nil, tokenRefusal(err)
	}
	var out []OrgMember
	for page := 1; page <= maxOrgMemberPages; page++ {
		var list []struct {
			Login string `json:"login"`
			ID    int64  `json:"id"`
		}
		path := fmt.Sprintf("/orgs/%s/members?per_page=100&page=%d", url.PathEscape(org), page)
		if err := g.getAs(ctx, tok, path, &list); err != nil {
			var se *statusError
			if errors.As(err, &se) && (se.code == http.StatusForbidden || se.code == http.StatusUnauthorized) {
				return nil, ErrPermissionMissing
			}
			return nil, err
		}
		for _, m := range list {
			if m.ID > 0 && len(m.Login) >= 1 && len(m.Login) <= 39 && loginSyntax.MatchString(m.Login) {
				out = append(out, OrgMember{Login: m.Login, ID: m.ID})
			}
		}
		if len(list) < 100 {
			break
		}
	}
	return out, nil
}
