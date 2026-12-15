package change_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// literalTagBlocks are 17 blocks of this repository's documentation whose
// text describes the inline-code tag syntax, as the Markdown reader reads
// them.
func literalTagBlocks(t *testing.T) map[string][]model.Run {
	t.Helper()
	raw, err := os.ReadFile("../model/testdata/literal_tag_blocks.json")
	require.NoError(t, err)
	var blocks []struct {
		ID   string      `json:"id"`
		Runs []model.Run `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(raw, &blocks))
	require.Len(t, blocks, 17)
	out := map[string][]model.Run{}
	for _, b := range blocks {
		out[b.ID] = b.Runs
	}
	return out
}

func jsonOf(t *testing.T, runs []model.Run) string {
	t.Helper()
	b, err := json.Marshal(runs)
	require.NoError(t, err)
	return string(b)
}

// The text a read shows, set back as it is, changes nothing: a tag the
// block's text holds as prose stays text and is never taken for a code.
func TestApplyBlock_LiteralTagsSetBackUnchanged(t *testing.T) {
	for id, runs := range literalTagBlocks(t) {
		t.Run(id, func(t *testing.T) {
			b := model.NewRunsBlock("p", runs)
			want := jsonOf(t, b.SourceRuns())
			res := apply(t, b, person, setText("", sourceRev(b), model.RunsEditText(b.SourceRuns())))
			requireApplied(t, res)
			assert.Equal(t, want, jsonOf(t, b.SourceRuns()))
		})
	}
}

// The block of f-02 whose code span holds `<x id="1"/>here<x id="/1"/>`, the
// ids of its own codes.
func f02Block(t *testing.T) *model.Block {
	t.Helper()
	b := model.NewRunsBlock("p", literalTagBlocks(t)["vvZ2AAVs"])
	require.Contains(t, model.RunsEditText(b.SourceRuns()), "&lt;x id=\"1\"/>here&lt;x id=\"/1\"/>")
	return b
}

// An edit of the prose around a literal keeps the literal as text, and the
// block's codes as they were.
func TestApplyBlock_EditBesideALiteralTag(t *testing.T) {
	// The redaction guide: "kapi sends the model an opaque token (<x id="…"/>)".
	b := model.NewRunsBlock("p", literalTagBlocks(t)["QP44As8l"])
	before := b.SourceRuns()
	text := strings.Replace(model.RunsEditText(before), "an opaque", "a plain", 1)
	require.NotEqual(t, model.RunsEditText(before), text)

	requireApplied(t, apply(t, b, person, setText("", sourceRev(b), text)))
	after := b.SourceRuns()
	assert.True(t, model.DiffRunCodes(before, after).Balanced(), "no code is added or dropped")
	assert.Contains(t, model.RunsText(after), `<x id="…"/>`)
	assert.Contains(t, model.RunsText(after), "a plain")
}

// A find names a literal as a read shows it, escaped, and a replacement may
// write one.
func TestApplyBlock_ReplaceALiteralTag(t *testing.T) {
	b := f02Block(t)
	before := b.SourceRuns()
	res := apply(t, b, person, replace("", sourceRev(b), find(`&lt;x id="1"/>here&lt;x id="/1"/>`, `&lt;x id="1"/>there&lt;x id="/1"/>`)))
	requireApplied(t, res)
	after := b.SourceRuns()
	assert.True(t, model.DiffRunCodes(before, after).Balanced())
	assert.Contains(t, model.RunsText(after), `<x id="1"/>there<x id="/1"/>`)
}

// A tag written as a tag is a code, as it always was: an edit that writes the
// block's literal unescaped names the code span's own code again.
func TestApplyBlock_ATagIsStillACode(t *testing.T) {
	b := f02Block(t)
	text := strings.Replace(model.RunsEditText(b.SourceRuns()), `&lt;x id="1"/>here&lt;x id="/1"/>`, `<x id="1"/>here<x id="/1"/>`, 1)
	requireApplied(t, apply(t, b, person, setText("", sourceRev(b), text)))
	assert.Equal(t, "<1><1>here</1></1>", shape(b.SourceRuns()), "the tags are the block's code, cloned")
}
