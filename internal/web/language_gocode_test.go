package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	headerNameRE = regexp.MustCompile(`^[A-Z][a-z]+(-[A-Za-z]+)+$`)
	sentenceRE   = regexp.MustCompile(`^[A-ZÄÖÜ][a-zäöüß]+(?:[ -][A-Za-zäöüß0-9.,'’()#/:%-]+)+[.!?…]?$`)
)

// goCodeAllowed are the sentences Go code may carry: names, formats and texts that are not shown as the page's own words.
var goCodeAllowed = map[string]string{
	"Mutual wait:":   "the English line the store writes for a system message; coordSystemText maps it to the catalog",
	"Mon 2 Jan":      "a time layout",
	"Mon 2 Jan 2006": "a time layout",
	"Claude Code":    "the name of a product",
	"Gärtner-Vorschlag %s, bestätigt von %s": "the reason stored with a replaced entry (review_garden_actions.go); stored text, not page text",
}

// REQ-715 AC-5: a sentence in Go code that is not a catalog text is text that goes past the catalog. The
// texts of http.Error are replies to a request of a script or a form without a page, and stay English (the API
// is English); every other sentence in the Go code of the interface has to be a catalog text or be named above.
func TestGoCodeCarriesNoSentenceOutsideTheCatalog(t *testing.T) {
	inCatalog := map[string]bool{}
	for _, c := range []map[string]string{messages, messagesDE} {
		for _, v := range c {
			inCatalog[v] = true
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasPrefix(f, "messages") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "http" {
						return false
					}
				}
			}
			if bl, ok := n.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				s, err := strconv.Unquote(bl.Value)
				if err == nil && len(s) > 6 && sentenceRE.MatchString(s) && !inCatalog[s] && !headerNameRE.MatchString(s) {
					if _, ok := goCodeAllowed[s]; !ok {
						t.Errorf("%s: %q is a sentence in Go code; it belongs in the catalog", fset.Position(bl.Pos()), s)
					}
				}
			}
			return true
		})
	}
}
