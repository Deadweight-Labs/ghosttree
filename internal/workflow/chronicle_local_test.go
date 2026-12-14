package workflow

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"
)

// KN-5766: the chronicle exists only in ghosttree (page, feed, inbox). It is never written as a
// file or a comment into the repository, and never sent to GitHub. The block and the store of the
// chronicle therefore import nothing that could do so: no forge, no files, no processes, no network.
func TestTheChronicleNeverLeavesGhosttree(t *testing.T) {
	forbidden := map[string]bool{
		"github.com/Deadweight-Labs/ghosttree/internal/forge": true,
		"os":        true,
		"os/exec":   true,
		"net/http":  true,
		"io/ioutil": true,
	}
	files := []string{"chronicle.go", "../store/chronicle.go", "../store/chronicle_access.go"}
	for _, f := range files {
		af, err := parser.ParseFile(token.NewFileSet(), filepath.FromSlash(f), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if forbidden[path] {
				t.Errorf("%s imports %s: the chronicle must not leave ghosttree", f, path)
			}
		}
	}
}
