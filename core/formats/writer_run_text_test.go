package formats_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// flatTextCalls are the accessors that read a run sequence as its text runs
// alone: every placeholder, paired code and sub-block reference contributes
// nothing.
var flatTextCalls = map[string]bool{
	"SourceText":      true, // (*model.Block).SourceText
	"TargetText":      true, // (*model.Block).TargetText
	"RunsText":        true,
	"RunsReadText":    true,
	"RunsDisplayText": true,
	"RunsPlainText":   true,
}

// A format writer never writes a block's text through an accessor that drops
// its inline codes. The JSON and CSV writers wrote TargetText, so a value the
// code finder split ("Hello {name}") was written as "Hello " in every
// translation and in the source written back, and nothing failed.
//
// A writer renders a block through model.RenderRunsWithData or
// model.RenderRunsWith, or through an encoder of its own that answers for
// every run kind. A writer that writes text only, because the codes keep
// their own bytes in the file, says so with RunRenderer.CodesKept.
//
// The check reads every non-test file in core/formats whose name holds
// "writer", and every method on a type whose name ends in "Writer". A flat
// accessor passes only where its value is compared (== or !=) or is a map
// key: neither writes it.
func TestWritersRenderEveryRunKind(t *testing.T) {
	t.Parallel()
	found, err := flatTextInWriters(".")
	require.NoError(t, err)
	assert.Empty(t, found, "write a block through model.RenderRunsWithData or model.RenderRunsWith, not a flat text accessor")
}

// The check finds a flat accessor that a writer writes, and passes one that is
// only compared or used as a key.
func TestWritersRenderEveryRunKind_Matcher(t *testing.T) {
	t.Parallel()
	src := `package x

type Writer struct{}

func (w *Writer) text(b *model.Block) string {
	if b.SourceText() == "" {
		return ""
	}
	seen := map[string]bool{}
	seen[b.SourceText()] = true
	return b.TargetText(w.Locale)
}

func helper(b *model.Block) string { return model.RunsText(b.SourceRuns()) }
`
	for name, want := range map[string][]string{
		"writer.go": {"writer.go:11 TargetText", "writer.go:14 RunsText"},
		"reader.go": {"reader.go:11 TargetText"},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, 0)
		require.NoError(t, err)
		assert.Equal(t, want, flatTextInFile(fset, file, strings.Contains(name, "writer")), name)
	}
}

func flatTextInWriters(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		found = append(found, flatTextInFile(fset, file, strings.Contains(filepath.Base(path), "writer"))...)
		return nil
	})
	sort.Strings(found)
	return found, err
}

// flatTextInFile lists the flat accessor calls a writer writes: every one in
// the file when wholeFile is set, else those inside methods on a *Writer type.
func flatTextInFile(fset *token.FileSet, file *ast.File, wholeFile bool) []string {
	var found []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !(wholeFile || onWriter(fn)) {
			continue
		}
		passed := map[*ast.CallExpr]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BinaryExpr:
				if n.Op == token.EQL || n.Op == token.NEQ {
					markCall(passed, n.X)
					markCall(passed, n.Y)
				}
			case *ast.IndexExpr:
				markCall(passed, n.Index)
			case *ast.CallExpr:
				name := calledName(n)
				if flatTextCalls[name] && !passed[n] {
					pos := fset.Position(n.Pos())
					found = append(found, fmt.Sprintf("%s:%d %s", pos.Filename, pos.Line, name))
				}
			}
			return true
		})
	}
	return found
}

func markCall(passed map[*ast.CallExpr]bool, e ast.Expr) {
	if call, ok := ast.Unparen(e).(*ast.CallExpr); ok {
		passed[call] = true
	}
}

func calledName(call *ast.CallExpr) string {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}
	return ""
}

func onWriter(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return false
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if gen, ok := typ.(*ast.IndexExpr); ok {
		typ = gen.X
	}
	id, ok := typ.(*ast.Ident)
	return ok && strings.HasSuffix(id.Name, "Writer")
}
