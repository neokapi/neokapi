package markdown

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark/ast"

	"github.com/neokapi/neokapi/core/safeio"
)

// openContainers returns the most quotes and list items open at one place of
// content, read from the tree the parser builds.
func openContainers(t testing.TB, content []byte) int {
	t.Helper()
	doc, err := parseMarkdownChecked(content, "")
	require.NoError(t, err)
	open, most := 0, 0
	require.NoError(t, ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if k := n.Kind(); k == ast.KindBlockquote || k == ast.KindListItem {
			if !entering {
				open--
			} else if open++; open > most {
				most = open
			}
		}
		return ast.WalkContinue, nil
	}))
	return most
}

// markersOnManyLines nests a list over lines: each line opens perLine bullets
// behind the indent that keeps the bullets of the lines before it open.
func markersOnManyLines(prefix string, lines, perLine int) string {
	var b strings.Builder
	for i := range lines {
		b.WriteString(prefix + strings.Repeat("\t", i*perLine/2) + strings.Repeat("- ", perLine) + "x\n")
	}
	return b.String()
}

func TestMaxContainers(t *testing.T) {
	far := strings.Repeat(" ", 3000)
	for name, tc := range map[string]struct {
		in    string
		open  int // in the parser's tree
		count int
	}{
		"text":                             {"some words\n", 0, 0},
		"list":                             {"- a\n- b\n\n- c\n", 1, 1},
		"nested list":                      {"- a\n  - b\n    - c\n- d\n", 3, 3},
		"numbers":                          {"1. a\n   1) b\n", 2, 2},
		"list with tabs":                   {"-\ta\n\t-\tb\n\t\t-\tc\n", 3, 3},
		"quote in a list":                  {"- > a\n  > - b\n", 3, 4},
		"an empty item":                    {"-\n  - a\n", 2, 2},
		"text goes on with the paragraph":  {"> - - - - a\nb\n>         - c\n", 6, 7},
		"looks like a marker, goes on too": {"> - - - - a\n    - b\n>         - c\n", 6, 7},
		"code far to the right":            {"    a\n" + far + "b\n" + far + "c\n", 0, 0},
		"fenced code far to the right":     {"```\n" + far + "b\n" + far + "- c\n```\n", 0, 1},
		"dashes":                           {strings.Repeat("-", 2000) + "\n", 0, 0},
		"spaced dashes":                    {strings.Repeat("- ", 2000) + "\n", 0, 0},
		"spaced asterisks in a quote":      {"> " + strings.Repeat("* ", 2000) + "\n", 1, 1},
		"a table":                          {"| a | b |\n| - | - |\n| - | * |\n", 0, 0},
		"many lines":                       {markersOnManyLines("", 4, 10), 40, 40},
		"many lines in a quote":            {markersOnManyLines("> ", 4, 10), 40, 44},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.open, openContainers(t, []byte(tc.in)))
			assert.Equal(t, tc.count, maxContainers([]byte(tc.in), safeio.DefaultMaxDepth))
		})
	}
}

// TestManyLinesOfMarkersAreRefusedAtOnce nests a list over several lines, none
// of which holds more markers than the limit.
func TestManyLinesOfMarkersAreRefusedAtOnce(t *testing.T) {
	for name, prefix := range map[string]string{"list": "", "list in a quote": "> "} {
		t.Run(name, func(t *testing.T) {
			_, err := parseMarkdownChecked([]byte(markersOnManyLines(prefix, 8, 400)), "a.md")
			require.ErrorIs(t, err, safeio.ErrTooDeep)
			assert.ErrorContains(t, err, "the content of a.md is nested deeper than the limit of 512 levels")
		})
	}
}

// FuzzMaxContainers holds the count to the tree the parser builds: a document
// the count lets through is never nested deeper than it says.
func FuzzMaxContainers(f *testing.F) {
	for _, s := range []string{
		"- a\n  - b\n    - c\n- d\n", "-\ta\n\t-\tb\n\t\t-\tc\n", "> - - - - a\n    - b\n>         - c\n",
		"-\n\n  a\n-\n  - b\n", "> 1) a\nb\n  > - c\n", "- - - a\n\n      - b\n", ">\t-\t> a\n>\t\t> - b\n",
		"10) a\n    - b\n     1. c\n", "* * *\n- * * *\n+ - -\n", "- a\n\t\n\t- b\n \t \t- c\n", "-\r\n  - a\r\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		if len(in) > 4096 {
			return
		}
		if most := maxContainers(in, safeio.DefaultMaxDepth); most <= safeio.DefaultMaxDepth {
			assert.GreaterOrEqual(t, most, openContainers(t, in), "%q", in)
		}
	})
}
