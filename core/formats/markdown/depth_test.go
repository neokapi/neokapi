package markdown_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/markdown"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// TestReadLongLinesOfMarkers reads lines with more markers than may be nested
// where the markers open nothing.
func TestReadLongLinesOfMarkers(t *testing.T) {
	for name, rule := range map[string]string{
		"dashes":           strings.Repeat("-", 2000),
		"spaced dashes":    strings.Repeat("- ", 2000),
		"spaced asterisks": strings.Repeat("* ", 2000),
		"a quote":          "> " + strings.Repeat("so > that ", 2000),
	} {
		t.Run(name, func(t *testing.T) {
			blocks := readBlocks(t, "some words\n\n"+rule+"\n\nother words\n")
			require.NotEmpty(t, blocks)
			assert.Equal(t, "some words", blocks[0].SourceText())
			assert.Equal(t, "other words", blocks[len(blocks)-1].SourceText())
		})
	}
}

func TestReadRefusesMarkersThatNestTooDeep(t *testing.T) {
	for name, marker := range map[string]string{
		"quotes": ">", "spaced quotes": "> ", "bullets": "* ", "numbers": "10) ", "both": "> + ",
	} {
		t.Run(name, func(t *testing.T) {
			reader := markdown.NewReader()
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString("some words\n\n"+strings.Repeat(marker, 600)+"x\n", model.LocaleEnglish)))
			defer reader.Close()
			var err error
			for p := range reader.Read(t.Context()) {
				if p.Error != nil {
					err = p.Error
				}
			}
			require.ErrorIs(t, err, safeio.ErrTooDeep)
		})
	}
}
