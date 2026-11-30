package vtt_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/vtt"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Cue markup is read as inline codes, and text is escaped on write (#3948).

const taggedVTT = "WEBVTT\r\n\r\n" +
	"00:00:01.000 --> 00:00:04.000\r\n" +
	"<v Chef Anna><c.loud>Taste</c> the <i>finest</i> bread &amp; jam.</v>\r\n\r\n" +
	"00:00:05.000 --> 00:00:08.000\r\n" +
	"<ruby>漢<rt>kan</rt></ruby> <00:00:06.000><b>now</b> &lt;3 a < b\r\n"

// roundTripVTT reads input with the skeleton, hands every cue to edit, and
// writes it for locale.
func roundTripVTT(t *testing.T, input string, locale model.LocaleID, edit func(*model.Block)) ([]*model.Block, string, error) {
	t.Helper()
	store := format.NewMemorySkeletonStore()
	reader := vtt.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	var blocks []*model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
			blocks = append(blocks, b)
			if edit != nil {
				edit(b)
			}
		}
	}
	w := vtt.NewWriter()
	w.SetSkeletonStore(store)
	w.SetLocale(locale)
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	err := w.Write(t.Context(), testutil.PartsToChannel(parts))
	w.Close()
	return blocks, buf.String(), err
}

func TestCueMarkupReadsAsCodes(t *testing.T) {
	t.Parallel()
	blocks, out, err := roundTripVTT(t, taggedVTT, "", nil)
	require.NoError(t, err)
	assert.Equal(t, taggedVTT, out, "an unedited write gives the file back")
	require.Len(t, blocks, 2)
	assert.Equal(t, "Taste the finest bread  jam.", blocks[0].SourceText(), "tags and references are codes")
	assert.Equal(t, "漢kan now 3 a < b", blocks[1].SourceText())
	var pairs int
	for _, r := range blocks[0].SourceRuns() {
		if r.PcOpen != nil {
			pairs++
		}
	}
	assert.Equal(t, 3, pairs, "<v>, <c.loud> and <i> pair")
}

func TestEditedCueTextIsEscaped(t *testing.T) {
	t.Parallel()
	_, out, err := roundTripVTT(t, taggedVTT, "", func(b *model.Block) {
		runs := b.SourceRuns()
		edited := make([]model.Run, len(runs))
		for i, r := range runs {
			if r.Text != nil {
				r = model.TextR(strings.ReplaceAll(r.Text.Text, "bread", "<b>bread</b> & butter"))
			}
			edited[i] = r
		}
		b.EditSourceRuns(edited)
	})
	require.NoError(t, err)
	assert.Contains(t, out, "<v Chef Anna><c.loud>Taste</c> the <i>finest</i> &lt;b&gt;bread&lt;/b&gt; &amp; butter &amp; jam.</v>\r\n")
	assert.Contains(t, out, "<ruby>漢<rt>kan</rt></ruby> <00:00:06.000><b>now</b> &lt;3 a < b\r\n", "the unedited cue keeps its bytes")
}

func TestTranslationKeepsCueTags(t *testing.T) {
	t.Parallel()
	_, out, err := roundTripVTT(t, taggedVTT, fr, func(b *model.Block) {
		runs := b.SourceRuns()
		if !strings.HasPrefix(b.SourceText(), "Taste") {
			return
		}
		// [v][c]Taste[/c] the [i]finest[/i] bread {&amp;} jam.[/v]
		var target []model.Run
		for _, r := range runs {
			if r.Text != nil {
				r = model.TextR(map[string]string{"Taste": "Goûtez", " the ": " le ", "finest": "meilleur", " bread ": " pain ", " jam.": " confiture <3."}[r.Text.Text])
			}
			target = append(target, r)
		}
		b.SetTargetRuns(fr, target)
	})
	require.NoError(t, err)
	assert.Contains(t, out, "<v Chef Anna><c.loud>Goûtez</c> le <i>meilleur</i> pain &amp; confiture &lt;3.</v>\r\n")
}
