package blockstore

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// linkRuns is before, a link around words and after, as a Word file has it:
// the bytes of the link name its address by a number of the file.
func linkRuns(before, words, after, number, address string) []model.Run {
	return []model.Run{
		model.TextR(before),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: fmt.Sprintf(`<w:hyperlink r:id="%s">`, number), Attrs: map[string]string{model.AttrHref: address}}},
		model.TextR(words),
		{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</w:hyperlink>"}},
		model.TextR(after),
	}
}

func TestTargetOverlay_For(t *testing.T) {
	const one, two = "https://a.example/one", "https://b.example/two"
	source := func(number, address string) *model.Block {
		b := model.NewBlock("b1", "")
		b.SetSourceRuns(linkRuns("Read ", "the guide", " first.", number, address))
		return b
	}
	answer := func(number, address string) []model.Run {
		return linkRuns("Lisez ", "le guide", " d'abord.", number, address)
	}
	stored := func(runs []model.Run) TargetOverlay {
		original := source("rId1", one)
		return TargetOverlay{Runs: runs, Status: string(model.TargetStatusTranslated),
			Source: BlockSourceStamp(original), SourceCodes: BlockSourceCodes(original)}
	}
	unrecorded := stored(answer("rId1", one))
	unrecorded.SourceCodes = nil
	plain := model.NewBlock("b1", "Read the guide first.")
	other := source("rId1", one)
	other.SetSourceRuns(linkRuns("Read ", "the manual", " first.", "rId1", one))

	for _, tc := range []struct {
		name    string
		overlay TargetOverlay
		read    *model.Block
		// want is nil for a stale overlay.
		want  []model.Run
		draft bool
	}{
		{name: "the source as it was", overlay: stored(answer("rId1", one)), read: source("rId1", one), want: answer("rId1", one)},
		{name: "a corrected link", overlay: stored(answer("rId1", one)), read: source("rId1", two), want: answer("rId1", two), draft: true},
		{name: "another number for the link", overlay: stored(answer("rId1", one)), read: source("rId7", one), want: answer("rId7", one)},
		{name: "a link taken out", overlay: stored(answer("rId1", one)), read: plain},
		{name: "other words", overlay: stored(answer("rId1", one)), read: other},
		{name: "an earlier kapi, the source as it was", overlay: unrecorded, read: source("rId1", one), want: answer("rId1", one)},
		{name: "an earlier kapi, another number", overlay: unrecorded, read: source("rId7", one), want: answer("rId7", one)},
		{name: "an earlier kapi, another link", overlay: unrecorded, read: source("rId1", two)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.overlay.For(tc.read, "fr")
			require.Equal(t, tc.want != nil, ok)
			if !ok {
				return
			}
			assert.Equal(t, tc.want, got.Runs)
			status := string(model.TargetStatusTranslated)
			if tc.draft {
				status = string(model.TargetStatusDraft)
			}
			assert.Equal(t, status, got.Status)
			again, ok := got.For(tc.read, "fr")
			require.True(t, ok)
			assert.Equal(t, got, again)
		})
	}

	t.Run("a link added", func(t *testing.T) {
		o := TargetOverlay{Runs: []model.Run{model.TextR("Lisez le guide d'abord.")}, Source: BlockSourceStamp(plain), SourceCodes: BlockSourceCodes(plain)}
		require.Empty(t, o.SourceCodes)
		_, ok := o.For(source("rId1", one), "fr")
		assert.False(t, ok)
		_, ok = o.For(plain, "fr")
		assert.True(t, ok)
	})
}

// The codes a producer records say nothing of the words: a source a step
// redacted is recorded as the file holds it, and its words stay in the file.
func TestBlockSourceCodes_HoldNoWords(t *testing.T) {
	b := model.NewBlock("b1", "")
	b.SetSourceRuns([]model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne:   {model.TextR("Mr Bean has "), {Ph: &model.PlaceholderRun{ID: "1", Type: "code:variable", Data: "{n}"}}, model.TextR(" file")},
		model.PluralOther: {model.TextR("Mr Bean has files")},
	}}}})
	codes := BlockSourceCodes(b)
	assert.Empty(t, model.RunsText(codes))
	require.Len(t, codes, 1)
	assert.Equal(t, "{n}", codes[0].Plural.Forms[model.PluralOne][0].Ph.Data)
}
