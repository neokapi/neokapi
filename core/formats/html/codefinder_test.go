package html_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// With the code finder on, a matched span becomes a code beside the codes the
// block already holds, and the document is written back as it was read: the
// span's data keeps the escaping it had in the source.
func TestCodeFinderMarksSpansAndWritesThemBack(t *testing.T) {
	input := "<html><body><p>Hello <b>{name}</b>, {a & b} &amp; more.</p></body></html>"
	store := format.NewMemorySkeletonStore()
	reader := htmlfmt.NewReader()
	cfg := reader.Config().(*htmlfmt.Config)
	require.NoError(t, cfg.ApplyMap(map[string]any{"use_code_finder": true, "code_finder_rules": []any{`\{[^}]*\}`}}))
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())

	blocks := testutil.FilterBlocks(parts)
	require.Len(t, blocks, 1)
	var kinds []model.RunKind
	var codes []string
	for _, r := range blocks[0].SourceRuns() {
		kinds = append(kinds, r.Kind())
		if r.Ph != nil && r.Ph.Type == "code" {
			codes = append(codes, r.Ph.Data)
		}
	}
	assert.Contains(t, kinds, model.RunKindPcOpen, "the bold pair stays")
	assert.Equal(t, []string{"{name}", "{a & b}"}, codes)

	writer := htmlfmt.NewWriter()
	writer.SetSkeletonStore(store)
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	assert.Equal(t, input, buf.String())

	// A target that reorders the runs keeps each code's data as markup.
	store = format.NewMemorySkeletonStore()
	reader = htmlfmt.NewReader()
	require.NoError(t, reader.Config().(*htmlfmt.Config).ApplyMap(map[string]any{"use_code_finder": true, "code_finder_rules": []any{`\{[^}]*\}`}}))
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts = testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	block := testutil.FilterBlocks(parts)[0]
	src := block.SourceRuns()
	target := append([]model.Run{src[4], src[5], src[6]}, src[0:4]...)
	target = append(target, src[7:]...)
	block.SetTargetRuns(model.LocaleFrench, target)
	writer = htmlfmt.NewWriter()
	writer.SetSkeletonStore(store)
	writer.SetLocale(model.LocaleFrench)
	buf.Reset()
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	assert.Contains(t, buf.String(), "<p>, {a & b} Hello <b>{name}</b>&amp; more.</p>")
}

// Without a skeleton store the reader decodes character references into its
// text, so a span's data is escaped and the document's markup is written back.
func TestCodeFinderEscapesSpansOfDecodedText(t *testing.T) {
	reader := htmlfmt.NewReader()
	cfg := reader.Config().(*htmlfmt.Config)
	require.NoError(t, cfg.ApplyMap(map[string]any{"use_code_finder": true, "code_finder_rules": []any{`\{[^}]*\}`}}))
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString("<html><body><p>x {a&lt;b} &amp; y</p></body></html>", model.LocaleEnglish)))
	blocks := testutil.FilterBlocks(testutil.CollectParts(t, reader.Read(t.Context())))
	require.NoError(t, reader.Close())
	require.Len(t, blocks, 1)
	assert.Equal(t, []model.Run{
		{Text: &model.TextRun{Text: "x "}},
		{Ph: &model.PlaceholderRun{ID: "c1", Type: "code", Data: "{a&lt;b}"}},
		{Text: &model.TextRun{Text: " & y"}},
	}, blocks[0].SourceRuns())
}
