package web

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/passhash"
)

// A sign-in with an unknown address must take as long as one with a wrong
// password, the first one after a start included.
func TestServerWarmsTheDummyHashBeforeItAnswers(t *testing.T) {
	newApp(mustStore(t))
	if !passhash.Warmed() {
		t.Fatal("the server answers without the dummy hash; the first sign-in with an unknown address would take twice as long")
	}
}
