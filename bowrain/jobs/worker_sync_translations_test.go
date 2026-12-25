package jobs

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// pushedBy are the parts of a manifest that say who pushes: ida, who holds perms
// in the project for languages, or for every language when none is named.
func pushedBy(c *checkout, perms platauth.Permission, languages ...string) map[string]any {
	return map[string]any{
		"actor_id": "ida",
		"principal": principal.Principal{
			Kind: principal.Person, UserID: "ida", ProjectID: c.pid,
			Project: perms, Workspace: perms, Languages: languages,
		},
	}
}

const mayTranslate = platauth.PermManageFiles | platauth.PermTranslate

// pushAs pushes guide.md with one paragraph for each text, as who.
func (c *checkout) pushAs(who map[string]any, texts ...string) venue.PushMerges {
	c.t.Helper()
	return c.pushBlocks(c.read(texts), who)
}

// in are the server's translations into language, in document order, a dash for
// none.
func (c *checkout) in(language string) []string {
	c.t.Helper()
	var out []string
	for _, r := range c.rows() {
		e, held := r.Block.TargetEdition(model.LocaleID(language))
		if !held {
			out = append(out, "-")
			continue
		}
		out = append(out, model.RunsText(e.Runs))
	}
	return out
}

func (c *checkout) edition(place int, language string) model.Edition {
	c.t.Helper()
	e, held := c.rows()[place].Block.TargetEdition(model.LocaleID(language))
	require.True(c.t, held)
	return e
}

// The first push of a project brings what its translated files hold, in the
// same transition as the texts. The translations land without an approval, as
// made from the text beside them, and the pusher answers for them.
func TestAPushBringsTheTranslationsOfTheFiles(t *testing.T) {
	c := newCheckout(t, "file-translations")
	c.files = map[string][]string{"nb": {"Hei", "", "Slutt"}, "fr": {"Bonjour"}}
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on", "The end")

	assert.Equal(t, []string{"Hei", "-", "Slutt"}, c.in("nb"))
	assert.Equal(t, []string{"Bonjour", "-", "-"}, c.in("fr"))
	require.NotNil(t, c.parts.Translations)
	assert.Equal(t, map[string]int{"nb": 2, "fr": 1}, c.parts.Translations.Taken)
	assert.Empty(t, c.parts.Translations.Refused)

	first := c.rows()[0]
	hei := c.edition(0, "nb")
	assert.Equal(t, model.Status(model.TargetStatusTranslated), hei.Status)
	require.NotNil(t, hei.Derived)
	assert.Equal(t, first.SourceRevision, hei.Derived.Rev)
	authors, err := c.deps.ContentStore.(store.TargetAuthorStore).LastTargetAuthors(t.Context(), c.pid, "main", []string{first.ID}, []string{"nb"})
	require.NoError(t, err)
	assert.Equal(t, map[store.TargetRef]string{{BlockID: first.ID, Locale: "nb"}: "ida"}, authors)

	// The server has them now, so the next push sends none, and one the file
	// got since goes alone, without its text.
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on", "The end")
	assert.Zero(t, c.sentTranslations)
	assert.Nil(t, c.parts.Translations)
	c.files["fr"] = []string{"Bonjour", "Lire la suite"}
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on", "The end")
	assert.Zero(t, c.sent)
	assert.Equal(t, 1, c.sentTranslations)
	assert.Equal(t, []string{"Bonjour", "Lire la suite", "-"}, c.in("fr"))
	assert.Equal(t, map[string]int{"fr": 1}, c.parts.Translations.Taken)
}

// A translation reaches a text the server holds already, when a file got it
// later. Nothing else about the text changes: not its source, the hash a later
// push compares, the translations it has or what somebody recorded on it.
func TestATranslationReachesATextTheServerHolds(t *testing.T) {
	c := newCheckout(t, "later-translation")
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
	id := c.rows()[0].ID
	_, err := c.deps.ContentStore.UpdateBlock(t.Context(), c.pid, "main", id, func(cur *venue.StoredBlock) error {
		cur.Block.SetTargetText("fr", "Bonjour")
		cur.Block.Properties = map[string]string{"source.note": "a greeting"}
		cur.Block.Overlays = []model.Overlay{{Type: model.OverlayTerm, Spans: []model.Span{{ID: "s1"}}}}
		cur.Block.SetEditionStatus(model.EditionKey{}, model.Status(model.SourceStatusEstablished))
		return nil
	})
	require.NoError(t, err)
	before, treeBefore := c.rows()[0], c.tree()

	c.bring(pushedBy(c, mayTranslate), "nb", "Hei")

	after := c.rows()[0]
	assert.Equal(t, []string{"Hei", "-"}, c.in("nb"))
	assert.Equal(t, []string{"Bonjour", "-"}, c.in("fr"))
	assert.Equal(t, before.SourceRuns(), after.SourceRuns())
	assert.Equal(t, before.ContextHash, after.ContextHash)
	assert.Equal(t, before.Properties, after.Properties)
	assert.Equal(t, before.Overlays, after.Overlays)
	source, _ := after.Edition(model.EditionKey{})
	assert.Equal(t, model.Status(model.SourceStatusEstablished), source.Status)
	assert.Equal(t, treeBefore, c.tree())
}

// bring pushes translations into language alone, the first word for the first
// text the server holds, and no text.
func (c *checkout) bring(who map[string]any, language string, words ...string) {
	c.t.Helper()
	chunk := &pb.SyncChunk{ContentType: venue.TranslationsChunk, RecordCount: int32(len(words))}
	blocks := make([]*model.Block, 0, len(words))
	for i, r := range c.rows() {
		b := &model.Block{ID: r.ID, Name: r.Name, Key: r.SourceID, Type: r.Type, Translatable: r.Translatable}
		b.SetSourceRuns(r.SourceRuns())
		blocks = append(blocks, b)
		if i >= len(words) {
			continue
		}
		st, err := venue.TranslationToProto(venue.FileTranslation{
			Item: guide, Unit: r.SourceID, Key: model.Variant(model.LocaleID(language)),
			Edition: model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: words[i]}}}},
		})
		require.NoError(c.t, err)
		chunk.Translations = append(chunk.Translations, st)
	}
	manifest := map[string]any{"tree": venue.TreeFromBlocks(map[string][]*model.Block{guide: blocks}), "scope": []string{"*.md"}, "items": []any{}}
	maps.Copy(manifest, who)
	job := uploadPush(c.t, c.deps, c.pid+"-"+id.New(), c.pid, nil, manifest, chunk)
	require.NoError(c.t, ProcessSyncPushJobForTest(c.t.Context(), c.deps, job.ID))
}

// A translation the server has stands, whatever the file says: somebody may
// have written or approved it there. One somebody emptied is still theirs.
func TestAPushNeverReplacesATranslationTheServerHas(t *testing.T) {
	c := newCheckout(t, "server-translation")
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on", "The end")
	for i, text := range []string{"God dag", ""} {
		_, err := c.deps.ContentStore.UpdateBlock(t.Context(), c.pid, "main", c.rows()[i].ID, func(cur *venue.StoredBlock) error {
			cur.Block.SetTargetText("nb", text)
			return nil
		})
		require.NoError(t, err)
	}
	c.files = map[string][]string{"nb": {"Hei", "Les videre", "Slutt"}}
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on", "The end")
	assert.Equal(t, 1, c.sentTranslations)
	assert.Equal(t, []string{"God dag", "", "Slutt"}, c.in("nb"))

	// A client that sends them all the same changes nothing.
	c.bring(pushedBy(c, mayTranslate), "nb", "Hei!", "Les videre!", "Slutt!")
	assert.Equal(t, []string{"God dag", "", "Slutt"}, c.in("nb"))
}

// A run that read a text before the push landed drafted a translation of it.
// The one from the file stands, and the draft of a text the file has no
// translation of lands.
func TestADraftUnderWayLeavesTheTranslationOfTheFile(t *testing.T) {
	c := newCheckout(t, "under-way")
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
	proj, err := c.deps.ContentStore.GetProject(t.Context(), c.pid)
	require.NoError(t, err)
	rows := c.rows()
	run := changes.NewProducer(c.deps.ContentStore, proj, "main", nil, nil)
	run.Read(rows)

	c.files = map[string][]string{"nb": {"Hei"}}
	c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")

	blocks := make([]*model.Block, 0, len(rows))
	for _, r := range rows {
		r.Block.SetTargetText("nb", "Utkast")
		blocks = append(blocks, r.Block)
	}
	_, err = run.Commit(t.Context(), "translate", blocks)
	require.NoError(t, err)
	assert.Equal(t, []string{"Hei", "Utkast"}, c.in("nb"))
}

// Writing a translation takes the permission to translate into its language,
// and what the access state of the text asks for, as an edit on the web does.
// What the pusher may not write is counted, and the texts land all the same.
func TestATranslationTakesTheRightToTranslate(t *testing.T) {
	for name, tc := range map[string]struct {
		perms     platauth.Permission
		languages []string
		access    string
		taken     map[string]int
		refused   map[string]int
	}{
		"files only":                 {perms: platauth.PermManageFiles, refused: map[string]int{"fr": 1, "nb": 1}},
		"one language":               {perms: mayTranslate, languages: []string{"nb"}, taken: map[string]int{"nb": 1}, refused: map[string]int{"fr": 1}},
		"every language":             {perms: mayTranslate, taken: map[string]int{"fr": 1, "nb": 1}},
		"a restricted text":          {perms: mayTranslate, access: bstore.BlockAccessRestricted, refused: map[string]int{"fr": 1, "nb": 1}},
		"a restricted text, reviews": {perms: mayTranslate | platauth.PermReview, access: bstore.BlockAccessRestricted, taken: map[string]int{"fr": 1, "nb": 1}},
		"a published text":           {perms: mayTranslate | platauth.PermReview, access: bstore.BlockAccessPublished, refused: map[string]int{"fr": 1, "nb": 1}},
		"a published text, manages":  {perms: mayTranslate | platauth.PermManageProject, access: bstore.BlockAccessPublished, taken: map[string]int{"fr": 1, "nb": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t, "may-translate")
			if tc.access != "" {
				c.pushAs(pushedBy(c, platauth.PermManageFiles), "Hello")
				require.NoError(t, c.deps.ContentStore.(store.BlockAccessStore).SetBlockAccess(t.Context(), c.pid, "main", c.rows()[0].ID, tc.access, ""))
			}
			c.files = map[string][]string{"nb": {"Hei"}, "fr": {"Bonjour"}}
			c.pushAs(pushedBy(c, tc.perms, tc.languages...), "Hello", "Read on")
			assert.Equal(t, []string{"Hello", "Read on"}, c.texts())
			require.NotNil(t, c.parts.Translations)
			assert.Equal(t, tc.taken, c.parts.Translations.Taken)
			assert.Equal(t, tc.refused, c.parts.Translations.Refused)
			for language, words := range map[string]string{"nb": "Hei", "fr": "Bonjour"} {
				want := []string{"-", "-"}
				if tc.taken[language] > 0 {
					want[0] = words
				}
				assert.Equal(t, want, c.in(language))
			}
		})
	}
}

// A push whose manifest records nobody to judge it by writes no translation.
func TestATranslationOfNobodyIsRefused(t *testing.T) {
	c := newCheckout(t, "nobody")
	c.files = map[string][]string{"nb": {"Hei"}}
	c.push("Hello")
	assert.Equal(t, []string{"-"}, c.in("nb"))
	assert.Equal(t, map[string]int{"nb": 1}, c.parts.Translations.Refused)
}

// A text corrected on the server stays corrected. The translation of the text
// in the file lands beside it as made for the older one, so it reads as
// outdated there.
func TestATranslationOfACorrectedTextLandsAsOutdated(t *testing.T) {
	for _, force := range []bool{false, true} {
		c := newCheckout(t, "corrected")
		c.force = force
		c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")
		c.correct("Hello", "Hello there")
		c.files = map[string][]string{"nb": {"Hei"}}
		c.pushAs(pushedBy(c, mayTranslate), "Hello", "Read on")

		assert.Equal(t, []string{"Hello there", "Read on"}, c.texts())
		assert.Equal(t, []string{"Hei", "-"}, c.in("nb"))
		row, e := c.rows()[0], c.edition(0, "nb")
		require.NotNil(t, e.Derived)
		assert.NotEqual(t, row.SourceRevision, e.Derived.Rev)
		assert.Equal(t, model.Status(model.TargetStatusTranslated), e.Status)
	}
}

// The approval in the project's record comes along with the wording it
// approves, on the reviewer's own authority.
func TestAnApprovalComesWithTheTranslationItApproves(t *testing.T) {
	c := newCheckout(t, "approved")
	c.deps.ReviewAuthority = pushAuthority{review: map[string]bool{"nb": true}}
	c.pushAs(pushedBy(c, mayTranslate|platauth.PermReview), "Hello", "Read on")
	row := c.rows()[0]
	c.files = map[string][]string{"nb": {"Hei", "Les videre"}}
	extra := pushedBy(c, mayTranslate|platauth.PermReview)
	extra["actor_review"] = PushReviewReach{Review: true}
	extra["decisions"] = []venue.UnitDecision{{
		ItemName: guide, Unit: row.SourceID, Variant: "nb",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		DecidedBy: "ida", Basis: row.SourceRevision, Revision: nbText("Hei"), Updated: "2026-12-25T10:00:00Z",
	}}
	c.pushAs(extra, "Hello", "Read on")
	assert.Equal(t, model.Status(model.TargetStatusEstablished), c.edition(0, "nb").Status)
	assert.Equal(t, model.Status(model.TargetStatusTranslated), c.edition(1, "nb").Status)

	// A file can call a translation approved itself. That counts in a language
	// the pusher reviews.
	c.files, c.stated = map[string][]string{"nb": {"Hei", "Les videre", "Slutt"}, "fr": {"Bonjour"}}, model.Status(model.TargetStatusEstablished)
	extra = pushedBy(c, mayTranslate|platauth.PermReview)
	extra["actor_review"] = PushReviewReach{Review: true}
	c.pushAs(extra, "Hello", "Read on", "The end")
	assert.Equal(t, model.Status(model.TargetStatusEstablished), c.edition(2, "nb").Status)
	assert.Equal(t, model.Status(model.TargetStatusTranslated), c.edition(0, "fr").Status)
}

// A file that moved brings its translations to the item that kept its place.
func TestTranslationsFollowAFileThatMoved(t *testing.T) {
	plan := &identityPlan{MovedFrom: map[string]string{"manual.md": guide}}
	sent := []venue.FileTranslation{{Item: guide, Unit: "u-1"}, {Item: "other.md", Unit: "u-2"}}
	_, _, got := plan.followMoves(venue.Tree{"manual.md": {}, "other.md": {}}, nil, nil, sent)
	assert.Equal(t, []venue.FileTranslation{{Item: "manual.md", Unit: "u-1"}, {Item: "other.md", Unit: "u-2"}}, got)
}

// A text nobody translates, and one the server does not know, take none.
func TestATranslationNeedsATextThatAsksForOne(t *testing.T) {
	c := newCheckout(t, "asks")
	c.decorate = func(b *model.Block) { b.Translatable = b.SourceText() != "v1.4.0" }
	blocks := c.read([]string{"v1.4.0", "Hello"})
	who := pushedBy(c, mayTranslate)
	c.pushBlocks(blocks, who)
	c.files = map[string][]string{"nb": {"v1.4.0", "Hei"}}
	again := c.read([]string{"v1.4.0", "Hello"})
	c.pushBlocks(again, who)
	assert.Equal(t, 1, c.sentTranslations)
	assert.Equal(t, []string{"-", "Hei"}, c.in("nb"))

	// The same with the texts in the push. A translation a text brings itself
	// stands before the one in the list.
	list := func(unit, language string) *pb.SyncTranslation {
		st, err := venue.TranslationToProto(venue.FileTranslation{Item: guide, Unit: unit, Key: model.Variant(model.LocaleID(language)),
			Edition: model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Salut"}}}}})
		require.NoError(t, err)
		return st
	}
	again[1].SetTargetText("fr", "Bonjour")
	number, hello := convergence.BlockKey(again[0]), convergence.BlockKey(again[1])
	sent := []*pb.SyncTranslation{list("u-nowhere", "fr"), list(number, "fr"), list(hello, "en"), list(hello, "fr"), list(hello, "de")}
	for name, texts := range map[string][]*pb.SyncBlock{
		"list": nil, "texts": {venue.BlockToProto(again[0], guide), venue.BlockToProto(again[1], guide)},
	} {
		manifest := pushedBy(c, mayTranslate)
		manifest["items"] = []map[string]string{{"name": guide, "format": "markdown"}}
		carry := sent[:3]
		if texts != nil {
			carry = sent
		}
		job := uploadPush(t, c.deps, name, c.pid, texts, manifest, &pb.SyncChunk{ContentType: venue.TranslationsChunk, RecordCount: int32(len(carry)), Translations: carry})
		require.NoError(t, ProcessSyncPushJobForTest(t.Context(), c.deps, job.ID))
		assert.Equal(t, []string{"v1.4.0", "Hello"}, c.texts(), name)
		assert.Equal(t, []string{"-", "Hei"}, c.in("nb"), name)
		assert.Equal(t, []string{"-", "-"}, c.in("en"), name)
	}
	assert.Equal(t, []string{"-", "Bonjour"}, c.in("fr"))
	assert.Equal(t, []string{"-", "Salut"}, c.in("de"))
}

// A preview brings content alone. Main's translations stand under its overlay.
func TestAPreviewBringsNoTranslations(t *testing.T) {
	c := newCheckout(t, "preview")
	c.pushAs(pushedBy(c, mayTranslate), "Hello")
	st, err := venue.TranslationToProto(venue.FileTranslation{Item: guide, Unit: c.rows()[0].SourceID, Key: model.Variant("nb")})
	require.NoError(t, err)
	extra := pushedBy(c, mayTranslate)
	maps.Copy(extra, map[string]any{"stream": "pr-7", "preview": true, "origin": venue.OverlayOrigin{Kind: venue.OriginPreview}})
	job := uploadPush(t, c.deps, "preview", c.pid, nil, extra, &pb.SyncChunk{ContentType: venue.TranslationsChunk, RecordCount: 1, Translations: []*pb.SyncTranslation{st}})
	err = ProcessSyncPushJobForTest(t.Context(), c.deps, job.ID)
	require.ErrorContains(t, err, "translations")
	assert.Equal(t, []string{"-"}, c.in("nb"))
}

// A translation lands with the status its sender gives it. One without a
// status counts as translated, and one made for another source is approved for
// neither.
func TestLandingEdition(t *testing.T) {
	hei := []model.Run{{Text: &model.TextRun{Text: "Hei"}}}
	const here, earlier = "r:00000000000000aa", "r:00000000000000bb"
	draft, translated, approved := model.Status(model.TargetStatusDraft), model.Status(model.TargetStatusTranslated), model.Status(model.TargetStatusEstablished)
	for _, tc := range []struct {
		sent, want model.Status
		madeFor    string
	}{
		{sent: "", madeFor: here, want: translated},
		{sent: draft, madeFor: here, want: draft},
		{sent: approved, madeFor: here, want: approved},
		{sent: approved, want: approved},
		{sent: "", madeFor: earlier, want: translated},
		{sent: draft, madeFor: earlier, want: draft},
		{sent: approved, madeFor: earlier, want: translated},
	} {
		e := model.Edition{Runs: hei, Status: tc.sent, Origin: model.Origin{Kind: model.OriginAI, Engine: "demo"}}
		if tc.madeFor != "" {
			e.Derived = &model.Derivation{Rev: tc.madeFor}
		}
		want := e
		want.Status = tc.want
		assert.Equal(t, want, landingEdition(e, here), "%q made for %q", tc.sent, tc.madeFor)
	}
}
