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

var sentenceRE = regexp.MustCompile(`^[A-ZÄÖÜ][a-zäöüß]+(?:[ -][A-Za-zäöüß0-9.,'’()#/:%-]+)+[.!?…]?$`)

// shownFields are the fields of view structs that a template prints to a person.
var shownFields = map[string]bool{"Title": true, "Label": true, "Text": true, "Notice": true, "Err": true, "Msg": true,
	"Hint": true, "Summary": true, "Placeholder": true, "Heading": true, "Empty": true, "Aria": true}

// goCodeAllowed are sentences a shown field may carry without the catalog.
var goCodeAllowed = map[string]string{
	"Mutual wait:": "the English line the store writes for a system message; coordSystemText maps it to the catalog",
}

// shownLiteral reports whether a sentence is a literal of Go code that a person reads: a string assigned to a
// field of a view struct that a template prints (Title, Label, Text, ...). Texts of http.Error answer a script
// and stay English; log and error texts are for developers; names and acronyms (MIT, Claude Code) are no sentences.
func shownLiteral(s string, inCatalog map[string]bool) bool {
	if len(s) <= 6 || !sentenceRE.MatchString(s) || inCatalog[s] {
		return false
	}
	words := strings.Fields(s)
	allCaps := true
	for _, w := range words[1:] {
		if w != strings.ToUpper(w) && (w[0] < 'A' || w[0] > 'Z') {
			allCaps = false
		}
	}
	return !allCaps || len(words) < 3
}

// REQ-715 AC-5: a sentence that goes into a field a template prints, and is not a catalog text, is text that
// goes past the catalog.
func TestGoCodeCarriesNoShownSentenceOutsideTheCatalog(t *testing.T) {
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
		check := func(name string, v ast.Expr) {
			bl, ok := v.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING || !shownFields[name] {
				return
			}
			s, err := strconv.Unquote(bl.Value)
			if err == nil && shownLiteral(s, inCatalog) {
				if _, ok := goCodeAllowed[s]; !ok {
					t.Errorf("%s: %q goes into the field %s of a view; it belongs in the catalog", fset.Position(bl.Pos()), s, name)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok {
					check(id.Name, x.Value)
				}
			case *ast.AssignStmt:
				if len(x.Lhs) == 1 && len(x.Rhs) == 1 {
					if sel, ok := x.Lhs[0].(*ast.SelectorExpr); ok {
						check(sel.Sel.Name, x.Rhs[0])
					}
				}
			}
			return true
		})
	}
}
