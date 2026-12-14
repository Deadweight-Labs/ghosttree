package forge

import (
	"net/http"
	"testing"
)

// publicized und privatized gehen an den Empfänger, alles andere nicht.
func TestVisibilityEventsReachTheVisibilityHook(t *testing.T) {
	f := newFakeApp(t)
	type call struct {
		remote  string
		private bool
	}
	var got []call
	h := f.app().WebhookHandlerWithVisibility(func(int64, []string, []string) error { return nil }, nil, nil,
		func(remote string, private bool) error { got = append(got, call{remote, private}); return nil }, nil)
	body := func(action string) string {
		return `{"action":"` + action + `","installation":{"id":5},"repository":{"full_name":"Deadweight-Labs/App","private":false,"owner":{"login":"Deadweight-Labs"}}}`
	}
	for _, a := range []string{"publicized", "privatized", "edited", "created"} {
		if rec := deliver(t, h, "repository", "whsec", body(a)); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: status %d", a, rec.Code)
		}
	}
	want := []call{{"github.com/deadweight-labs/app", false}, {"github.com/deadweight-labs/app", true}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("calls %v, want %v", got, want)
	}
}
