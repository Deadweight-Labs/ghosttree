package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const ciSHA = "0123456789abcdef0123456789abcdef01234567"

func checkRunBody(action, name, conclusion string, appID int64) string {
	return `{"action":"` + action + `","installation":{"id":5},"repository":{"full_name":"Deadweight-Labs/ghosttree"},
	  "check_run":{"id":901,"name":"` + name + `","head_sha":"` + ciSHA + `","conclusion":"` + conclusion + `","app":{"id":` + itoa(appID) + `}}}`
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestWebhookPassesFinishedChecksOnAndDropsTheAppsOwn(t *testing.T) {
	f := newFakeApp(t)
	app := f.app()
	var got []CIEvent
	app.SetCISync(func(ev CIEvent) error { got = append(got, ev); return nil })
	h := app.WebhookHandler(func(int64, []string, []string) error { return nil }, nil)

	if rec := deliver(t, h, "check_run", "whsec", checkRunBody("completed", "go-test", "success", 15368)); rec.Code != http.StatusNoContent || len(got) != 1 {
		t.Fatalf("a finished check run: %d %+v", rec.Code, got)
	}
	ev := got[0]
	if ev.InstallationID != 5 || ev.Remote != "github.com/deadweight-labs/ghosttree" || ev.HeadSHA != ciSHA || ev.Name != "go-test" || ev.Conclusion != "success" || ev.ID != 901 || ev.Kind != "check_run" {
		t.Fatalf("event: %+v", ev)
	}
	// Not finished: nothing. Written by this very App (id 77): nothing.
	got = nil
	deliver(t, h, "check_run", "whsec", checkRunBody("created", "go-test", "success", 15368))
	deliver(t, h, "check_run", "whsec", checkRunBody("completed", "ghosttree Review", "success", 77))
	if len(got) != 0 {
		t.Fatalf("started runs and the App's own checks are no evidence: %+v", got)
	}
	// A check suite.
	suite := `{"action":"completed","installation":{"id":5},"repository":{"full_name":"Deadweight-Labs/ghosttree"},
	  "check_suite":{"id":33,"head_sha":"` + ciSHA + `","conclusion":"success","app":{"id":15368,"name":"GitHub Actions"}}}`
	if rec := deliver(t, h, "check_suite", "whsec", suite); rec.Code != http.StatusNoContent || len(got) != 1 || got[0].Kind != "check_suite" || got[0].Name != "GitHub Actions" {
		t.Fatalf("a finished suite: %d %+v", rec.Code, got)
	}
}

func TestChecksNeedAValidSignatureAndAreAnsweredWithoutASink(t *testing.T) {
	f := newFakeApp(t)
	app := f.app()
	called := false
	app.SetCISync(func(CIEvent) error { called = true; return nil })
	h := app.WebhookHandler(func(int64, []string, []string) error { return nil }, nil)
	if rec := deliver(t, h, "check_run", "forged", checkRunBody("completed", "go-test", "success", 1)); rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("a forged signature: %d, called=%v", rec.Code, called)
	}
	// A server without a sink still answers: GitHub does not retry for ever.
	plain := f.app().WebhookHandler(func(int64, []string, []string) error { return nil }, nil)
	if rec := deliver(t, plain, "check_run", "whsec", checkRunBody("completed", "go-test", "success", 1)); rec.Code != http.StatusNoContent {
		t.Fatalf("no sink: %d", rec.Code)
	}
	// An error of the sink is an error answer (GitHub redelivers) without text.
	failing := f.app()
	failing.SetCISync(func(CIEvent) error { return errors.New("db is down with secret details") })
	var reported error
	h2 := failing.WebhookHandler(func(int64, []string, []string) error { return nil }, func(err error) { reported = err })
	rec := deliver(t, h2, "check_run", "whsec", checkRunBody("completed", "go-test", "success", 1))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret") || reported == nil {
		t.Fatalf("sink error: %d %q", rec.Code, rec.Body.String())
	}
}

func TestParseCIEventRefusesWhatIsNotShapedLikeOne(t *testing.T) {
	for name, body := range map[string]string{
		"no commit":      strings.Replace(checkRunBody("completed", "x", "success", 1), ciSHA, "main", 1),
		"no name":        checkRunBody("completed", "", "success", 1),
		"no conclusion":  checkRunBody("completed", "x", "", 1),
		"not json":       "{",
		"no install":     strings.Replace(checkRunBody("completed", "x", "success", 1), `"installation":{"id":5}`, `"installation":{"id":0}`, 1),
		"repo not owner": strings.Replace(checkRunBody("completed", "x", "success", 1), "Deadweight-Labs/ghosttree", "a/b/c", 1),
	} {
		if ev, ok := ParseCIEvent("check_run", []byte(body)); ok {
			t.Errorf("%s: accepted %+v", name, ev)
		}
	}
	if _, ok := ParseCIEvent("push", []byte(checkRunBody("completed", "x", "success", 1))); ok {
		t.Error("another event is no check")
	}
}

func TestMemberEventsAreParsedAndPassedOn(t *testing.T) {
	f := newFakeApp(t)
	app := f.app()
	var got []MemberEvent
	app.SetMemberSync(func(ev MemberEvent) error { got = append(got, ev); return nil })
	h := app.WebhookHandler(func(int64, []string, []string) error { return nil }, nil)
	body := func(action string) string {
		return `{"action":"` + action + `","installation":{"id":5},"organization":{"login":"Deadweight-Labs"},"membership":{"role":"admin","user":{"login":"octocat","id":583231}}}`
	}
	for _, action := range []string{"member_added", "member_removed", "member_invited", "renamed"} {
		if rec := deliver(t, h, "organization", "whsec", body(action)); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: %d", action, rec.Code)
		}
	}
	if len(got) != 2 || got[0].Action != "added" || got[1].Action != "removed" || got[0].Org != "deadweight-labs" || got[0].ID != 583231 || got[0].Login != "octocat" || got[0].InstallationID != 5 {
		t.Fatalf("events: %+v", got)
	}
	// The role GitHub reports is not read at all: it can never become a role here.
	if _, ok := ParseMemberEvent("organization", []byte(strings.Replace(body("member_added"), `"octocat"`, `"bad name!"`, 1))); ok {
		t.Fatal("a login in no GitHub syntax is refused")
	}
	if rec := deliver(t, h, "organization", "wrong", body("member_added")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("forged: %d", rec.Code)
	}
}

func TestOrgMembersReadsThroughAMembersReadTokenAndNamesAMissingRight(t *testing.T) {
	f := newFakeApp(t)
	status := http.StatusOK
	mux := f.srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("GET /orgs/{org}/members", func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			http.Error(w, "no", status)
			return
		}
		if r.PathValue("org") != "Deadweight-Labs" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer itok-") {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[{"login":"octocat","id":583231},{"login":"bad name!","id":7},{"login":"zero","id":0}]`))
	})
	app := f.app()
	list, err := app.OrgMembers(context.Background(), 5, "Deadweight-Labs")
	if err != nil || len(list) != 1 || list[0].Login != "octocat" || list[0].ID != 583231 {
		t.Fatalf("members: %+v %v", list, err)
	}
	f.mu.Lock()
	req := f.tokenReq[len(f.tokenReq)-1]
	f.mu.Unlock()
	perms, _ := req["permissions"].(map[string]any)
	if len(perms) != 1 || perms["members"] != "read" {
		t.Fatalf("the token is limited to Members: read: %v", req)
	}
	status = http.StatusForbidden
	if _, err := app.OrgMembers(context.Background(), 5, "Deadweight-Labs"); !errors.Is(err, ErrPermissionMissing) {
		t.Fatalf("a missing right: %v", err)
	}
	if _, err := app.OrgMembers(context.Background(), 5, "a/b"); err == nil {
		t.Fatal("an org name with a slash is refused")
	}
	var _ MemberLister = app
	_ = httptest.NewRecorder
}
