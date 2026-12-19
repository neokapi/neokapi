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
// nobody judged, which every reader then folds as though they had been.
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
var verdictCalls = []string{"GateVerdict", "GateVerdictBy", "GateVerdictReview", "GateApproval"}

// firstSegmentCalls build the server's first segment of a new project's
// log, which the store writes in the transaction that creates the project.
var firstSegmentCalls = []string{"FirstSegment"}

// Where each kind of write may appear, as directories under bowrain/.
var (
	admissionDirs = []string{"admission"}
	storeDirs     = []string{"store", "store/sqlitestore"}
)

// logTableWrites are the SQL statements that write the context objects
// table directly, as sqlText normalizes them.
var logTableWrites = []string{
	"insert into context_objects", "update context_objects", "delete from context_objects",
	"truncate context_objects", "truncate table context_objects", "merge into context_objects",
	"copy context_objects",
}

// logTable is the table's name. A format call whose format writes SQL and
// whose arguments name the table counts as a write to it.
const logTable = "context_objects"

// sqlVerbs open a statement that writes a table.
var sqlVerbs = []string{"insert into", "update ", "delete from", "truncate", "merge into", "copy "}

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
		add := func(n ast.Node, what string) {
			uses = append(uses, logUse{dir: dir, file: rel, what: what, line: fset.Position(n.Pos()).Line})
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				// A call or a method value: put := tx.PutContextObjects.
				if guarded(n.Sel.Name) {
					add(n, n.Sel.Name+"()")
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && guarded(id.Name) {
					add(n, id.Name+"()")
				}
				if stmt := formattedWrite(n); stmt != "" {
					add(n, stmt)
				}
			case *ast.BinaryExpr, *ast.BasicLit:
				// A constant string, folded across +, so that a statement
				// split over literals reads whole. The parts of a fold are
				// visited too, and report the same statement only when one
				// holds it alone.
				text, ok := constString(n.(ast.Expr))
				if !ok {
					return true
				}
				for _, stmt := range logTableWrites {
					if strings.Contains(sqlText(text), stmt) {
						add(n, stmt)
					}
				}
				if _, isBin := n.(*ast.BinaryExpr); isBin {
					return false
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
	for _, want := range []string{"PutContextObjects", "GateVerdictReview", "GateApproval", "FirstSegment", "insert into context_objects"} {
		assert.True(t, seen[want], "the guard found no %s; update it to the name the code uses now", want)
	}
}

// guarded reports a name of one of the guarded functions or methods.
func guarded(name string) bool {
	for _, list := range [][]string{logWriteCalls, verdictCalls, firstSegmentCalls} {
		if slices.Contains(list, name) {
			return true
		}
	}
	return false
}

// constString is the value of a string literal or of a + of them.
func constString(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(e.Value)
		return text, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, ok := constString(e.X)
		if !ok {
			return "", false
		}
		y, ok := constString(e.Y)
		return x + y, ok
	case *ast.ParenExpr:
		return constString(e.X)
	}
	return "", false
}

// sqlText lowercases SQL, drops identifier quotes and the schema a table
// is qualified with, and collapses white space, so that each spelling of a
// statement on the table reads the same.
func sqlText(text string) string {
	text = strings.ToLower(text)
	text = strings.NewReplacer(`"`, "", "`", "", "public.", "").Replace(text)
	return strings.Join(strings.Fields(text), " ")
}

// formattedWrite is the statement a call that formats SQL writes on the
// table: a format argument that opens a write and another argument that
// names the table, as in fmt.Sprintf("INSERT INTO %s", "context_objects").
func formattedWrite(call *ast.CallExpr) string {
	var verb string
	names := false
	for _, arg := range call.Args {
		text, ok := constString(arg)
		if !ok {
			continue
		}
		text = sqlText(text)
		if text == logTable {
			names = true
			continue
		}
		for _, v := range sqlVerbs {
			if strings.Contains(text, v) && strings.Contains(text, "%") {
				verb = strings.TrimSpace(v)
			}
		}
	}
	if verb == "" || !names {
		return ""
	}
	return verb + " " + logTable + " (formatted)"
}
