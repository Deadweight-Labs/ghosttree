package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Entry ist eine Zeile des Vertrags.
type Entry struct {
	Dir     string            `json:"dir"`
	Pkg     string            `json:"pkg"`
	Kind    string            `json:"kind"`
	Recv    string            `json:"recv"`
	Name    string            `json:"name"`
	Sig     string            `json:"sig"`
	Imports map[string]string `json:"imports"` // Alias -> Importpfad
}

const scaffoldFile = "zz_contract_scaffold.go"

// scaffold baut aus dem Vertrag ein Gerüst im Baum `root`: neue Funktionen, Methoden, Typen, Variablen und Konstanten
// kommen in eine eigene Datei je Paket, geänderte Signaturen und neue Felder werden in der bestehenden Deklaration
// nachgezogen. Jede Funktion bekommt einen Rumpf, der abbricht; Unbenutzte Importe werden zu `_`.
func scaffold(root, contractPath string) error {
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		return err
	}
	var entries []Entry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	byDir := map[string][]Entry{}
	for _, e := range entries {
		byDir[e.Dir] = append(byDir[e.Dir], e)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		if err := scaffoldDir(root, dir, byDir[dir]); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
	}
	return nil
}

func parseSnippet(fset *token.FileSet, pkg, src string) (*ast.File, error) {
	return parser.ParseFile(fset, "contract.go", "package "+pkg+"\n"+src+"\n", parser.SkipObjectResolution)
}

func panicBody() *ast.BlockStmt {
	return &ast.BlockStmt{List: []ast.Stmt{&ast.ExprStmt{X: &ast.CallExpr{
		Fun:  ast.NewIdent("panic"),
		Args: []ast.Expr{&ast.BasicLit{Kind: token.STRING, Value: `"contract"`}},
	}}}}
}

func selectorHeads(n ast.Node) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(n, func(x ast.Node) bool {
		if s, ok := x.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok {
				out[id.Name] = true
			}
		}
		return true
	})
	return out
}

func addImport(f *ast.File, alias, path string) {
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == path {
			return
		}
	}
	spec := &ast.ImportSpec{Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(path)}}
	if alias != guessAlias(path) {
		spec.Name = ast.NewIdent(alias)
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			g.Specs = append(g.Specs, spec)
			if !g.Lparen.IsValid() {
				g.Lparen = g.TokPos
			}
			f.Imports = append(f.Imports, spec)
			return
		}
	}
	g := &ast.GenDecl{Tok: token.IMPORT, Specs: []ast.Spec{spec}}
	f.Decls = append([]ast.Decl{g}, f.Decls...)
	f.Imports = append(f.Imports, spec)
}

// blankUnused macht Importe zu `_`, deren Name nirgends mehr vorkommt (der Rumpf, der sie nutzte, ist ersetzt).
func blankUnused(f *ast.File) {
	heads := selectorHeads(f)
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if im.Name != nil && (im.Name.Name == "_" || im.Name.Name == ".") {
			continue
		}
		name := guessAlias(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		cands := []string{name, strings.TrimPrefix(name, "go"), strings.TrimSuffix(name, "go")}
		used := false
		for _, c := range cands {
			if c != "" && heads[c] {
				used = true
			}
		}
		if !used {
			im.Name = ast.NewIdent("_")
		}
	}
}

func findType(files map[string]*ast.File, name string) (*ast.TypeSpec, string) {
	for fn, f := range files {
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.TYPE {
				for _, s := range g.Specs {
					if ts := s.(*ast.TypeSpec); ts.Name.Name == name {
						return ts, fn
					}
				}
			}
		}
	}
	return nil, ""
}

func recvOf(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return ""
	}
	return recvName(d.Recv.List[0].Type)
}

func scaffoldDir(root, dir string, entries []Entry) error {
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	des, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, de := range des {
		n := de.Name()
		if de.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, dir, n), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		files[n] = f
	}
	pkg := entries[0].Pkg
	newTypes := map[string]bool{}
	for _, e := range entries {
		if e.Kind == "type" {
			if ts, _ := findType(files, e.Name); ts == nil {
				newTypes[e.Name] = true
			}
		}
	}
	var extra []string
	imports := map[string]string{}
	touched := map[string]bool{}
	for _, e := range entries {
		for a, p := range e.Imports {
			imports[a] = p
		}
		switch e.Kind {
		case "type":
			if newTypes[e.Name] {
				extra = append(extra, e.Sig)
			}
		case "func", "method":
			var found *ast.FuncDecl
			var in string
			for fn, f := range files {
				for _, d := range f.Decls {
					if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == e.Name && recvOf(fd) == e.Recv {
						found, in = fd, fn
					}
				}
			}
			if found == nil {
				extra = append(extra, e.Sig+" {\n\tpanic(\"contract\")\n}")
				continue
			}
			nf, err := parseSnippet(fset, pkg, e.Sig+" {}")
			if err != nil {
				return fmt.Errorf("Signatur %q: %w", e.Sig, err)
			}
			nd := nf.Decls[0].(*ast.FuncDecl)
			found.Type, found.Recv, found.Body, found.Doc = nd.Type, nd.Recv, panicBody(), nil
			for a := range selectorHeads(nd) {
				if p, ok := e.Imports[a]; ok {
					addImport(files[in], a, p)
				}
			}
			touched[in] = true
		case "field", "imethod":
			if newTypes[e.Recv] {
				continue // das Feld steht schon in der Definition des neuen Typs
			}
			ts, in := findType(files, e.Recv)
			if ts == nil {
				return fmt.Errorf("Typ %s für %s nicht gefunden", e.Recv, e.Name)
			}
			typ, err := parser.ParseExprFrom(fset, "contract.go", e.Sig, 0)
			if err != nil {
				return fmt.Errorf("Typ %q: %w", e.Sig, err)
			}
			field := &ast.Field{Names: []*ast.Ident{ast.NewIdent(e.Name)}, Type: typ}
			switch t := ts.Type.(type) {
			case *ast.StructType:
				t.Fields.List = append(t.Fields.List, field)
			case *ast.InterfaceType:
				t.Methods.List = append(t.Methods.List, field)
			default:
				return fmt.Errorf("%s ist weder Struktur noch Schnittstelle", e.Recv)
			}
			for a := range selectorHeads(typ) {
				if p, ok := e.Imports[a]; ok {
					addImport(files[in], a, p)
				}
			}
			touched[in] = true
		case "var", "const":
			exists := false
			for _, f := range files {
				for _, d := range f.Decls {
					if g, ok := d.(*ast.GenDecl); ok && (g.Tok == token.VAR || g.Tok == token.CONST) {
						for _, s := range g.Specs {
							for _, n := range s.(*ast.ValueSpec).Names {
								if n.Name == e.Name {
									exists = true
								}
							}
						}
					}
				}
			}
			if !exists {
				extra = append(extra, e.Sig)
			}
		}
	}
	for fn := range touched {
		blankUnused(files[fn])
		var b bytes.Buffer
		if err := format.Node(&b, fset, files[fn]); err != nil {
			return fmt.Errorf("%s: %w", fn, err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, fn), b.Bytes(), 0o644); err != nil {
			return err
		}
	}
	if len(extra) == 0 {
		return nil
	}
	src := strings.Join(extra, "\n\n")
	nf, err := parseSnippet(fset, pkg, src)
	if err != nil {
		return fmt.Errorf("Gerüst: %w", err)
	}
	for a := range selectorHeads(nf) {
		if p, ok := imports[a]; ok {
			addImport(nf, a, p)
		}
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, nf); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, dir, scaffoldFile), b.Bytes(), 0o644)
}
