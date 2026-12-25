package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rule this file enforces
//
// A 4xx says that the request is at fault, and a client that reads one stops
// trying. "Not found" for a read that failed makes a person or a plugin give up
// on something that exists. So an answer that turns on an error of a read or a
// write asks which error it is: notFoundOr for a missing row, refusedOr for a
// refusal a store or a service words for the caller, or errors.Is on a sentinel.
//
// What counts as a read or a write is a call that takes a context. A check of
// the request's own values takes none, and its error is about the request.
//
// What this cannot catch: an error that reaches the answer through another
// variable or a helper of its own, and a call whose error is dropped.

// clientStatuses are the statuses that tell a client the request is at fault.
var clientStatuses = map[string]bool{
	"StatusBadRequest": true, "StatusForbidden": true, "StatusNotFound": true,
	"StatusConflict": true, "StatusGone": true, "StatusUnprocessableEntity": true,
}

// writtenSentinels are what a guard returns once it has written the answer.
var writtenSentinels = map[string]bool{"errAnswered": true, "errAccessDenied": true}

func TestNo4xxAnswersAReadThatFailed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		checked++
		for _, at := range unaskedAnswers(f) {
			t.Errorf("%s: a 4xx answers any error of a call that reads or writes. Ask which error it is: "+
				"notFoundOr, refusedOr, or errors.Is on the error that means it.", fset.Position(at))
		}
	}
	require.NotZero(t, checked)
}

// unaskedAnswers returns the position of each return that answers a 4xx for
// every error of a call that takes a context.
func unaskedAnswers(f *ast.File) []token.Pos {
	var found []token.Pos
	ast.Inspect(f, func(n ast.Node) bool {
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		for i, st := range block.List {
			ifst, ok := st.(*ast.IfStmt)
			if !ok {
				continue
			}
			errName := comparedToNil(ifst.Cond)
			if errName == "" || asksWhich(ifst.Cond, errName) {
				continue
			}
			before := block.List[:i]
			if ifst.Init != nil {
				before = append(append([]ast.Stmt(nil), before...), ifst.Init)
			}
			if !fromContextCall(before, errName) {
				continue
			}
			for _, b := range ifst.Body.List {
				if inner, ok := b.(*ast.IfStmt); ok && asksWhich(inner.Cond, errName) {
					break
				}
				if ret, ok := b.(*ast.ReturnStmt); ok && answersClientStatus(ret) {
					found = append(found, ret.Pos())
				}
			}
		}
		return true
	})
	return found
}

// comparedToNil is the error a condition compares with nil, as in "err != nil".
func comparedToNil(cond ast.Expr) string {
	name := ""
	ast.Inspect(cond, func(n ast.Node) bool {
		b, ok := n.(*ast.BinaryExpr)
		if !ok || b.Op != token.NEQ {
			return true
		}
		x, xok := b.X.(*ast.Ident)
		y, yok := b.Y.(*ast.Ident)
		if xok && yok && y.Name == "nil" && (looksLikeError(x.Name) || strings.HasSuffix(x.Name, "err")) {
			name = x.Name
		}
		return true
	})
	return name
}

// asksWhich reports whether n hands the error to a function, which is how a
// condition tells one error from another.
func asksWhich(n ast.Node, errName string) bool {
	asked := false
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			for _, a := range call.Args {
				if id, ok := a.(*ast.Ident); ok && id.Name == errName {
					asked = true
				}
			}
		}
		return true
	})
	return asked
}

// fromContextCall reports whether the last statement that sets the error calls
// something with a context, and no statement after it asks which error it is.
func fromContextCall(before []ast.Stmt, errName string) bool {
	for _, b := range slices.Backward(before) {
		if ifst, ok := b.(*ast.IfStmt); ok && asksWhich(ifst.Cond, errName) {
			return false
		}
		assign, ok := b.(*ast.AssignStmt)
		if !ok {
			continue
		}
		for _, l := range assign.Lhs {
			if id, ok := l.(*ast.Ident); ok && id.Name == errName {
				return takesContext(assign)
			}
		}
	}
	return false
}

// takesContext reports whether a statement passes a context: ctx, or the
// request's own.
func takesContext(st ast.Stmt) bool {
	found := false
	ast.Inspect(st, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		switch a := call.Args[0].(type) {
		case *ast.Ident:
			found = found || a.Name == "ctx" || strings.HasSuffix(a.Name, "Ctx")
		case *ast.CallExpr:
			if sel, ok := a.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Context" {
				found = true
			}
		}
		return true
	})
	return found
}

// answersClientStatus reports whether a return writes a 4xx itself, or answers
// a refusal of its own that a caller writes as one: a sentinel, or a refusal of
// the change contract. refusedOr takes the status too, and asks which error it
// is.
func answersClientStatus(ret *ast.ReturnStmt) bool {
	found := false
	for _, r := range ret.Results {
		id, ok := r.(*ast.Ident)
		if !ok {
			continue
		}
		name, isErr := strings.CutPrefix(id.Name, "err")
		found = found || isErr && ast.IsExported(name) && !writtenSentinels[id.Name]
	}
	ast.Inspect(ret, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			if id, ok := v.Fun.(*ast.Ident); ok && id.Name == "refusedOr" {
				return false
			}
		case *ast.SelectorExpr:
			pkg, ok := v.X.(*ast.Ident)
			if ok && (pkg.Name == "http" && clientStatuses[v.Sel.Name] || pkg.Name == "change" && strings.HasPrefix(v.Sel.Name, "Code")) {
				found = true
			}
		}
		return true
	})
	return found
}

// TestFailedReadGuardCatchesTheShapeItClaimsTo proves the matcher both ways.
func TestFailedReadGuardCatchesTheShapeItClaimsTo(t *testing.T) {
	const src = `package server

func anyError(c *echo.Context) error {
	p, err := store.GetProject(ctx, id)
	if err != nil || p == nil {
		return apiErr(c, http.StatusNotFound, "project not found")
	}
	if err := store.Save(c.Request().Context(), p); err != nil {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	return nil
}

func anyErrorAsASentinel(ctx context.Context) error {
	p, err := store.GetProject(ctx, id)
	if err != nil {
		return errNoProject
	}
	if _, err := store.GetBlock(ctx, p.ID); err != nil {
		return &change.Error{Code: change.CodeNotFound, Message: "the block is gone"}
	}
	if err := store.Open(ctx, p); err != nil {
		return fmt.Errorf("%w: %w", errGateUnread, err)
	}
	if err := s.guard(ctx, p); err != nil {
		return errAnswered
	}
	return nil
}

func asked(c *echo.Context) error {
	p, err := store.GetProject(ctx, id)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if err != nil || p.Hidden {
		return apiErr(c, http.StatusNotFound, "not found")
	}
	if err := store.Save(ctx, p); errors.Is(err, errTaken) {
		return apiErr(c, http.StatusConflict, "taken")
	}
	if err := store.Save(ctx, p); err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	if err := store.Save(ctx, p); err != nil {
		if !errors.Is(err, errTaken) {
			return serverErr(c, err)
		}
		return apiErr(c, http.StatusConflict, "taken")
	}
	if err := validate(p); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	return nil
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", src, parser.SkipObjectResolution)
	require.NoError(t, err)
	var lines []int
	for _, at := range unaskedAnswers(f) {
		lines = append(lines, fset.Position(at).Line)
	}
	assert.Equal(t, []int{6, 9, 17, 20}, lines)
}
