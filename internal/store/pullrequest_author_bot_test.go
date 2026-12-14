package store

import "testing"

// KN-5766: the store keeps whether GitHub lists the author as a bot, and the workflow
// input says so (also for a login that ends in "[bot]").
func TestPullRequestKeepsWhetherTheAuthorIsABot(t *testing.T) {
	st := prFixture(t)
	for _, c := range []struct {
		n      int64
		author string
		bot    bool
		want   bool
	}{{21, "robin", false, false}, {22, "dependabot[bot]", true, true}, {23, "some-app[bot]", false, true}, {24, "robin", true, true}} {
		ev := prEvent(c.n, "opened", "open", "feat/b")
		ev.Author, ev.AuthorBot = c.author, c.bot
		if _, err := st.RecordPullRequest(ev); err != nil {
			t.Fatal(err)
		}
		in, err := st.WorkflowPRInput(prProject, c.n)
		if err != nil || in.AuthorBot != c.want || in.Author != c.author {
			t.Errorf("#%d: %+v (%v), want bot %v", c.n, in, err, c.want)
		}
	}
	// A later event without an author does not wipe the flag.
	ev := prEvent(22, "synchronize", "open", "feat/b")
	if _, err := st.RecordPullRequest(ev); err != nil {
		t.Fatal(err)
	}
	if in, _ := st.WorkflowPRInput(prProject, 22); !in.AuthorBot {
		t.Errorf("the flag is gone: %+v", in)
	}
}
