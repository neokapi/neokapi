package gfm

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// A short row gets the cells it leaves out, as long as the table does not have
// far more of them than cells.
func TestShortRows(t *testing.T) {
	count := func(columns, rows int) (cells int) {
		source := strings.Repeat("|a", columns) + "|\n" + strings.Repeat("|-", columns) + "|\n" + strings.Repeat("|b|\n", rows)
		doc := goldmark.New(goldmark.WithExtensions(Parsers)).Parser().Parse(text.NewReader([]byte(source)))
		_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && n.Kind() == east.KindTableCell {
				cells++
			}
			return ast.WalkContinue, nil
		})
		return cells
	}
	assert.Equal(t, 20*(100+1), count(20, 100), "every row has every column")
	assert.LessOrEqual(t, count(5000, 5000), 21*10_000+1000)
}
