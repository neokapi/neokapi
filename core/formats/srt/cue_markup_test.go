package srt_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/srt"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SubRip tags are read as inline codes (#3948). SRT has no escape, so the
// writer refuses edited text that would read back as a tag.

const taggedSRT = "1\r\n00:00:01,000 --> 00:00:04,000\r\n" +
	"<i>Italic</i> and <B>bold</B> & <font color=\"#ff0000\">red</font>\r\n\r\n" +
	"2\r\n00:00:05,000 --> 00:00:08,000\r\n{\\an8}{i}On top{/i} a < b\r\n"

func roundTripSRT(t *testing.T, input string, edit func(*model.Block)) ([]*model.Block, string, error) {
	t.Helper()
	store := format.NewMemorySkeletonStore()
	reader := srt.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	var blocks []*model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
			if edit != nil {
				edit(b)
			}
		}
	}
	w := srt.NewWriter()
	w.SetSkeletonStore(store)
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	err := w.Write(t.Context(), testutil.PartsToChannel(parts))
	w.Close()
	return blocks, buf.String(), err
}

func editTextRuns(from, to string) func(*model.Block) {
	return func(b *model.Block) {
		runs := b.SourceRuns()
		edited := make([]model.Run, len(runs))
		for i, r := range runs {
			if r.Text != nil {
				r = model.TextR(strings.ReplaceAll(r.Text.Text, from, to))
			}
			edited[i] = r
		}
		b.EditSourceRuns(edited)
	}
}

func TestSRTTagsReadAsCodes(t *testing.T) {
	t.Parallel()
	blocks, out, err := roundTripSRT(t, taggedSRT, nil)
	require.NoError(t, err)
	assert.Equal(t, taggedSRT, out)
	require.Len(t, blocks, 2)
	assert.Equal(t, "Italic and bold & red", blocks[0].SourceText())
	assert.Equal(t, "On top a < b", blocks[1].SourceText())

	_, out, err = roundTripSRT(t, taggedSRT, editTextRuns("Italic", "Kursiv"))
	require.NoError(t, err)
	assert.Contains(t, out, "<i>Kursiv</i> and <B>bold</B> & <font color=\"#ff0000\">red</font>\r\n")
}

func TestSRTRefusesTextThatReadsAsATag(t *testing.T) {
	t.Parallel()
	for _, typed := range []string{"<b>Italic</b>", "{i}Italic", `{\an1}Italic`} {
		_, out, err := roundTripSRT(t, taggedSRT, editTextRuns("Italic", typed))
		refused, ok := format.AsBlockRefusal(err)
		require.True(t, ok, "%q: a refusal, got %v", typed, err)
		assert.Equal(t, "tu1", refused.BlockID)
		assert.NotContains(t, out, typed)
	}
}
