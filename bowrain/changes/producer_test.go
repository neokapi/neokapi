package changes_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A job's tool drafts translations; the producer commits them as the tool's
// drafts, each with the status and origin the tool gave it.
func TestProducer_CommitsWhatAToolProduced(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)

	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)
	blocks := make([]*model.Block, 0, len(rows))
	for _, sb := range rows {
		sb.Block.SetTargetText("de", "Entwurf "+sb.Block.SourceText())
		sb.Block.StampTargetProvenance("de", model.TargetStatusDraft, model.Origin{Kind: model.OriginAI, Engine: "demo"})
		blocks = append(blocks, sb.Block)
	}
	landed, err := p.Commit(ctx, "translate", blocks)
	require.NoError(t, err)
	assert.Len(t, landed, len(rows))

	after, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range after {
		target, ok := sb.Block.Edition(model.Variant("de"))
		require.True(t, ok, sb.SourceID)
		assert.Equal(t, "Entwurf "+sb.Block.SourceText(), model.RunsText(target.Runs))
		assert.Equal(t, model.Status(model.TargetStatusDraft), target.Status)
		assert.Equal(t, model.OriginAI, target.Origin.Kind)
		assert.Equal(t, "demo", target.Origin.Engine)
	}
}

// A block a person changed after the job read it keeps the person's wording,
// and the job's other drafts land.
func TestProducer_LeavesABlockAPersonChangedSinceTheRead(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)

	one := read(t, f.svc, "a.json", "one")
	at := one.Ref
	at.Edition = model.EditionKey{Locale: "fr"}
	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setText(at, one.Editions["fr"].Rev, "Le premier, relu")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	for _, sb := range rows {
		sb.Block.SetTargetText("fr", "Brouillon "+sb.Block.SourceText())
	}
	landed, err := p.Commit(ctx, "translate", []*model.Block{rows[0].Block, rows[1].Block})
	require.NoError(t, err)
	require.Len(t, landed, 1, "only the block nobody changed since the read takes the draft")

	after, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range after {
		switch sb.SourceID {
		case "one":
			assert.Equal(t, "Le premier, relu", sb.Block.TargetText("fr"), "the person's wording stays")
		case "two":
			assert.Equal(t, "Brouillon Second", sb.Block.TargetText("fr"))
		}
	}
}

// An extraction tool marks a span on the source it read. A person rewrites the
// source before the job commits, so the span would mark other words: it does
// not land, and an overlay on a source nobody touched does.
func TestProducer_LeavesAnOverlayOnContentThatMovedSinceTheRead(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)

	two := read(t, f.svc, "a.json", "two")
	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setText(two.Ref, two.Rev, "Totally different wording")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	for _, sb := range rows {
		b := sb.Block
		b.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "entity:0", Range: model.RangeAnchor(b.SourceRuns(), 0, 5),
			Value: &model.EntityAnnotation{Text: b.SourceText()[:5]}})
	}
	landed, err := p.Commit(ctx, "extract", []*model.Block{rows[0].Block, rows[1].Block})
	require.NoError(t, err)
	require.Len(t, landed, 1, "only the block whose source the tool read takes its span")

	after, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range after {
		span := sb.Block.OverlaySpan(model.OverlayEntity, "entity:0")
		switch sb.SourceID {
		case "one":
			require.NotNil(t, span, "a span on an unchanged source lands")
		case "two":
			assert.Equal(t, "Totally different wording", sb.Block.SourceText())
			assert.Nil(t, span, "a span on a source that moved does not land")
		}
	}
}

// A tool writes block annotations and properties beside the content: a draft
// with its candidates, and a block it only analysed. Both land on the rows. A
// block a person changed since the read keeps what it holds, and what the tool
// found on its old content stays off it.
func TestProducer_KeepsTheAnnotationsAndPropertiesAToolWrote(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	more, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "b.json", nil)
	require.NoError(t, err)
	rows = append(rows, more...)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)

	three := read(t, f.svc, "b.json", "three")
	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setText(three.Ref, three.Rev, "Third, rewritten")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	byKey := map[string]*model.Block{}
	for _, sb := range rows {
		byKey[sb.SourceID] = sb.Block
		sb.Block.SetAnno(model.AnnoAltTranslation, &model.AltTranslations{Items: []*model.AltTranslation{
			{Locale: "de", Target: []model.Run{{Text: &model.TextRun{Text: "Kandidat " + sb.SourceID}}}, Score: 0.8}}})
		if sb.Block.Properties == nil {
			sb.Block.Properties = map[string]string{}
		}
		sb.Block.Properties["terminology"] = `[{"term":"` + sb.SourceID + `"}]`
	}
	byKey["one"].SetTargetText("de", "Erster")
	landed, err := p.Commit(ctx, "memory", []*model.Block{byKey["one"], byKey["two"], byKey["three"]})
	require.NoError(t, err)
	assert.Len(t, landed, 2, "the drafts on content nobody moved land")

	stored := func(item, key string) *model.Block {
		got, err := f.store.ItemBlocks(ctx, f.project.ID, "main", item, []string{key})
		require.NoError(t, err)
		require.Len(t, got, 1)
		return got[0].Block
	}
	for _, key := range []string{"one", "two"} {
		b := stored("a.json", key)
		alts := b.AltTranslations()
		require.Len(t, alts, 1, key)
		assert.Equal(t, "Kandidat "+key, model.RunsText(alts[0].Target), key)
		assert.Equal(t, `[{"term":"`+key+`"}]`, b.Properties["terminology"], key)
	}
	assert.Equal(t, "Erster", stored("a.json", "one").TargetText("de"))
	moved := stored("b.json", "three")
	assert.Empty(t, moved.AltTranslations(), "what the tool found on content that moved stays off the row")
	assert.Empty(t, moved.Properties["terminology"])
}

// A pass that no longer stands by what an earlier pass found on a block (a
// candidate it withdraws) removes it from the row. A block a person changed
// since the read keeps what it holds, and a block the pass left alone keeps
// its annotation.
func TestProducer_RemovesTheAnnotationsAToolRemoved(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	candidate := func(key string) *model.AltTranslations {
		return &model.AltTranslations{Items: []*model.AltTranslation{
			{Locale: "de", Target: []model.Run{model.TextR("Kandidat " + key)}, Score: 0.8}}}
	}
	rowsOf := func(items ...string) map[string]*model.Block {
		out := map[string]*model.Block{}
		for _, item := range items {
			got, err := f.store.ItemBlocks(ctx, f.project.ID, "main", item, nil)
			require.NoError(t, err)
			for _, sb := range got {
				out[sb.SourceID] = sb.Block
			}
		}
		return out
	}

	first, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	more, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "b.json", nil)
	require.NoError(t, err)
	first = append(first, more...)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(first)
	found := make([]*model.Block, 0, len(first))
	for _, sb := range first {
		sb.Block.SetAnno(model.AnnoAltTranslation, candidate(sb.SourceID))
		found = append(found, sb.Block)
	}
	landed, err := p.Commit(ctx, "memory", found)
	require.NoError(t, err)
	require.Len(t, landed, 3)

	second, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range second {
		require.Len(t, sb.Block.AltTranslations(), 1, "%s holds the first pass's candidate", sb.SourceID)
	}
	p = changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(second)

	two := read(t, f.svc, "a.json", "two")
	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setText(two.Ref, two.Rev, "Second, rewritten")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	withdrawn := make([]*model.Block, 0, len(second))
	for _, sb := range second {
		sb.Block.DelAnno(model.AnnoAltTranslation)
		withdrawn = append(withdrawn, sb.Block)
	}
	landed, err = p.Commit(ctx, "memory", withdrawn)
	require.NoError(t, err)
	assert.Len(t, landed, 1, "only the block whose content the pass read takes the removal")

	after := rowsOf("a.json", "b.json")
	_, held := after["one"].Anno(model.AnnoAltTranslation)
	assert.False(t, held, "the candidate the pass withdrew leaves the row")
	require.Len(t, after["two"].AltTranslations(), 1, "a block whose content moved since the read keeps what it holds")
	assert.Equal(t, "Kandidat two", model.RunsText(after["two"].AltTranslations()[0].Target))
	require.Len(t, after["three"].AltTranslations(), 1, "a block the pass did not run over keeps its annotation")
}

// A tool's output is never a verdict, whichever job's tool produced it: a
// content-memory recycle that hands back French marked approved lands at
// translated, its wording over an approved translation is kept out, and the
// producer counts what it kept.
func TestProducer_HoldsAToolsDraftsBelowAVerdict(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.SourceID == "one" {
			sb.Block.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
			require.NoError(t, f.store.StoreBlocksForItem(ctx, f.project.ID, "main", "a.json", []*model.Block{sb.Block}))
		}
	}
	rows, err = f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)

	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)
	for _, sb := range rows {
		sb.Block.SetTargetText("fr", "Recycle "+sb.Block.SourceText())
		sb.Block.StampTargetProvenance("fr", model.TargetStatusEstablished, model.Origin{Kind: model.OriginMemory})
	}
	_, err = p.Commit(ctx, "memory-translate", []*model.Block{rows[0].Block, rows[1].Block})
	require.NoError(t, err)
	assert.Equal(t, 1, p.Kept())

	after, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range after {
		fr, _ := sb.Block.Edition(model.Variant("fr"))
		switch sb.SourceID {
		case "one":
			assert.Equal(t, "Premier", model.RunsText(fr.Runs), "the approved translation stays")
			assert.Equal(t, model.Status(model.TargetStatusEstablished), fr.Status)
		case "two":
			assert.Equal(t, "Recycle Second", model.RunsText(fr.Runs))
			assert.Equal(t, model.Status(model.TargetStatusTranslated), fr.Status, "a draft is not a verdict")
		}
	}
}

// approveOne approves block one's French and German translations and returns
// the item's rows as the store now holds them.
func approveOne(t *testing.T, f *fixture) []*venue.StoredBlock {
	t.Helper()
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.SourceID == "one" {
			sb.Block.SetTargetText("de", "Erstens")
			sb.Block.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
			sb.Block.SetEditionStatus(model.Variant("de"), model.Status(model.TargetStatusEstablished))
			require.NoError(t, f.store.StoreBlocksForItem(ctx, f.project.ID, "main", "a.json", []*model.Block{sb.Block}))
		}
	}
	rows, err = f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	return rows
}

func editionOf(t *testing.T, f *fixture, unit string, locale model.LocaleID) model.Edition {
	t.Helper()
	rows, err := f.store.ItemBlocks(t.Context(), f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.SourceID == unit {
			e, ok := sb.Block.Edition(model.Variant(locale))
			require.True(t, ok, "%s holds %s", unit, locale)
			return e
		}
	}
	t.Fatalf("no block %s", unit)
	return model.Edition{}
}

// A draft that leaves an approved translation out has replaced it as much as
// one that rewrites it: the approved translation is kept.
func TestProducer_KeepsAnApprovedTranslationADraftLeavesOut(t *testing.T) {
	f := newFixture(t)
	rows := approveOne(t, f)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)
	var one *model.Block
	for _, sb := range rows {
		if sb.SourceID == "one" {
			one = sb.Block
		}
	}
	require.True(t, one.RemoveEdition(model.Variant("fr")))
	_, err := p.Commit(t.Context(), "memory-translate", []*model.Block{one})
	require.NoError(t, err)
	assert.Equal(t, 1, p.Kept())
	fr := editionOf(t, f, "one", "fr")
	assert.Equal(t, "Premier", model.RunsText(fr.Runs))
	assert.Equal(t, model.Status(model.TargetStatusEstablished), fr.Status)
}

// A tool that returns an approved translation's wording at a lower status,
// or with another origin or score, would withdraw the approval: the approved
// translation is kept as the job read it.
func TestProducer_KeepsAnApprovalADraftWouldLower(t *testing.T) {
	cases := map[string]func(e *model.Edition){
		"at draft":       func(e *model.Edition) { e.Status = model.Status(model.TargetStatusDraft) },
		"at translated":  func(e *model.Edition) { e.Status = model.Status(model.TargetStatusTranslated) },
		"another origin": func(e *model.Edition) { e.Origin = model.Origin{Kind: model.OriginAI, Engine: "other"} },
		"another score":  func(e *model.Edition) { e.Score = 0.3 },
	}
	for name, lower := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			rows := approveOne(t, f)
			before := editionOf(t, f, "one", "fr")
			p := changes.NewProducer(f.store, f.project, "main", nil, nil)
			p.Read(rows)
			var one *model.Block
			for _, sb := range rows {
				if sb.SourceID == "one" {
					one = sb.Block
				}
			}
			e, ok := one.TargetEdition("fr")
			require.True(t, ok)
			lower(&e)
			one.SetEdition(model.Variant("fr"), e)
			_, err := p.Commit(t.Context(), "memory-translate", []*model.Block{one})
			require.NoError(t, err)
			assert.Equal(t, 1, p.Kept())
			fr := editionOf(t, f, "one", "fr")
			assert.Equal(t, "Premier", model.RunsText(fr.Runs))
			assert.Equal(t, model.Status(model.TargetStatusEstablished), fr.Status, "the approval stands")
			assert.Equal(t, before.Origin, fr.Origin)
			assert.InDelta(t, before.Score, fr.Score, 0)
		})
	}
}

// A re-draft names one edition. Its draft replaces that approved translation;
// the block's other approved translations are kept.
func TestProducer_ARedraftReplacesOnlyTheEditionItNames(t *testing.T) {
	f := newFixture(t)
	rows := approveOne(t, f)
	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.Read(rows)
	var one *model.Block
	for _, sb := range rows {
		if sb.SourceID == "one" {
			one = sb.Block
		}
	}
	p.Redraft(one.ID, model.Variant("fr"))
	one.SetTargetText("fr", "Le premier")
	one.SetTargetText("de", "Der erste")
	_, err := p.Commit(t.Context(), "translate", []*model.Block{one})
	require.NoError(t, err)
	assert.Equal(t, 1, p.Kept(), "the German translation nobody asked to redraft is kept")
	fr := editionOf(t, f, "one", "fr")
	assert.Equal(t, "Le premier", model.RunsText(fr.Runs))
	assert.Equal(t, model.Status(model.TargetStatusTranslated), fr.Status)
	de := editionOf(t, f, "one", "de")
	assert.Equal(t, "Erstens", model.RunsText(de.Runs))
	assert.Equal(t, model.Status(model.TargetStatusEstablished), de.Status)
}

// denyGerman permits everything but a write to the German edition.
type denyGerman struct{}

func (denyGerman) Permit(_ change.Actor, _ *change.Set, op change.Op) *change.Error {
	if op.At.Edition.Locale == "de" {
		return &change.Error{Code: change.CodeNotPermitted, Message: "no German"}
	}
	return nil
}

// A producer judged on someone's behalf writes what the judge permits and
// leaves out the rest, content and metadata alike, counting what it left out.
func TestProducer_JudgedLeavesOutWhatTheJudgeRefuses(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	rows, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	p := changes.NewProducer(f.store, f.project, "main", nil, nil)
	p.JudgeBy(&changes.Judge{
		Policy: denyGerman{},
		Meta: func(_, _ string, m changes.BlockMeta) *change.Error {
			if len(m.Set) > 0 {
				return &change.Error{Code: change.CodeNotPermitted, Message: "no properties"}
			}
			return nil
		},
	})
	p.Read(rows)
	byKey := map[string]*model.Block{}
	for _, sb := range rows {
		byKey[sb.SourceID] = sb.Block
	}
	byKey["one"].SetTargetText("de", "Erster")
	if byKey["two"].Properties == nil {
		byKey["two"].Properties = map[string]string{}
	}
	byKey["two"].Properties["terminology"] = "x"

	landed, err := p.Commit(ctx, "flow:test", []*model.Block{byKey["one"], byKey["two"]})
	require.NoError(t, err)
	assert.Empty(t, landed)
	assert.Equal(t, 2, p.Denied())

	after, err := f.store.ItemBlocks(ctx, f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	for _, sb := range after {
		assert.Empty(t, sb.Block.TargetText("de"), sb.SourceID)
		assert.Empty(t, sb.Block.Properties["terminology"], sb.SourceID)
	}
}
