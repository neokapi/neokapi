package model_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runKinds are the RunKind constants declared in run.go, by name, read from
// the source so a kind added to the model is checked for at once.
var runKinds = declaredRunKinds()

func declaredRunKinds() map[string]bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "run.go", nil, parser.SkipObjectResolution)
	if err != nil {
		panic(err)
	}
	kinds := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "RunKind" {
				for _, n := range vs.Names {
					kinds[n.Name] = true
				}
			}
		}
	}
	return kinds
}

// Every switch over a run's kind names every kind in a case of its own. A
// default does not answer for a kind: a projection that writes text and
// skips "everything else" deletes every placeholder, plural and kind added
// later, and nothing fails (#4869, #4872). A switch where several kinds
// behave alike lists them in one case, with the reason beside it.
//
// The check reads every Go file in the repository, tests included, and finds
// a switch over the kinds by its cases: a case that names a RunKind constant.
// A walk that tests the run's fields (case r.Text != nil) is not a switch
// over the kinds and is not seen here; write it as one.
func TestEverySwitchOverRunKindsNamesEveryKind(t *testing.T) {
	t.Parallel()
	require.True(t, runKinds["RunKindText"] && runKinds["RunKindPlural"], "the kinds are read from run.go")
	found, err := partialRunKindSwitches(filepath.Join("..", ".."))
	require.NoError(t, err)
	assert.Empty(t, found, "name every run kind in a case; a default answers for none")
}

// The check finds a switch that leaves a kind to its default, and passes one
// that names every kind.
func TestEverySwitchOverRunKindsNamesEveryKind_Matcher(t *testing.T) {
	t.Parallel()
	src := `package x

func a(r model.Run) {
	switch r.Kind() {
	case model.RunKindText:
	default:
	}
}

func b(k model.RunKind) {
	switch k {
	case model.RunKindText, model.RunKindPh, model.RunKindPcOpen, model.RunKindPcClose:
	case model.RunKindSub, model.RunKindPlural, model.RunKindSelect:
	}
}

func c(n int) {
	switch n {
	case 1:
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "x.go", src, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"x.go:4 missing RunKindPcClose, RunKindPcOpen, RunKindPh, RunKindPlural, RunKindSelect, RunKindSub"},
		partialSwitchesInFile(fset, file))
}

func partialRunKindSwitches(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "testdata", "vendor", ".git", ".claude":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		found = append(found, partialSwitchesInFile(fset, file)...)
		return nil
	})
	sort.Strings(found)
	return found, err
}

// partialSwitchesInFile lists each switch in file whose cases name some run
// kinds and not all, with the kinds it leaves out.
func partialSwitchesInFile(fset *token.FileSet, file *ast.File) []string {
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		named := map[string]bool{}
		for _, stmt := range sw.Body.List {
			for _, e := range stmt.(*ast.CaseClause).List {
				if name := runKindName(e); name != "" {
					named[name] = true
				}
			}
		}
		if len(named) == 0 || len(named) == len(runKinds) {
			return true
		}
		var missing []string
		for name := range runKinds {
			if !named[name] {
				missing = append(missing, name)
			}
		}
		slices.Sort(missing)
		pos := fset.Position(sw.Pos())
		found = append(found, fmt.Sprintf("%s:%d missing %s", pos.Filename, pos.Line, strings.Join(missing, ", ")))
		return true
	})
	return found
}

// runKindName is the RunKind constant e names, or "".
func runKindName(e ast.Expr) string {
	var name string
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		name = e.Sel.Name
	}
	if runKinds[name] {
		return name
	}
	return ""
}
