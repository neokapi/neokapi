package formats_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// The name of a text holds the ids and the titles of what is around it. A long
// one is cut in the names of the texts, and two of them stay apart.
func TestSharedSteps_ALongOneIsCut(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	long := strings.Repeat("x", 3000)
	for _, tc := range []struct{ name, format, text string }{
		{"an id", "html", `<div id="LONGa"><p>One</p></div><div id="LONGb"><p>One</p></div>`},
		{"an element", "html", `<LONGa><p>One</p></LONGa><LONGb><p>One</p></LONGb>`},
		{"a title", "asciidoc", "== LONGa\n\nOne\n\n== LONGb\n\nOne\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := reg.NewReader(registry.FormatID(tc.format))
			require.NoError(t, err)
			require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(strings.ReplaceAll(tc.text, "LONG", long), model.LocaleEnglish)))
			defer r.Close()
			var names []string
			for _, b := range testutil.CollectBlocks(t, r.Read(t.Context())) {
				if b.SourceText() == "One" {
					names = append(names, b.Name)
				}
			}
			require.Len(t, names, 2)
			assert.NotEqual(t, names[0], names[1])
			for _, name := range names {
				assert.Less(t, utf8.RuneCountInString(name), 1100)
				assert.Contains(t, name, "x…")
			}
		})
	}
}
