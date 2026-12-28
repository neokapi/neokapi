package apierror

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// purchaseCodesFile is the list for which the phone app has a sentence of its own.
const purchaseCodesFile = "../mobile/src/__tests__/purchaseCodes.json"

// aboutPurchase matches a sentence that has a way to buy, or that makes sense only
// for a person who can buy.
var aboutPurchase = regexp.MustCompile(`(?i)\b(billing|subscri\w*|seats?|plans?|invoices?|pay\w*|buy|purchase\w*|upgrade\w*|price\w*|free workspace)\b`)

// The phone app may not lead to a purchase (App Store Review Guidelines 3.1.1(a)), so
// it replaces each sentence of this package that does. A new code with such a sentence
// goes into purchaseCodes.json, and the test of the app then asks for its sentence.
func TestPurchaseCodes_ThePhoneAppHasThemAll(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(purchaseCodesFile)
	require.NoError(t, err)
	var listed []string
	require.NoError(t, json.Unmarshal(raw, &listed))

	var found []string
	sentences := sentencesByCode(t)
	for _, code := range slices.Sorted(maps.Keys(sentences)) {
		if slices.ContainsFunc(sentences[code], aboutPurchase.MatchString) {
			found = append(found, code)
		}
	}
	assert.Equal(t, found, listed, "%s has the codes whose sentence is about a purchase; add the sentence of the app in bowrain/mobile/src/lib/serverError.ts", purchaseCodesFile)
	assert.Contains(t, sentences, "slug is required", "the codes of the table are read too")
	assert.Greater(t, len(sentences), len(messages), "the codes of MessageFor are read too")
}

// sentencesByCode returns, for each code of MessageFor and of messages, every text in
// the source that its sentence is made of.
func sentencesByCode(t *testing.T) map[string][]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "apierror.go", nil, 0)
	require.NoError(t, err)

	constants, functions := map[string]string{}, map[string]*ast.FuncDecl{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			functions[n.Name.Name] = n
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if i < len(n.Values) {
					if lit, ok := n.Values[i].(*ast.BasicLit); ok {
						constants[name.Name] = text(lit)
					}
				}
			}
		}
		return true
	})

	out := map[string][]string{}
	for code, sentence := range messages {
		out[code] = append(out[code], sentence)
	}
	ast.Inspect(functions["MessageFor"], func(n ast.Node) bool {
		clause, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, expr := range clause.List {
			var code string
			switch e := expr.(type) {
			case *ast.BasicLit:
				code = text(e)
			case *ast.Ident:
				code = constants[e.Name]
			}
			require.NotEmpty(t, code, "a case of MessageFor that is no code")
			for _, stmt := range clause.Body {
				out[code] = append(out[code], texts(stmt, functions)...)
			}
		}
		return true
	})
	return out
}

// texts returns the string literals below a node, and those of the functions of the
// package that it calls.
func texts(node ast.Node, functions map[string]*ast.FuncDecl) []string {
	var out []string
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				out = append(out, text(n))
			}
		case *ast.CallExpr:
			if name, ok := n.Fun.(*ast.Ident); ok && functions[name.Name] != nil {
				out = append(out, texts(functions[name.Name].Body, functions)...)
			}
		}
		return true
	})
	return out
}

func text(lit *ast.BasicLit) string {
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return s
}
