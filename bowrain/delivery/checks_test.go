package delivery

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/venue/bundle"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// checkedProject is a public project whose translations into nb are held to
// terms, a voice and a limit: "ui" and "docs" each bind a voice, and the
// toolbar in "ui" holds twelve characters.
type checkedProject struct {
	*Publisher
	cs    *bstore.PostgresStore
	bars  *bstore.DeliveryBarStore
	sink  *MemorySink
	proj  *platstore.Project
	voice coreprofile.Store
	terms *terms.InMemoryStore
}

const checkedRecipe = `version: v1
name: checked
defaults:
  source_language: en
collections:
  - name: ui
    content:
      - path: ui/toolbar.json
      - path: ui/*.json
`

func newCheckedProject(t *testing.T) checkedProject {
	t.Helper()
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	voices, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	proj := &platstore.Project{WorkspaceID: "acme", Name: "Docs", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}, DashboardVisibility: "public"}
	require.NoError(t, cs.CreateProject(ctx, proj))

	var recipe project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(checkedRecipe), &recipe))
	require.NoError(t, recipe.LoadContextFiles(fstest.MapFS{"ui/toolbar.json.kapictx.yaml": {Data: []byte("max_chars: 12\n")}}))
	doc, digest, err := project.EncodeGovernance(&recipe)
	require.NoError(t, err)
	require.NoError(t, cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{ProjectID: proj.ID, Stream: "main", Digest: digest, Document: doc})
	}))

	for name, pattern := range map[string]string{"ui": `!`, "docs": `\bman\b`} {
		voice := &coreprofile.VoiceProfile{ID: name, Name: name, Scope: "acme"}
		voice.Style.ProhibitedPatterns = []coreprofile.Pattern{{Regex: pattern, Fails: true}}
		require.NoError(t, voices.CreateProfile(ctx, voice))
		require.NoError(t, cs.CreateCollection(ctx, &platstore.Collection{
			ID: "col-" + name, ProjectID: proj.ID, Name: name, Kind: platstore.CollectionUploaded,
			ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: voice.ID},
		}))
	}

	held := terms.NewInMemoryStore()
	for _, c := range []termtypes.Concept{
		{ID: "c-kapi", DoNotTranslate: true, Terms: []termtypes.Term{{Text: "kapi", Locale: "en", Status: model.TermPreferred}}},
		{ID: "c-file", Terms: []termtypes.Term{
			{Text: "folder", Locale: "en", Status: model.TermPreferred},
			{Text: "mappe", Locale: "nb", Status: model.TermPreferred},
			{Text: "katalog", Locale: "nb", Status: model.TermForbidden},
		}},
		{ID: "c-utilize", Terms: []termtypes.Term{{Text: "utilize", Locale: "en", Status: model.TermForbidden}}},
	} {
		require.NoError(t, held.AddConcept(ctx, c))
	}

	bars := bstore.NewDeliveryBarStore(db.DB)
	require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", "the docs build reads it"))
	sink := &MemorySink{}
	return checkedProject{
		cs: cs, bars: bars, sink: sink, proj: proj, voice: voicescope.InWorkspace(voices, "acme"), terms: held,
		Publisher: &Publisher{
			Content: cs, Bars: bars, Sink: sink, Workspaces: acmeWorkspace(),
			Checks: func(workspaceID string) jobs.PointCheckBinding {
				assert.Equal(t, "acme", workspaceID)
				return jobs.PointCheckBinding{Store: cs, Voice: voices, Terms: func(context.Context) (terms.Terminology, error) { return held, nil }}
			},
		},
	}
}

// put stores an item of a collection with one text per translation.
func (p checkedProject) put(t *testing.T, item, collection string, texts ...[3]string) {
	t.Helper()
	var blocks []*model.Block
	for _, text := range texts {
		b := block(text[0], text[1])
		translated(b, "nb", []model.Run{model.TextR(text[2])}, model.Status(model.TargetStatusTranslated), model.OriginAI)
		blocks = append(blocks, b)
	}
	require.NoError(t, p.cs.StoreItem(t.Context(), p.proj.ID, "main", &platstore.Item{ProjectID: p.proj.ID, Name: item, Format: "json", CollectionID: collection}))
	require.NoError(t, p.cs.StoreBlocksForItem(t.Context(), p.proj.ID, "main", item, blocks))
}

// published are the names of the texts a build finds in the bundle, with the
// checks each failed.
func (p checkedProject) published(t *testing.T, pointer string) map[string]bundle.Checks {
	t.Helper()
	var rd bundle.Reader
	b, err := rd.Open(t.Context(), filepath.Join(dump(t, p.sink), filepath.FromSlash(pointer)))
	require.NoError(t, err)
	got := map[string]bundle.Checks{}
	require.NoError(t, b.Records(t.Context(), nil, func(_ string, rec bundle.Record) error {
		got[rec.Name] = rec.Provenance.Checks
		return nil
	}))
	return got
}

// A translation is held to the checks in force where it stands, when the
// bundle is built: the terms, the voice of its collection and the limit of its
// file. One that fails stays out, under a bar that says so.
func TestPublisher_HoldsBackWhatFailsACheck(t *testing.T) {
	p := newCheckedProject(t)
	p.put(t, "ui/toolbar.json", "col-ui",
		[3]string{"save", "Save", "Lagre"},
		[3]string{"close", "Close", "Lukk alle vinduene"}, // longer than the file's limit
		[3]string{"shout", "Done", "Ferdig!"},             // the voice of ui
	)
	p.put(t, "ui/menu.json", "col-ui",
		[3]string{"long", "Close all", "Lukk alle vinduene"}, // no limit here
	)
	p.put(t, "docs/a.md", "col-docs",
		[3]string{"cheer", "Done", "Ferdig!"},                             // the voice of docs allows it
		[3]string{"one", "You open it", "Her åpner man den"},              // and forbids this
		[3]string{"folder", "Open the folder", "Åpne mappen"},             // an inflected form
		[3]string{"catalog", "Open the folder", "Åpne en katalog"},        // a forbidden term
		[3]string{"name", "kapi", "kapi"},                                 // kept as it is
		[3]string{"lost", "Run kapi", "Kjør verktøyet"},                   // the name is gone
		[3]string{"same", "Status report", "Status report"},               // not translated
		[3]string{"source", "Please utilize it", "Bruk den, er du snill"}, // only the original breaks a rule
	)

	res, err := p.Publish(t.Context(), Request{Project: p.proj.ID, Stream: "main"})
	require.NoError(t, err)
	got := p.published(t, res.Pointer)
	assert.Equal(t, map[string]bundle.Checks{"save": {}, "long": {}, "cheer": {}, "folder": {}, "name": {}, "source": {}}, got)
	assert.Equal(t, map[string]int{"checks": 6}, res.Locales[0].HeldBy)

	// A bar that lets failing translations through says so on each of them, by
	// the rule and without the project's words.
	require.NoError(t, p.bars.Set(t.Context(), p.proj.ID, "nb", bundle.Bar{}, "u1", "everything"))
	res, err = p.Publish(t.Context(), Request{Project: p.proj.ID, Stream: "main"})
	require.NoError(t, err)
	got = p.published(t, res.Pointer)
	assert.Len(t, got, 12)
	assert.Equal(t, bundle.Checks{Failing: 1, Rules: []string{"terms.vocabulary"}}, got["catalog"])
	assert.Equal(t, 1, got["close"].Failing)
	assert.Equal(t, 6, res.Locales[0].Provenance.Checks.Failing)
	assert.Equal(t, 6, res.Locales[0].Provenance.Checks.Passing)
}

// The limits of kapi.yaml hold on every stream: for the check, for a draft and
// for the delivery bar.
func TestLimitsHoldOnEveryStream(t *testing.T) {
	p := newCheckedProject(t)
	ctx := t.Context()
	p.put(t, "ui/toolbar.json", "col-ui", [3]string{"save", "Save", "Lagre"}, [3]string{"close", "Close", "Lukk alle vinduene"})
	require.NoError(t, p.cs.CreateStream(ctx, &platstore.Stream{ProjectID: p.proj.ID, Name: "draft", Parent: "main"}))
	require.NoError(t, p.cs.CreateStream(ctx, &platstore.Stream{ProjectID: p.proj.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}))
	require.NoError(t, p.cs.CopyItemsFromParent(ctx, p.proj.ID, "pr", []string{"ui/toolbar.json"}))

	for _, stream := range []string{"main", "draft", "pr"} {
		checks, err := jobs.ResolvePointChecks(ctx, p.Checks("acme"), p.proj.ID, stream, "ui/toolbar.json", "acme", "nb")
		require.NoError(t, err)
		drafts, err := jobs.TranslateBinding{
			Store: p.cs, Voice: p.voice, Project: p.proj, WorkspaceID: "acme", ProjectID: p.proj.ID,
			Stream: stream, ItemName: "ui/toolbar.json", TargetLocale: "nb",
		}.Resolve(ctx)
		require.NoError(t, err)
		assert.Equal(t, 12, checks.Constraints.MaxChars, "the check on %s", stream)
		assert.Equal(t, 12, drafts.Constraints.MaxChars, "a draft on %s", stream)

		res, err := p.Publish(ctx, Request{Project: p.proj.ID, Stream: stream})
		require.NoError(t, err)
		assert.Equal(t, map[string]bundle.Checks{"save": {}}, p.published(t, res.Pointer), "the delivery bar on %s", stream)
	}
}

// A rule that changes reaches the next bundle, for a translation nobody
// touched.
func TestPublisher_ChecksWithTheRulesOfToday(t *testing.T) {
	p := newCheckedProject(t)
	p.put(t, "docs/a.md", "col-docs", [3]string{"cheer", "Done", "Ferdig!"})
	req := Request{Project: p.proj.ID, Stream: "main"}
	res, err := p.Publish(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Locales[0].Admitted)

	require.NoError(t, p.terms.AddConcept(t.Context(), termtypes.Concept{ID: "c-done", Terms: []termtypes.Term{
		{Text: "ferdig", Locale: "nb", Status: model.TermForbidden},
	}}))
	res, err = p.Publish(t.Context(), req)
	require.NoError(t, err)
	assert.Zero(t, res.Locales[0].Admitted)
	assert.False(t, res.Unchanged)
}

// Where the bound voice is gone, nothing says whether a translation passes.
// The bundle published last stays as it is, and the event is done with.
func TestConsumer_KeepsTheLastBundleWhenAVoiceIsGone(t *testing.T) {
	p := newCheckedProject(t)
	p.put(t, "docs/a.md", "col-docs", [3]string{"cheer", "Done", "Ferdig!"})
	ev := platev.Event{ID: "e1", Type: platev.EventContentPublishRequested, ProjectID: p.proj.ID, WorkspaceID: "acme", Data: map[string]string{"stream": "main"}}
	c := &Consumer{Publisher: p.Publisher}
	first, err := c.Run(t.Context(), ev)
	require.NoError(t, err)
	before := string(p.sink.Objects[first.Pointer])

	require.NoError(t, p.voice.DeleteProfile(t.Context(), "docs"))
	p.put(t, "docs/b.md", "col-docs", [3]string{"more", "More", "Mer"})
	_, err = p.Publish(t.Context(), Request{Project: p.proj.ID, Stream: "main"})
	require.ErrorIs(t, err, jobs.ErrVoiceUnresolved)
	res, err := c.Run(t.Context(), ev)
	require.NoError(t, err)
	assert.Nil(t, res)
	assert.Equal(t, before, string(p.sink.Objects[first.Pointer]))
}
