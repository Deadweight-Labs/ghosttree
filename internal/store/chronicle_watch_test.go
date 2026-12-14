package store

import "testing"

// The same pull request number in two repositories is two subscriptions.
func TestObjectWatchIsPerProject(t *testing.T) {
	st := chronicleStore(t)
	one, two := "github.com/a/one", "github.com/a/two"
	if err := st.SetObjectWatch("person:1", one, WatchPull, 5, true); err != nil {
		t.Fatal(err)
	}
	if !st.ObjectWatched("person:1", one, WatchPull, 5) || st.ObjectWatched("person:1", two, WatchPull, 5) {
		t.Fatal("PR 5 of one repository must not be PR 5 of another")
	}
	if err := st.SetObjectWatch("person:1", two, WatchPull, 5, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetObjectWatch("person:1", one, WatchPull, 5, false); err != nil {
		t.Fatal(err)
	}
	if st.ObjectWatched("person:1", one, WatchPull, 5) || !st.ObjectWatched("person:1", two, WatchPull, 5) {
		t.Fatal("unsubscribing in one repository must leave the other")
	}
}
