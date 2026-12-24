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

// draftJob is one job that drafts a.json into one language.
type draftJob struct {
	p      *changes.Producer
	locale model.LocaleID
	blocks map[string]*model.Block
}

// startDraft reads a.json as a drafting job does, before it writes anything.
func (f *fixture) startDraft(t *testing.T, locale model.LocaleID) *draftJob {
	t.Helper()
	rows, err := f.store.ItemBlocks(t.Context(), f.project.ID, "main", "a.json", nil)
	require.NoError(t, err)
	j := &draftJob{p: changes.NewProducer(f.store, f.project, "main", nil, nil), locale: locale, blocks: map[string]*model.Block{}}
	j.p.Read(rows)
	for _, sb := range rows {
		j.blocks[sb.SourceID] = sb.Block
	}
	return j
}

// draft commits a translation of one block with the candidate it was made
// from, as the drafting tool leaves both, and returns the blocks that landed.
func (j *draftJob) draft(t *testing.T, key, text string) []*model.Block {
	t.Helper()
	b := j.blocks[key]
	b.SetTargetText(j.locale, text)
	b.AddAltTranslation(&model.AltTranslation{Locale: j.locale, Origin: "ai:demo", Target: []model.Run{model.TextR(text)}})
	landed, err := j.p.Commit(t.Context(), "ai-translate", []*model.Block{b})
	require.NoError(t, err)
	return landed
}

func (f *fixture) row(t *testing.T, item, key string) *venue.StoredBlock {
	t.Helper()
	rows, err := f.store.ItemBlocks(t.Context(), f.project.ID, "main", item, []string{key})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}

// candidates are the candidates a block holds, by language.
func candidates(b *model.Block) map[model.LocaleID][]string {
	out := map[model.LocaleID][]string{}
	for _, a := range b.AltTranslations() {
		out[a.Locale] = append(out[a.Locale], model.RunsText(a.Target))
	}
	return out
}

// Two languages of one block are drafted by two jobs at the same time. Each
// job read the block before the other wrote, and neither is late: a draft in
// French says nothing about one in German.
func TestProducer_TwoLanguagesOfOneBlockDraftedTogether(t *testing.T) {
	f := newFixture(t)
	de, fr := f.startDraft(t, "de"), f.startDraft(t, "fr")
	assert.Len(t, de.draft(t, "two", "Zweiter"), 1)
	assert.Len(t, fr.draft(t, "two", "Deuxième"), 1, "the job is told that its draft landed")

	b := f.row(t, "a.json", "two").Block
	assert.Equal(t, "Zweiter", b.TargetText("de"))
	assert.Equal(t, "Deuxième", b.TargetText("fr"))
	assert.Equal(t, map[model.LocaleID][]string{"de": {"Zweiter"}, "fr": {"Deuxième"}}, candidates(b))
}

// A block drafted again keeps the candidate of its last draft, and the other
// languages keep theirs.
func TestProducer_ADraftReplacesTheCandidateOfTheLastOne(t *testing.T) {
	f := newFixture(t)
	f.startDraft(t, "de").draft(t, "two", "Zweiter")
	f.startDraft(t, "fr").draft(t, "two", "Deuxième")

	two := read(t, f.svc, "a.json", "two")
	res, err := f.svc.Apply(t.Context(), change.Set{Ops: []change.Op{setText(two.Ref, two.Rev, "The second one")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	de, fr := f.startDraft(t, "de"), f.startDraft(t, "fr")
	de.draft(t, "two", "Der zweite")
	fr.draft(t, "two", "Le deuxième")
	assert.Equal(t, map[model.LocaleID][]string{"de": {"Der zweite"}, "fr": {"Le deuxième"}},
		candidates(f.row(t, "a.json", "two").Block))
}

// A candidate read from the document stays when a tool adds its own, and so
// does the one another producer left.
func TestProducer_ADraftKeepsTheCandidatesOfOthers(t *testing.T) {
	f := newFixture(t)
	first := f.startDraft(t, "de")
	b := first.blocks["two"]
	for _, a := range []*model.AltTranslation{
		{Locale: "de", Origin: "ai", FromOriginal: true, Target: []model.Run{model.TextR("Aus der Datei")}},
		{Origin: "ai", Target: []model.Run{model.TextR("Ohne Sprache")}},
		{Locale: "de", Origin: "tm", Target: []model.Run{model.TextR("Aus dem Speicher")}},
	} {
		b.AddAltTranslation(a)
	}
	first.draft(t, "two", "Zweiter")

	second := f.startDraft(t, "de")
	second.draft(t, "two", "Der zweite")
	assert.Equal(t, map[model.LocaleID][]string{
		"":   {"Ohne Sprache"},
		"de": {"Aus der Datei", "Aus dem Speicher", "Der zweite"},
	}, candidates(f.row(t, "a.json", "two").Block))
}

// What a pass found on a translation stays off the row once a person rewrote
// that translation or the source, and lands when the person rewrote another
// language.
func TestProducer_ACandidateIsJudgedByItsOwnLanguage(t *testing.T) {
	for _, tt := range []struct {
		name, edited string
		lands        bool
	}{
		{"another language was rewritten", "fr", true},
		{"its own language was rewritten", "de", false},
		{"the source was rewritten", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.startDraft(t, "de").draft(t, "one", "Erster")
			job := f.startDraft(t, "de")

			one := read(t, f.svc, "a.json", "one")
			at, rev := one.Ref, one.Rev
			if tt.edited != "" {
				ed, ok := one.Editions[tt.edited]
				require.True(t, ok)
				at.Edition, rev = model.Variant(model.LocaleID(tt.edited)), ed.Rev
			}
			res, err := f.svc.Apply(t.Context(), change.Set{Ops: []change.Op{setText(at, rev, "Rewritten")}}, person)
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

			b := job.blocks["one"]
			b.AddAltTranslation(&model.AltTranslation{Locale: "de", Origin: "tm", Target: []model.Run{model.TextR("Aus dem Speicher")}})
			landed, err := job.p.Commit(t.Context(), "recycle", []*model.Block{b})
			require.NoError(t, err)

			want := []string{"Erster"}
			if tt.lands {
				want = append(want, "Aus dem Speicher")
			}
			assert.Equal(t, tt.lands, len(landed) == 1)
			assert.Equal(t, want, candidates(f.row(t, "a.json", "one").Block)["de"])
		})
	}
}

// A pass that records a verdict and names no language judged the block as a
// whole, so its verdict stays off a row any part of which moved.
func TestProducer_AVerdictOnTheWholeBlockIsJudgedByEveryLanguage(t *testing.T) {
	f := newFixture(t)
	job := f.startDraft(t, "de")
	f.startDraft(t, "de").draft(t, "one", "Erster")

	b := job.blocks["one"]
	b.Properties = map[string]string{"review": "good"}
	landed, err := job.p.Commit(t.Context(), "ai-review", []*model.Block{b})
	require.NoError(t, err)
	assert.Empty(t, landed)
	assert.Empty(t, f.row(t, "a.json", "one").Block.Properties["review"])
}
