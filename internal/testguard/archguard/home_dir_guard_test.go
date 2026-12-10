package archguard

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"sort"
	"strings"
	"testing"
)

// osHomeBaseline lists the production files that called os.UserHomeDir when
// the guard was added. It only shrinks: a file that moves to
// paths.UserHomeDir must leave the list, and a file not listed may not start.
var osHomeBaseline = []string{
	"internal/agent/tool_result_claude.go",
}

// homeDirOwner is the package allowed to call os.UserHomeDir: paths.UserHomeDir
// wraps it behind HOME.
const homeDirOwner = "internal/paths/"

// callsOSUserHomeDir reports whether a file calls os.UserHomeDir, under any
// import name, a dot import included. It type-checks the file alone against
// stub imports, so an identifier counts only when it binds to os.UserHomeDir:
// a local variable shadowing the os name does not. Type errors from the
// stubbed imports and the package's other files are expected and ignored.
func callsOSUserHomeDir(fset *token.FileSet, f *ast.File) bool {
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: homeStubImporter{}, Error: func(error) {}}
	_, _ = conf.Check(f.Name.Name, fset, []*ast.File{f}, info)
	for _, obj := range info.Uses {
		if fn, ok := obj.(*types.Func); ok && fn.Name() == "UserHomeDir" && fn.Pkg() != nil && fn.Pkg().Path() == "os" {
			return true
		}
	}
	return false
}

// homeStubImporter gives every import an empty package, except os, which
// declares only UserHomeDir.
type homeStubImporter struct{}

func (homeStubImporter) Import(importPath string) (*types.Package, error) {
	pkg := types.NewPackage(importPath, path.Base(importPath))
	if importPath == "os" {
		results := types.NewTuple(
			types.NewVar(token.NoPos, pkg, "", types.Typ[types.String]),
			types.NewVar(token.NoPos, pkg, "", types.Universe.Lookup("error").Type()))
		sig := types.NewSignatureType(nil, nil, nil, nil, results, false)
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, "UserHomeDir", sig))
	}
	pkg.MarkComplete()
	return pkg, nil
}

// checkOSHome compares the offending files with the baseline: it returns the
// new offenders and the baseline entries that no longer offend.
func checkOSHome(offenders, baseline []string) (added, stale []string) {
	listed := make(map[string]bool, len(baseline))
	for _, rel := range baseline {
		listed[rel] = true
	}
	offending := make(map[string]bool, len(offenders))
	for _, rel := range offenders {
		offending[rel] = true
		if !listed[rel] {
			added = append(added, rel)
		}
	}
	for _, rel := range baseline {
		if !offending[rel] {
			stale = append(stale, rel)
		}
	}
	return added, stale
}

// TestHomeDirGuard keeps production code on paths.UserHomeDir. os.UserHomeDir
// reads USERPROFILE on Windows and ignores HOME, so code that calls it passes a
// test isolating HOME on Linux and macOS and reads the runner's real profile on
// Windows (see provider_activation.go).
func TestHomeDirGuard(t *testing.T) {
	files, err := liveTree()
	if err != nil {
		t.Fatalf("home-dir guard could not run: %v", err)
	}
	var offenders []string
	for _, f := range files {
		if !strings.HasPrefix(f.Rel, homeDirOwner) && bytes.Contains(f.Src, []byte("UserHomeDir")) && callsOSUserHomeDir(f.Fset, f.AST) {
			offenders = append(offenders, f.Rel)
		}
	}
	sort.Strings(offenders)
	added, stale := checkOSHome(offenders, osHomeBaseline)
	for _, rel := range added {
		t.Errorf("%s calls os.UserHomeDir: on Windows it ignores HOME, so a test isolating HOME reads the runner's real profile. Use paths.UserHomeDir.", rel)
	}
	for _, rel := range stale {
		t.Errorf("%s no longer calls os.UserHomeDir: remove it from osHomeBaseline in home_dir_guard_test.go.", rel)
	}
}

func TestCallsOSUserHomeDir(t *testing.T) {
	cases := map[string]bool{
		"package p\nimport \"os\"\nfunc f() { os.UserHomeDir() }\n":                                                                                                true,
		"package p\nimport sys \"os\"\nfunc f() { sys.UserHomeDir() }\n":                                                                                           true,
		"package p\nimport \"os\"\n// os.UserHomeDir() in a comment\nfunc f() { os.Getenv(\"HOME\") }\n":                                                           false,
		"package p\nimport \"x/paths\"\nfunc f() { paths.UserHomeDir() }\n":                                                                                        false,
		"package p\nimport . \"os\"\nfunc f() { UserHomeDir() }\n":                                                                                                 true,
		"package p\nimport sys \"os\"\ntype h struct{}\nfunc (h) UserHomeDir() (string, error) { return \"\", nil }\nfunc f() { sys := h{}; sys.UserHomeDir() }\n": false,
	}
	for src, want := range cases {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "fixture.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		if got := callsOSUserHomeDir(fset, f); got != want {
			t.Errorf("callsOSUserHomeDir(%q) = %v, want %v", src, got, want)
		}
	}
	added, stale := checkOSHome([]string{"a.go", "new.go"}, []string{"a.go", "fixed.go"})
	if strings.Join(added, ",") != "new.go" || strings.Join(stale, ",") != "fixed.go" {
		t.Fatalf("added=%v stale=%v, want [new.go] [fixed.go]", added, stale)
	}
}
