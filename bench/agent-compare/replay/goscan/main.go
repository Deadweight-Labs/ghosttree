// goscan liest Go-Quelltext mit go/ast und gibt JSON aus. Zwei Befehle:
//
//	goscan decls <wurzel> <verzeichnis>...   Deklarationen der Nicht-Test-Dateien je Verzeichnis (ohne Rümpfe)
//	goscan uses  <wurzel> <datei>...         Bezeichner, Importe und lokale Deklarationen der Testdateien
//	goscan scaffold <wurzel> <vertrag.json>  Gerüst aus einem Vertrag: Rümpfe, die abbrechen (Vertragsprobe 1)
//
// Wurzel ist ein ausgecheckter Baum; Verzeichnisse und Dateien sind relativ dazu. Das Programm hat ein eigenes
// go.mod, damit es nie in den Build des umgebenden Repos gerät.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Decl ist eine Deklaration oder ein Mitglied (Feld, Schnittstellenmethode) einer Deklaration.
type Decl struct {
	Dir      string `json:"dir"`
	Pkg      string `json:"pkg"`
	Name     string `json:"name"`
	Recv     string `json:"recv,omitempty"`
	Kind     string `json:"kind"` // func, method, type, field, imethod, var, const
	Exported bool   `json:"exported"`
	Sig      string `json:"sig"`
	File     string `json:"file"`
}

// Import ist ein Import einer Datei; Alias ist der Name, unter dem das Paket im Quelltext angesprochen wird (geraten
// aus dem Pfad, wenn die Datei keinen Namen angibt).
type Import struct {
	Alias string `json:"alias"`
	Path  string `json:"path"`
}

// Result ist die Ausgabe von decls.
type Result struct {
	Decls   []Decl              `json:"decls"`
	Imports map[string][]Import `json:"imports"`
}

// Use beschreibt eine Testdatei.
type Use struct {
	File     string   `json:"file"`
	Pkg      string   `json:"pkg"`
	External bool     `json:"external"`
	Imports  []string `json:"imports"`
	Idents   []string `json:"idents"`
	Local    []string `json:"local"` // in der Datei selbst deklarierte Namen auf oberster Ebene
	Tests    []string `json:"tests"` // Funktionen Test…, Fuzz…, Example… auf oberster Ebene
}

func render(fset *token.FileSet, n ast.Node) string {
	var b bytes.Buffer
	cfg := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 4}
	if err := cfg.Fprint(&b, fset, n); err != nil {
		return ""
	}
	return strings.TrimSpace(b.String())
}

func recvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvName(t.X)
	case *ast.IndexListExpr:
		return recvName(t.X)
	}
	return ""
}

func fieldNames(f *ast.Field) []string {
	if len(f.Names) == 0 {
		// eingebettetes Feld: der Typname ist der Name
		return []string{recvName(f.Type)}
	}
	var out []string
	for _, n := range f.Names {
		out = append(out, n.Name)
	}
	return out
}

var versionSuffix = regexp.MustCompile(`^v[0-9]+$`)

// guessAlias rät den Paketnamen aus dem Importpfad (letztes Element ohne Versionsendung).
func guessAlias(path string) string {
	parts := strings.Split(path, "/")
	last := parts[len(parts)-1]
	if versionSuffix.MatchString(last) && len(parts) > 1 {
		last = parts[len(parts)-2]
	}
	if i := strings.Index(last, ".v"); i > 0 {
		last = last[:i]
	}
	return strings.ReplaceAll(last, "-", "")
}

func fileImports(f *ast.File) []Import {
	var out []Import
	for _, im := range f.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		alias := guessAlias(p)
		if im.Name != nil {
			alias = im.Name.Name
		}
		out = append(out, Import{Alias: alias, Path: p})
	}
	return out
}

func decls(root, dir string, imports map[string][]Import) ([]Decl, error) {
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		return nil, nil // das Verzeichnis gab es in diesem Stand nicht
	}
	var out []Decl
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Join(root, dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		file := filepath.ToSlash(filepath.Join(dir, name))
		imports[file] = fileImports(f)
		add := func(d Decl) {
			d.Dir, d.Pkg, d.File = filepath.ToSlash(dir), f.Name.Name, file
			d.Exported = ast.IsExported(d.Name)
			out = append(out, d)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				cp := *d
				cp.Body, cp.Doc = nil, nil
				if d.Recv != nil && len(d.Recv.List) > 0 {
					add(Decl{Name: d.Name.Name, Recv: recvName(d.Recv.List[0].Type), Kind: "method", Sig: render(fset, &cp)})
				} else {
					add(Decl{Name: d.Name.Name, Kind: "func", Sig: render(fset, &cp)})
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						add(Decl{Name: s.Name.Name, Kind: "type", Sig: "type " + render(fset, s)})
						switch t := s.Type.(type) {
						case *ast.StructType:
							for _, fl := range t.Fields.List {
								for _, n := range fieldNames(fl) {
									add(Decl{Name: n, Recv: s.Name.Name, Kind: "field", Sig: render(fset, fl.Type)})
								}
							}
						case *ast.InterfaceType:
							for _, fl := range t.Methods.List {
								for _, n := range fieldNames(fl) {
									add(Decl{Name: n, Recv: s.Name.Name, Kind: "imethod", Sig: render(fset, fl.Type)})
								}
							}
						}
					case *ast.ValueSpec:
						kind := "var"
						if d.Tok == token.CONST {
							kind = "const"
						}
						for _, n := range s.Names {
							if n.Name == "_" {
								continue
							}
							one := &ast.ValueSpec{Names: []*ast.Ident{n}, Type: s.Type}
							if len(s.Values) == len(s.Names) {
								one.Values = []ast.Expr{s.Values[indexOf(s.Names, n)]}
							}
							add(Decl{Name: n.Name, Kind: kind, Sig: kind + " " + render(fset, one)})
						}
					}
				}
			}
		}
	}
	return out, nil
}

func indexOf(names []*ast.Ident, n *ast.Ident) int {
	for i, x := range names {
		if x == n {
			return i
		}
	}
	return 0
}

func uses(root, file string) (*Use, error) {
	fset := token.NewFileSet()
	// Mit Namensauflösung: Bezeichner, die in der Datei an eine lokale Deklaration gebunden sind (Variablen,
	// Parameter), zählen nicht; übrig bleiben Namen aus dem Paket, aus Importen und Mitglieder (Obj == nil).
	f, err := parser.ParseFile(fset, filepath.Join(root, file), nil, 0)
	if err != nil {
		return nil, err
	}
	u := &Use{File: file, Pkg: f.Name.Name, External: strings.HasSuffix(f.Name.Name, "_test"),
		Imports: []string{}, Idents: []string{}, Local: []string{}, Tests: []string{}}
	for _, im := range f.Imports {
		if p, err := strconv.Unquote(im.Path.Value); err == nil {
			u.Imports = append(u.Imports, p)
		}
	}
	seen := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if x.Obj == nil {
				seen[x.Name] = true
			}
		}
		return true
	})
	for n := range seen {
		u.Idents = append(u.Idents, n)
	}
	sort.Strings(u.Idents)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				u.Local = append(u.Local, d.Name.Name)
				if strings.HasPrefix(d.Name.Name, "Test") {
					u.Tests = append(u.Tests, d.Name.Name)
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					u.Local = append(u.Local, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						u.Local = append(u.Local, n.Name)
					}
				}
			}
		}
	}
	return u, nil
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: goscan decls|uses <root> <args>...")
		os.Exit(2)
	}
	cmd, root, args := os.Args[1], os.Args[2], os.Args[3:]
	var result any
	switch cmd {
	case "decls":
		res := Result{Decls: []Decl{}, Imports: map[string][]Import{}}
		for _, d := range args {
			ds, _ := decls(root, d, res.Imports)
			res.Decls = append(res.Decls, ds...)
		}
		result = res
	case "scaffold":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: goscan scaffold <root> <contract.json>")
			os.Exit(2)
		}
		if err := scaffold(root, args[0]); err != nil {
			fmt.Fprintln(os.Stderr, "scaffold:", err)
			os.Exit(1)
		}
		return
	case "uses":
		all := []*Use{}
		for _, f := range args {
			u, err := uses(root, f)
			if err != nil {
				continue
			}
			all = append(all, u)
		}
		result = all
	default:
		fmt.Fprintln(os.Stderr, "unknown command", cmd)
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(result); err != nil {
		os.Exit(1)
	}
}
