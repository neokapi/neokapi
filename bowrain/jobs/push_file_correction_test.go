package jobs

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// correctsInFile pushes words that a person wrote in nb/guide.md in place of the
// Norwegian translation of the first paragraph. replaces are the wordings the file
// had before, as far as the checkout knows. The original in the file is original.
func (c *checkout) correctsInFile(original, words string, replaces ...string) {
	c.t.Helper()
	c.sendsCorrection(pushedBy(c, mayTranslate), original, words, func(t *venue.FileTranslation) {
		for _, r := range replaces {
			t.Replaces = append(t.Replaces, nbText(r))
		}
	})
}

func (c *checkout) sendsCorrection(who map[string]any, original, words string, change func(*venue.FileTranslation)) {
	c.t.Helper()
	texts := c.texts()
	texts[0] = original
	files := map[string][]*model.Block{guide: c.read(texts)}
	for i, r := range c.rows() {
		files[guide][i].Key = r.SourceID
	}
	first := files[guide][0]
	sent := venue.FileTranslation{
		Item: guide, Unit: convergence.BlockKey(first), Key: model.Variant("nb"), Corrects: true,
		Edition: model.Edition{
			Runs:    []model.Run{{Text: &model.TextRun{Text: words}}},
			Origin:  model.Origin{Kind: model.OriginHuman},
			Derived: &model.Derivation{Rev: venue.SourceRevision(first, "en")},
		},
	}
	if change != nil {
		change(&sent)
	}
	st, err := venue.TranslationToProto(sent)
	require.NoError(c.t, err)
	var blocks []*pb.SyncBlock
	if original != c.texts()[0] {
		blocks = append(blocks, venue.BlockToProto(first, guide))
	}
	manifest := map[string]any{
		"stream": c.stream, "tree": venue.TreeFromBlocks(files), "scope": []string{"*.md"},
		"items": []map[string]string{{"name": guide, "format": "markdown"}},
	}
	maps.Copy(manifest, who)
	job := uploadPush(c.t, c.deps, c.pid+"-"+id.New(), c.pid, blocks, manifest,
		&pb.SyncChunk{ContentType: venue.TranslationsChunk, RecordCount: 1, Translations: []*pb.SyncTranslation{st}})
	require.NoError(c.t, ProcessSyncPushJobForTest(c.t.Context(), c.deps, job.ID))
	c.readParts(job.PushID)
}

// writesOnServer changes the Norwegian translation of the first paragraph as a
// member does in the web editor.
func (c *checkout) writesOnServer(words string, status model.TargetStatus) {
	c.t.Helper()
	ctx, correlation := changes.WithChange(c.t.Context(), "")
	c.writesFirst(ctx, words, status, model.Origin{Kind: model.OriginHuman})
	c.audit(ctx, correlation)
}

// writesFirst writes the Norwegian translation of the first paragraph.
func (c *checkout) writesFirst(ctx context.Context, words string, status model.TargetStatus, origin model.Origin) {
	c.t.Helper()
	_, err := c.deps.ContentStore.UpdateBlock(ctx, c.pid, c.stream, c.rows()[0].ID, func(cur *venue.StoredBlock) error {
		var runs []model.Run
		if words != "" {
			runs = []model.Run{{Text: &model.TextRun{Text: words}}}
		}
		cur.Block.SetTargetEdition(model.Variant("nb"), model.Edition{Runs: runs, Status: model.Status(status), Origin: origin})
		return nil
	})
	require.NoError(c.t, err)
}

// drafts writes a translation as a run on the server does.
func (c *checkout) drafts(words string) {
	c.t.Helper()
	c.writesFirst(c.t.Context(), words, model.TargetStatusTranslated, model.Origin{Kind: model.OriginAI, Engine: "demo"})
}

func TestACorrectionInAFileReachesTheServer(t *testing.T) {
	approved, translated := model.TargetStatusEstablished, model.TargetStatusTranslated
	for name, tc := range map[string]struct {
		before   func(c *checkout)
		replaces []string
		kept     bool
	}{
		"in place of a run's draft":                             {before: func(c *checkout) { c.drafts("Utkast") }},
		"in place of a newer draft than the file had":           {before: func(c *checkout) { c.drafts("Nytt utkast") }, replaces: []string{"Utkast"}},
		"in place of what a push brought":                       {before: func(c *checkout) { c.correctsInFile("Hello", "Heisann", "Hei") }},
		"not in place of what a member wrote":                   {before: func(c *checkout) { c.writesOnServer("God dag", translated) }, kept: true},
		"not in place of what a member wrote since the file":    {before: func(c *checkout) { c.writesOnServer("God dag", translated) }, replaces: []string{"Hei"}, kept: true},
		"in place of what a member wrote and the file had":      {before: func(c *checkout) { c.writesOnServer("God dag", translated) }, replaces: []string{"God dag"}},
		"not in place of an approved translation":               {before: func(c *checkout) { c.writesFirst(c.t.Context(), "Hei", approved, model.Origin{}) }, kept: true},
		"in place of an approved translation that the file had": {before: func(c *checkout) { c.writesFirst(c.t.Context(), "Hei", approved, model.Origin{}) }, replaces: []string{"Hei"}},
		"not in place of a translation that a member took out":  {before: func(c *checkout) { c.writesOnServer("", translated) }, kept: true},
		"in place of a draft that replaced what a member wrote": {before: func(c *checkout) { c.writesOnServer("God dag", translated); c.drafts("Utkast") }},
		"not in place of a member's edit of an earlier push of it": {before: func(c *checkout) {
			c.correctsInFile("Hello", "Heisann", "Hei")
			c.writesOnServer("God dag", translated)
		}, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t, "file-correction")
			c.files = map[string][]string{"nb": {"Hei", "Les videre"}}
			c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
			tc.before(c)
			had := c.in("nb")[0]

			c.correctsInFile("Hello", "Hallo der", tc.replaces...)
			require.NotNil(t, c.parts.Translations)
			if tc.kept {
				assert.Equal(t, had, c.in("nb")[0])
				assert.Equal(t, map[string]int{"nb": 1}, c.parts.Translations.Kept)
				assert.Empty(t, c.parts.Translations.Corrected)
				return
			}
			assert.Equal(t, []string{"Hallo der", "Les videre"}, c.in("nb"))
			assert.Equal(t, map[string]int{"nb": 1}, c.parts.Translations.Corrected)
			assert.Empty(t, c.parts.Translations.Kept)
			assert.Empty(t, c.parts.Translations.Taken)
			e := c.edition(0, "nb")
			assert.Equal(t, model.Status(translated), e.Status, "nobody has approved it")
			assert.True(t, store.WrittenByHand(e), "so no run drafts over it")
			require.NotNil(t, e.Derived)
			assert.Equal(t, c.rows()[0].SourceRevision, e.Derived.Rev)
			authors, err := c.deps.ContentStore.(store.TargetAuthorStore).LastTargetAuthors(t.Context(), c.pid, "main", []string{c.rows()[0].ID}, []string{"nb"})
			require.NoError(t, err)
			assert.Equal(t, map[store.TargetRef]string{{BlockID: c.rows()[0].ID, Locale: "nb"}: "ida"}, authors)

			// The same push again has nothing to change.
			c.correctsInFile("Hello", "Hallo der")
			assert.True(t, c.parts.Translations.Empty())
		})
	}
}

// The original changes after the correction, or it had changed before. The
// translation waits for a review, and no run drafts it again.
func TestACorrectionIsOutdatedWhenItsOriginalChanges(t *testing.T) {
	outdated := func(c *checkout) bool {
		row, e := c.rows()[0], c.edition(0, "nb")
		require.NotNil(c.t, e.Derived)
		return store.BasisStale(e.Derived.Rev, row.SourceRevision)
	}
	start := func(t *testing.T) *checkout {
		c := newCheckout(t, "correction-outdated")
		c.files = map[string][]string{"nb": {"Hei", "Les videre"}}
		c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
		return c
	}
	t.Run("after it", func(t *testing.T) {
		c := start(t)
		c.correctsInFile("Hello", "Hallo der", "Hei")
		assert.False(t, outdated(c))
		c.files = nil
		c.pushAs(pushedBy(c, mayTranslate), "Hello everyone", "Read on")
		assert.Equal(t, []string{"Hallo der", "Les videre"}, c.in("nb"))
		assert.True(t, outdated(c))
		assert.True(t, store.WrittenByHand(c.edition(0, "nb")))
	})
	t.Run("before it", func(t *testing.T) {
		c := start(t)
		c.correctsInFile("Hello everyone", "Hallo alle", "Hei")
		assert.Equal(t, []string{"Hello everyone", "Read on"}, c.texts())
		assert.Equal(t, []string{"Hallo alle", "Les videre"}, c.in("nb"))
		assert.False(t, outdated(c), "it was made for the new one")
	})
	t.Run("between the correction and the push", func(t *testing.T) {
		c := start(t)
		c.sendsCorrection(pushedBy(c, mayTranslate), "Hello everyone", "Hallo der", func(sent *venue.FileTranslation) {
			sent.Edition.Derived.Rev = venue.EarlierSource("abc")
		})
		assert.Equal(t, []string{"Hallo der", "Les videre"}, c.in("nb"))
		assert.True(t, outdated(c))
	})
}

// A correction needs the same right as any other translation: to translate into the
// language. An older kapi marks none as a correction.
func TestACorrectionTakesTheRightToTranslate(t *testing.T) {
	c := newCheckout(t, "correction-rights")
	c.files = map[string][]string{"nb": {"Hei"}}
	c.pushAs(pushedBy(c, mayTranslate), "Hello")
	c.sendsCorrection(pushedBy(c, mayTranslate, "fr"), "Hello", "Hallo der", nil)
	assert.Equal(t, []string{"Hei"}, c.in("nb"))
	assert.Equal(t, map[string]int{"nb": 1}, c.parts.Translations.Refused)

	c.sendsCorrection(pushedBy(c, mayTranslate), "Hello", "Hallo der", func(sent *venue.FileTranslation) { sent.Corrects = false })
	assert.Equal(t, []string{"Hei"}, c.in("nb"))
	assert.True(t, c.parts.Translations.Empty())
}

// A stream has the translations of the one it was made from. A translation that a
// member wrote there stays on the stream too.
func TestACorrectionOnAStream(t *testing.T) {
	c := newCheckout(t, "correction-stream")
	c.files = map[string][]string{"nb": {"Hei", "Les videre"}}
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
	require.NoError(t, c.deps.ContentStore.(store.StreamBranchStore).CreateStream(t.Context(), &store.Stream{ProjectID: c.pid, Name: "spring", Parent: "main"}))
	c.stream = "spring"
	c.correctsInFile("Hello", "Hallo der", "Hei")
	assert.Equal(t, []string{"Hallo der", "Les videre"}, c.in("nb"))
	c.stream = "main"
	assert.Equal(t, []string{"Hei", "Les videre"}, c.in("nb"))

	c.writesOnServer("God dag", model.TargetStatusTranslated)
	require.NoError(t, c.deps.ContentStore.(store.StreamBranchStore).CreateStream(t.Context(), &store.Stream{ProjectID: c.pid, Name: "summer", Parent: "main"}))
	c.stream = "summer"
	c.correctsInFile("Hello", "Hallo der")
	assert.Equal(t, []string{"God dag", "Les videre"}, c.in("nb"))
	assert.Equal(t, map[string]int{"nb": 1}, c.parts.Translations.Kept)
}
