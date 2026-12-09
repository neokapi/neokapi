package admission_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Admission is the only code that appends to a project's context log. It
// judges each operation by its principal and writes the judgement on the
// same transaction, so an append that goes around it stores operations
// nobody judged, which every reader then folds as though they had been. Two
// past defects had that shape: write paths that stored governed operations
// unjudged, and a seed that laundered refused edits.
//
// TestOnlyAdmissionWritesTheContextLog walks every Go source file under
// bowrain/ outside tests and holds each way of writing the log to the
// package that may use it. There is no list of exceptions: a new writer
// goes through admission, or this test fails.

// logWriteCalls are the store calls that write context objects. Admission
// calls them; the store packages implement them.
var logWriteCalls = []string{"PutContextObjects", "PutContextObjectsThen", "PutContextObjectsOn"}

// verdictCalls build a review gate verdict, a system operation only
// admission records.
var verdictCalls = []string{"GateVerdict", "GateVerdictBy"}

// firstSegmentCalls build the server's first segment of a new project's
// log, which the store writes in the transaction that creates the project.
var firstSegmentCalls = []string{"FirstSegment"}

// Where each kind of write may appear, as directories under bowrain/.
var (
	admissionDirs = []string{"admission"}
	storeDirs     = []string{"store", "store/sqlitestore"}
)

// logTableWrites are the SQL statements that write the context objects
// table directly.
var logTableWrites = []string{"insert into context_objects", "update context_objects", "delete from context_objects"}

// logUse is one place a write to the log appears.
type logUse struct {
	dir, file, what string
	line            int
}

func TestOnlyAdmissionWritesTheContextLog(t *testing.T) {
	root, err := filepath.Abs("..")
	require.NoError(t, err)
	var uses []logUse
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		file, perr := parser.ParseFile(fset, path, src, 0)
		if perr != nil {
			return perr
		}
		rel, _ := filepath.Rel(root, path)
		dir := filepath.ToSlash(filepath.Dir(rel))
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if name := calledName(n); name != "" {
					uses = append(uses, logUse{dir: dir, file: rel, what: name + "()", line: fset.Position(n.Pos()).Line})
				}
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					return true
				}
				text, uerr := strconv.Unquote(n.Value)
				if uerr != nil {
					return true
				}
				text = strings.Join(strings.Fields(strings.ToLower(text)), " ")
				for _, stmt := range logTableWrites {
					if strings.Contains(text, stmt) {
						uses = append(uses, logUse{dir: dir, file: rel, what: stmt, line: fset.Position(n.Pos()).Line})
					}
				}
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)

	allowed := func(u logUse) []string {
		name := strings.TrimSuffix(u.what, "()")
		switch {
		case slices.Contains(logWriteCalls, name):
			return append(slices.Clone(admissionDirs), storeDirs...)
		case slices.Contains(verdictCalls, name):
			return admissionDirs
		case slices.Contains(firstSegmentCalls, name):
			return storeDirs
		}
		return storeDirs
	}
	var outside []string
	seen := map[string]bool{}
	for _, u := range uses {
		seen[strings.TrimSuffix(u.what, "()")] = true
		if dirs := allowed(u); !slices.Contains(dirs, u.dir) {
			outside = append(outside, u.file+":"+strconv.Itoa(u.line)+": "+u.what+" (only in "+strings.Join(dirs, ", ")+")")
		}
	}
	assert.Empty(t, outside, "these write a project's context log around admission (admission.Admit). "+
		"Append through admission, which judges each operation by its principal and records the judgement in the same transaction")

	// The walk must see the writes it guards, or a rename would leave it
	// passing over nothing.
	for _, want := range []string{"PutContextObjects", "GateVerdictBy", "FirstSegment", "insert into context_objects"} {
		assert.True(t, seen[want], "the guard found no %s; update it to the name the code uses now", want)
	}
}

// calledName is the name a call to one of the guarded functions or methods
// uses, or "" for any other call.
func calledName(call *ast.CallExpr) string {
	var name string
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		name = fn.Sel.Name
	case *ast.Ident:
		name = fn.Name
	default:
		return ""
	}
	for _, list := range [][]string{logWriteCalls, verdictCalls, firstSegmentCalls} {
		if slices.Contains(list, name) {
			return name
		}
	}
	return ""
}
