package event_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/event"
)

// The server holds its content store behind EventEmittingStore, so a type
// assertion on it for an optional capability finds the capability only when
// the decorator forwards it. One it does not forward makes the assertion
// fail in production while every test on the bare store passes: carrying an
// overlay's review onto main read decision provenance that way and carried
// nothing.
//
// This test finds every such assertion in the packages that hold the
// decorated store, on a value that is the content store (a field named
// ContentStore or contentStore, or a variable declared as a ContentStore),
// and fails for a capability the decorator's method set does not cover. A
// capability reached through a finder that looks through decorators
// (platstore.Overlays and its kind) asserts on no content store and needs
// no forwarding.
func TestEventEmittingStore_ForwardsEveryCapabilityTheServerAssertsFor(t *testing.T) {
	ifaces := storeInterfaces(t)
	decorator := reflect.TypeFor[*event.EventEmittingStore]()

	asserted := map[string][]string{}
	for _, dir := range []string{"../server", "../service", "../review"} {
		for name, sites := range contentStoreAssertions(t, dir) {
			asserted[name] = append(asserted[name], sites...)
		}
	}
	require.NotEmpty(t, asserted, "the scan finds the server's capability assertions")
	require.Contains(t, asserted, "DecisionProvenanceStore", "the scan finds the assertion this test was written for")

	names := make([]string, 0, len(asserted))
	for name := range asserted {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		methods, ok := ifaces[name]
		require.True(t, ok, "%s, asserted at %v, is an interface of bowrain/core/store", name, asserted[name])
		var missing []string
		for _, m := range methods {
			if _, ok := decorator.MethodByName(m); !ok {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			t.Errorf("EventEmittingStore does not forward %s (missing %s), which the server asserts for on its content store at %s; "+
				"forward it in bowrain/event, or reach it through a finder that unwraps decorators",
				name, strings.Join(missing, ", "), strings.Join(asserted[name], ", "))
		}
	}
}

// storeInterfaces returns the method names of every interface type declared
// in bowrain/core/store, with the methods of the interfaces it embeds.
func storeInterfaces(t *testing.T) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	decls := map[string]*ast.InterfaceType{}
	files, err := filepath.Glob("../core/store/*.go")
	require.NoError(t, err)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				ts := spec.(*ast.TypeSpec)
				if it, ok := ts.Type.(*ast.InterfaceType); ok {
					decls[ts.Name.Name] = it
				}
			}
		}
	}
	require.Contains(t, decls, "ContentStore")

	out := map[string][]string{}
	var methods func(name string, seen map[string]bool) []string
	methods = func(name string, seen map[string]bool) []string {
		if seen[name] {
			return nil
		}
		seen[name] = true
		var ms []string
		for _, field := range decls[name].Methods.List {
			if len(field.Names) > 0 {
				for _, n := range field.Names {
					ms = append(ms, n.Name)
				}
				continue
			}
			embedded, ok := field.Type.(*ast.Ident)
			require.True(t, ok, "%s embeds an interface outside bowrain/core/store", name)
			require.Contains(t, decls, embedded.Name, "%s embeds %s", name, embedded.Name)
			ms = append(ms, methods(embedded.Name, seen)...)
		}
		return ms
	}
	for name := range decls {
		out[name] = methods(name, map[string]bool{})
	}
	return out
}

// contentStoreAssertions returns, by interface name, the sites in the
// non-test files under dir where a content store is asserted to an
// interface of bowrain/core/store.
func contentStoreAssertions(t *testing.T, dir string) map[string][]string {
	t.Helper()
	const storePath = `"github.com/neokapi/neokapi/bowrain/core/store"`
	out := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		storeName := ""
		for _, imp := range f.Imports {
			if imp.Path.Value != storePath {
				continue
			}
			storeName = "store"
			if imp.Name != nil {
				storeName = imp.Name.Name
			}
		}
		if storeName == "" {
			return nil
		}
		isStoreType := func(e ast.Expr) bool {
			sel, ok := e.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			pkg, ok := sel.X.(*ast.Ident)
			return ok && pkg.Name == storeName && sel.Sel.Name == "ContentStore"
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// The variables the function declares as a content store.
			stores := map[string]bool{}
			for _, list := range []*ast.FieldList{fn.Recv, fn.Type.Params} {
				if list == nil {
					continue
				}
				for _, field := range list.List {
					if isStoreType(field.Type) {
						for _, n := range field.Names {
							stores[n.Name] = true
						}
					}
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if vs, ok := n.(*ast.ValueSpec); ok && vs.Type != nil && isStoreType(vs.Type) {
					for _, name := range vs.Names {
						stores[name.Name] = true
					}
				}
				ta, ok := n.(*ast.TypeAssertExpr)
				if !ok || ta.Type == nil {
					return true
				}
				onStore := false
				switch x := ta.X.(type) {
				case *ast.SelectorExpr:
					onStore = x.Sel.Name == "ContentStore" || x.Sel.Name == "contentStore"
				case *ast.Ident:
					onStore = stores[x.Name]
				}
				if !onStore {
					return true
				}
				typ, ok := ta.Type.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := typ.X.(*ast.Ident); !ok || pkg.Name != storeName {
					return true
				}
				pos := fset.Position(ta.Pos())
				out[typ.Sel.Name] = append(out[typ.Sel.Name], filepath.Base(pos.Filename)+":"+strconv.Itoa(pos.Line))
				return true
			})
		}
		return nil
	})
	require.NoError(t, err)
	return out
}
