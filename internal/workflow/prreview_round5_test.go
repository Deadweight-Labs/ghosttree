package workflow

import (
	"context"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// 3: an old request for changes is not taken back for a review that touches
// nothing; a pass takes it back.
func TestAnEmptyReviewDoesNotTakeBackARequestForChanges(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	e.run(false)
	if err := e.st.SetPRBot(project, 7, store.PRBotState{CommentID: 500, ChangesReviewID: 77, ReviewedHead: "x"}); err != nil {
		t.Fatal(err)
	}
	rv := e.review(headOne)
	rv, err := e.st.FinishPRReview(rv.ID, store.ReviewEmpty, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pub.publish(context.Background(), rv); err != nil {
		t.Fatal(err)
	}
	if len(e.fg.dismissed) != 0 {
		t.Fatalf("an empty review took back the request for changes: %v", e.fg.dismissed)
	}
	if st, _ := e.st.PRBot(project, 7); st.ChangesReviewID != 77 {
		t.Fatalf("the request for changes was forgotten: %+v", st)
	}
	rv, err = e.st.FinishPRReview(rv.ID, store.ReviewPass, []store.ReviewItem{{Ref: "AC-1.1", Verdict: store.VerdictProven, State: "open"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pub.publish(context.Background(), rv); err != nil {
		t.Fatal(err)
	}
	if len(e.fg.dismissed) != 1 || e.fg.dismissed[0] != 77 {
		t.Fatalf("a pass did not take it back: %v", e.fg.dismissed)
	}
}
