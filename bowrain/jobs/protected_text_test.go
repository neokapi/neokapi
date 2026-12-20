package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// codeSpanBlock reads "Run `kapi version` now" as the MDX reader holds it: a
// paired code whose text is marked do-not-translate. Its French target is the
// translation given, written by the origin given, with its basis the source
// the block holds, so the decision ledger owes it nothing.
func codeSpanBlock(id string, target []model.Run, origin string) *model.Block {
	source := []model.Run{
		model.TextR("Run "),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode, Data: "`"}},
		{Text: &model.TextRun{Text: "kapi version", NoTranslate: true}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode, Data: "`"}},
		model.TextR(" now"),
	}
	b := model.NewRunsBlock(id, source)
	b.Name = id
	b.SourceLocale = "en"
	b.Translatable = true
	b.SetTargetRuns("fr", target)
	b.StampTargetProvenance("fr", model.TargetStatusDraft, model.Origin{Kind: origin, Tool: "translate"})
	b.SetDerivation(model.EditionKey{Locale: "fr"}, &model.Derivation{Rev: venue.SourceRevision(b, "en")})
	return b
}

// rewrittenTarget is a French draft that rewrote the command inside the code.
func rewrittenTarget() []model.Run {
	return []model.Run{
		model.TextR("Exécutez "),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode, Data: "`"}},
		model.TextR("kapi vérsion"),
		{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode, Data: "`"}},
		model.TextR(" maintenant"),
	}
}

func TestChangedProtectedText(t *testing.T) {
	assert.True(t, ChangedProtectedText(codeSpanBlock("a", rewrittenTarget(), model.OriginAI), "fr"),
		"a model's draft that rewrote the command owes a new draft")
	assert.True(t, ChangedProtectedText(codeSpanBlock("m", rewrittenTarget(), model.OriginMT), "fr"))
	assert.False(t, ChangedProtectedText(codeSpanBlock("p", rewrittenTarget(), model.OriginHuman), "fr"),
		"a person's translation is left for a person")

	kept := rewrittenTarget()
	kept[2] = model.TextR("kapi version")
	assert.False(t, ChangedProtectedText(codeSpanBlock("k", kept, model.OriginAI), "fr"))
	assert.False(t, ChangedProtectedText(codeSpanBlock("n", rewrittenTarget(), model.OriginAI), "de"), "no target in the locale")
}

// A model's draft that rewrote a code span is drafted again by an ordinary
// job, although its source is unchanged and the decision ledger owes it
// nothing, and the content memory, which holds the rewritten pair, does not
// hand it back. A person's translation with the same fault stays.
func TestWorker_RedraftsAModelDraftThatChangedACodeSpan(t *testing.T) {
	f := newPriorFixture(t)
	ctx := t.Context()
	model1 := codeSpanBlock("model-draft", rewrittenTarget(), model.OriginAI)
	person := codeSpanBlock("person", rewrittenTarget(), model.OriginHuman)
	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", priorItem, []*model.Block{model1, person}))
	require.NoError(t, f.tm.Add(ctx, fwmemory.Entry{
		ID:          "e-rewritten",
		Variants:    map[model.LocaleID][]model.Run{"en": model1.SourceRuns(), "fr": rewrittenTarget()},
		HintSrcLang: "en",
	}))

	done := f.translate(t, "job-code-span")
	assert.Equal(t, 1, done.TotalBlocks, "the model's draft is owed a new one; the person's is not")
	assert.Zero(t, done.ViaMemory, "the content memory's rewritten pair is not recycled")

	stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	byName := map[string]*model.Block{}
	for _, sb := range stored {
		byName[sb.Block.Name] = sb.Block
	}
	require.Contains(t, byName, "model-draft")
	require.Contains(t, byName, "person")
	redrafted, ok := byName["model-draft"].TargetEdition("fr")
	require.True(t, ok)
	assert.Contains(t, model.RunsText(redrafted.Runs), "kapi version", "the new draft keeps the command")
	assert.False(t, ChangedProtectedText(byName["model-draft"], "fr"))
	kept, ok := byName["person"].TargetEdition("fr")
	require.True(t, ok)
	assert.Contains(t, model.RunsText(kept.Runs), "kapi vérsion", "the person's translation is not drafted over")
}
