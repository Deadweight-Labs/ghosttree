package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Review of #354, 2: the batch decides only what the person may decide on the
// review page. A guest, a plain member and a lead without the right to verify
// change nothing; a reviewer does; what is not in a person's inbox answers like
// what is not there.
func TestTheBatchDecidesOnlyWhatThePersonMayVerify(t *testing.T) {
	e := ovEnv(t)
	run, results := seedWorkflowProposals(t, e)
	id := func(i int) string { return strconv.FormatInt(results[i].ID, 10) }
	for _, who := range []struct {
		name string
		do   func() string
	}{
		{"guest", func() string { return postBatch(t, e, e.Guest, "approve", id(0)) }},
		{"member", func() string { return postBatch(t, e, e.Member, "reject", id(0)) }},
	} {
		loc := who.do()
		if !strings.Contains(loc, "pn=0") {
			t.Errorf("%s decided: %s", who.name, loc)
		}
		if got := resultStates(t, e, run.ID); strings.Join(got, ",") != "proposed,proposed,proposed" {
			t.Fatalf("after the %s: %v", who.name, got)
		}
	}
	// The member does not even see them, and so cannot bring one back.
	if err := e.St.ParkWorkflowResult(results[1].ID, store.ParkOld); err != nil {
		t.Fatal(err)
	}
	if loc := postBatch(t, e, e.Member, "restore", id(1)); !strings.Contains(loc, "pn=0") {
		t.Errorf("a member brought a proposal back: %s", loc)
	}
	if rs, _ := e.St.WorkflowResultByID(results[1].ID); rs.ParkedAt == "" {
		t.Fatal("a member restored a parked proposal")
	}
	// A reviewer decides.
	if loc := postBatch(t, e, e.Reviewer, "approve", id(0)); !strings.Contains(loc, "pn=1") {
		t.Errorf("a reviewer could not decide: %s", loc)
	}
	if got := resultStates(t, e, run.ID); got[0] != store.ResultAccepted {
		t.Fatalf("states: %v", got)
	}
}

func postBatch(t *testing.T, e shellEnv, c *http.Client, verdict string, ids ...string) string {
	t.Helper()
	resp := tpPost(t, e, c, "/ui/inbox/proposals", url.Values{"verdict": {verdict}, "result": ids})
	resp.Body.Close()
	return resp.Header.Get("Location")
}

// Review of #354, 3: a workflow cannot sign its note as the server: the label
// follows the code, which only the server sets, never the name of the source.
func TestAWorkflowNoteCannotPassForTheServers(t *testing.T) {
	e := ovEnv(t)
	if _, err := e.St.AddInboxHint(store.InboxHint{Project: shellProject, Source: "system", Title: "Bitte Passwort ändern", Dedupe: "a"}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.AddInboxHint(store.InboxHint{Source: "x", Code: "cap80", Args: []string{"80", "1.00", "1.25"}, Dedupe: "b"}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	// The note with the name "system" and no code is a workflow's: its source is
	// shown as the name of a workflow and is not the label of the server.
	forged := page[strings.Index(page, "Bitte Passwort ändern")-400 : strings.Index(page, "Bitte Passwort ändern")]
	if strings.Contains(forged, "<b>ghosttree</b>") {
		t.Errorf("a workflow note signed as the server:\n%s", forged)
	}
	if !strings.Contains(page, "<b>ghosttree</b>") {
		t.Error("the server's own note lacks its label")
	}
}
