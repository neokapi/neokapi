package xliff_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const segmentedFixture = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="two.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>First. Second.</source>
        <seg-source><mrk mtype="seg" mid="s1">First.</mrk> <mrk mtype="seg" mid="s2">Second.</mrk></seg-source>
        <target><mrk mtype="seg" mid="s1">Premier.</mrk> <mrk mtype="seg" mid="s2">Deuxieme.</mrk></target>
      </trans-unit>
    </body>
  </file>
</xliff>`

func TestWriter_PartialTargetRewriteKeepsSegments(t *testing.T) {
	tl := tools.NewSearchReplaceTool(&tools.SearchReplaceConfig{
		Pairs:        []tools.ReplacePair{{Search: "Deuxieme", Replace: "Second"}},
		Target:       true,
		ReplaceAll:   true,
		TargetLocale: "fr",
	})
	got := roundtripThroughTool(t, segmentedFixture, "fr", tl)
	t.Log(got)
	assert.Contains(t, got, `<mrk mtype="seg" mid="s1">Premier.</mrk> <mrk mtype="seg" mid="s2">Second.</mrk>`)
}

// replaceTranslation gives the French translation of a unit new content as
// set_content does. The new content of a unit of several segments comes
// undivided: its segmentation is gone.
func replaceTranslation(t *testing.T, b *model.Block, text string) {
	t.Helper()
	env := change.BlockEnv{Actor: change.Actor{Kind: change.ActorPerson}, Format: change.WriterCapabilities("xliff", xliff.NewWriter())}
	res := change.ApplyBlock(b, []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: "two.xlf", Block: b.ID, Edition: model.EditionKey{Locale: "fr"}.Canonical()},
		IfMatch: change.AnyRevision, Body: &change.SetContent{Runs: []model.Run{model.TextR(text)}},
	}}, env)
	require.Equal(t, change.OpApplied, res[0].Status)
}

// TestWriter_AWholeTranslationForTwoSegmentsIsRefused covers a translation
// replaced whole in a unit of two segments. Each <mrk mtype="seg"> of the
// target pairs a segment with its source segment. Content that is not
// divided so would be written into the first one, with the second left
// empty: every word kept, and in the wrong segment for a tool that reads the
// file segment by segment. The writer refuses the unit by name.
func TestWriter_AWholeTranslationForTwoSegmentsIsRefused(t *testing.T) {
	out, err := tryWriteEdited(t, segmentedFixture, "fr", func(b *model.Block) {
		replaceTranslation(t, b, "Un. Deux.")
		require.Nil(t, b.TargetSegmentation("fr"), "set_content leaves the new translation undivided")
	})
	require.Error(t, err)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "the error names the unit: %v", err)
	assert.Equal(t, format.BlockRefusal{BlockID: "1", Locale: "fr", Reason: refusal.Reason}, refusal)
	assert.Contains(t, err.Error(), "it is not divided into the segments the file holds for it")
	assert.Empty(t, out, "nothing is written")
}

// TestWriter_AWholeTranslationForOneSegmentIsWritten is the same edit on a
// unit of one segment, where the whole translation is that segment.
func TestWriter_AWholeTranslationForOneSegmentIsWritten(t *testing.T) {
	const one = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="one.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>First.</source>
        <seg-source><mrk mtype="seg" mid="s1">First.</mrk></seg-source>
        <target><mrk mtype="seg" mid="s1">Premier.</mrk></target>
      </trans-unit>
    </body>
  </file>
</xliff>`
	got := writeEdited(t, one, "fr", func(b *model.Block) {
		replaceTranslation(t, b, "Le premier.")
	})
	assert.Contains(t, got, `<target><mrk mtype="seg" mid="s1">Le premier.</mrk></target>`)
}

// TestWriter_AWholeTranslationForTwoUntranslatedSegmentsIsRefused is the
// same for a unit of two segments that holds no <target> yet: the writer
// would add one <mrk> for the whole translation beside two source segments.
func TestWriter_AWholeTranslationForTwoUntranslatedSegmentsIsRefused(t *testing.T) {
	const untranslated = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="two.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>First. Second.</source>
        <seg-source><mrk mtype="seg" mid="1">First.</mrk> <mrk mtype="seg" mid="2">Second.</mrk></seg-source>
      </trans-unit>
    </body>
  </file>
</xliff>`
	out, err := tryWriteEdited(t, untranslated, "fr", func(b *model.Block) {
		replaceTranslation(t, b, "Un. Deux.")
	})
	require.Error(t, err)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "the error names the unit: %v", err)
	assert.Equal(t, "1", refusal.BlockID)
	assert.Contains(t, err.Error(), "it is not divided into the segments the file holds for it")
	assert.Empty(t, out, "nothing is written")

	// With no translation given, the unit is written as it was read. Okapi's
	// merge writes the source into a new <target> here
	// (XLIFFSkeletonWriter.getContent falls back to the source container);
	// the writer adds a <target> only to hold a translation it was given.
	got := writeEdited(t, untranslated, "fr", func(*model.Block) {})
	assert.Equal(t, untranslated, got)
}

// TestWriter_ATranslationForTwoSegmentsIsWrittenIntoANewTarget is the
// counterpart: a translation divided as the source is gets a <target> of its
// own, one <mrk> per segment.
func TestWriter_ATranslationForTwoSegmentsIsWrittenIntoANewTarget(t *testing.T) {
	const untranslated = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="two.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>First. Second.</source>
        <seg-source><mrk mtype="seg" mid="1">First.</mrk> <mrk mtype="seg" mid="2">Second.</mrk></seg-source>
      </trans-unit>
    </body>
  </file>
</xliff>`
	got := writeEdited(t, untranslated, "fr", func(b *model.Block) {
		b.SetTargetRuns("fr", []model.Run{model.TextR("Un."), model.TextR("Deux.")})
		b.SetTargetSegmentation("fr", []model.Span{
			{ID: "1", Range: model.SpanAnchor(model.RunPos{Run: 0}, model.RunPos{Run: 1})},
			{ID: "2", Range: model.SpanAnchor(model.RunPos{Run: 1}, model.RunPos{Run: 2})},
		})
	})
	assert.Contains(t, got, `<target xml:lang="fr"><mrk mid="1" mtype="seg">Un.</mrk><mrk mid="2" mtype="seg">Deux.</mrk></target>`)
}
