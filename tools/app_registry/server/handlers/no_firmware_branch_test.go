package handlers_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"
)

// Upload broker, blob and resolve code must stay kind-agnostic: no firmware
// kind branch, app_type check, or firmware app name (M8 NFR 2e8f6c50).
var firmwareAware = regexp.MustCompile(`(?i)ArtifactKindFirmware|KIND_FIRMWARE|\bFIRMWARE\b|app_?type|sensorboard|"firmware[^"]*"`)

// allowed is the generic auth role name; it is a role, not a branch.
var allowed = regexp.MustCompile(`RoleFirmwarePublisher`)

func checkSource(t *testing.T, name, src string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0) // comments dropped
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	check(t, name, src, fset, f, func(string) bool { return true })
}

func check(t *testing.T, name, src string, fset *token.FileSet, f *ast.File, keep func(string) bool) {
	t.Helper()
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if !keep(x.Name.Name) {
				return false
			}
		case *ast.Ident:
			flag(t, name, fset, x.Pos(), x.Name)
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				flag(t, name, fset, x.Pos(), x.Value)
			}
		}
		return true
	})
}

func flag(t *testing.T, name string, fset *token.FileSet, pos token.Pos, s string) {
	s = allowed.ReplaceAllString(s, "")
	if m := firmwareAware.FindString(s); m != "" {
		t.Errorf("%s:%d firmware-awareness %q in upload/blob/resolve code", name, fset.Position(pos).Line, m)
	}
}

func TestUploadBlobResolveHaveNoFirmwareBranch(t *testing.T) {
	whole := []string{"blob.go", "blob_sweeper.go", "../repository/blob.go"}
	for _, name := range whole {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		checkSource(t, name, string(b))
	}
	// artifact.go mixes in the generic-publish firmware rejection, so only
	// its resolve functions are in scope.
	b, err := os.ReadFile("artifact.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "artifact.go", b, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(strings.ToLower(fd.Name.Name), "resolve") {
			continue
		}
		seen++
		check(t, "artifact.go", string(b), fset, &ast.File{Name: f.Name, Decls: []ast.Decl{fd}}, func(string) bool { return true })
	}
	if seen == 0 {
		t.Fatal("no resolve functions found in artifact.go; the check is vacuous")
	}
}

func TestFirmwareAwarenessDetectorFires(t *testing.T) {
	for _, bad := range []string{
		"package p\nfunc f(k int) { if k == ArtifactKindFirmware {} }",
		"package p\nvar a = \"sensorboard\"",
		"package p\nvar a = \"app_type\"",
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", bad, 0)
		if err != nil {
			t.Fatal(err)
		}
		hit := false
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				hit = hit || firmwareAware.MatchString(x.Name)
			case *ast.BasicLit:
				hit = hit || firmwareAware.MatchString(x.Value)
			}
			return true
		})
		if !hit {
			t.Errorf("detector missed %q", bad)
		}
	}
}
