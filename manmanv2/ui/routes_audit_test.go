package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// TestRoutesAudit_EveryPatternInventoried fails when a pattern registered
// via mux.HandleFunc/mux.Handle in this package has no row in ROUTES.md.
func TestRoutesAudit_EveryPatternInventoried(t *testing.T) {
	inventory := readRoutesInventory(t)
	patterns := registeredRoutePatterns(t)
	if len(patterns) == 0 {
		t.Fatal("no registered route patterns discovered -- audit is not checking anything")
	}
	var missing []string
	for _, p := range patterns {
		if !strings.Contains(inventory, "`"+p+"`") {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		t.Errorf("routes registered without a ROUTES.md row (add one with its M10 home):\n  %s", strings.Join(missing, "\n  "))
	}
}

func uiSourceDir(t *testing.T) string {
	t.Helper()
	anchor, err := runfiles.Rlocation("_main/manmanv2/ui/main.go")
	if err != nil {
		t.Fatalf("runfiles.Rlocation(main.go): %v", err)
	}
	return filepath.Dir(anchor)
}

func readRoutesInventory(t *testing.T) string {
	t.Helper()
	path, err := runfiles.Rlocation("_main/manmanv2/ui/ROUTES.md")
	if err != nil {
		t.Fatalf("runfiles.Rlocation(ROUTES.md): %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ROUTES.md: %v", err)
	}
	return string(b)
}

// registeredRoutePatterns parses this package's non-test sources and returns
// every pattern passed to mux.HandleFunc / mux.Handle, resolving string
// constants and "a"+b concatenations.
func registeredRoutePatterns(t *testing.T) []string {
	t.Helper()
	dir := uiSourceDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("os.ReadDir(%s): %v", dir, err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	consts := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		files = append(files, f)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i < len(vs.Values) {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if s, err := strconv.Unquote(lit.Value); err == nil {
								consts[n.Name] = s
							}
						}
					}
				}
			}
		}
	}

	seen := map[string]bool{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			recv, ok := sel.X.(*ast.Ident)
			if !ok || recv.Name != "mux" {
				return true
			}
			p, ok := evalStringExpr(call.Args[0], consts)
			if !ok {
				t.Errorf("%s: route pattern is not a resolvable string constant", fset.Position(call.Pos()))
				return true
			}
			seen[p] = true
			return true
		})
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func evalStringExpr(e ast.Expr, consts map[string]string) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[v.Name]
		return s, ok
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		l, ok := evalStringExpr(v.X, consts)
		if !ok {
			return "", false
		}
		r, ok := evalStringExpr(v.Y, consts)
		return l + r, ok
	case *ast.ParenExpr:
		return evalStringExpr(v.X, consts)
	}
	return "", false
}
