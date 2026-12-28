package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newReviewProject scaffolds a project with a placeholder-bearing source, a
// clean fr-FR translation, and a de-DE translation that drops the placeholder
// (a check finding), then opens it.
func newReviewProject(t *testing.T, app *App) (*TabInfo, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "en.json"),
		[]byte(`{"greeting":"Hello {name}","farewell":"Goodbye"}`), 0o644))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "fr-FR.json"),
		[]byte(`{"greeting":"Bonjour {name}","farewell":"Au revoir"}`), 0o644))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "locales", "de-DE.json"),
		[]byte(`{"greeting":"Hallo","farewell":"Tschüss"}`), 0o644))

	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Review",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR", "de-DE"},
		},
		Collections: []project.Collection{{
			Name:    "App",
			Content: []project.ContentItem{{Path: "locales/en.json", Target: "locales/{lang}.json"}},
		}},
		ShipGate: gate.Gate{"translated": {Pct: 100}, "established": {Pct: 50}},
	}
	path := filepath.Join(root, "project.kapi")
	require.NoError(t, project.Save(path, proj))

	tab, err := app.OpenProject(path)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return tab, root
}

func TestGetReviewUnit_ReturnsTextsAndCleanFindings(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)

	d, err := app.GetReviewUnit(tab.ID, "fr-FR", filepath.Join("locales", "fr-FR.json"), "greeting")
	require.NoError(t, err)
	assert.Equal(t, "Hello {name}", d.Source)
	assert.Equal(t, "Bonjour {name}", d.Target)
	assert.Equal(t, "greeting", d.Key)
	assert.Equal(t, "App", d.Collection)
	assert.Equal(t, "translated", d.Status, "no decision recorded yet — presence baseline")
	assert.Empty(t, d.Findings, "the fr-FR translation keeps the placeholder")
}

func TestGetReviewUnit_SurfacesPlaceholderFinding(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)

	d, err := app.GetReviewUnit(tab.ID, "de-DE", filepath.Join("locales", "de-DE.json"), "greeting")
	require.NoError(t, err)
	assert.Equal(t, "Hallo", d.Target)
	require.NotEmpty(t, d.Findings, "the de-DE translation dropped {name}")
	assert.Equal(t, "target", d.Findings[0].Field)
	assert.Equal(t, "de-DE", d.Findings[0].Locale, "a target-side finding carries the checked target locale")
}

// TestToDesktopFinding_CarriesTheAnchor guards the run range on its way to the
// panel: a checker that says which words it objects to must be able to have
// them underlined rather than described.
func TestToDesktopFinding_CarriesTheAnchor(t *testing.T) {
	anchor := model.Anchor{
		Kind:  model.AnchorRange,
		Start: model.RunPos{Run: 0, Offset: 4},
		End:   model.RunPos{Run: 0, Offset: 11},
	}
	f := check.Finding{
		Category:     "terminology",
		Fails:        true,
		Message:      "say `use` instead of `utilize`",
		OriginalText: "utilize",
		Position:     anchor,
	}
	b := &model.Block{ID: "b1", Translatable: true}

	got := toDesktopFinding(f, b, "target", "nb", ContextPointDTO{})
	assert.Equal(t, anchor, got.Position)
}

// TestGetReviewUnit_CarriesTheReviewContext holds the bar the review model
// exists for: a reviewer sees at least what the model was told. The prompt
// carries a block's key and its neighbours; so does the unit detail.
func TestGetReviewUnit_CarriesTheReviewContext(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)

	d, err := app.GetReviewUnit(tab.ID, "fr-FR", filepath.Join("locales", "fr-FR.json"), "greeting")
	require.NoError(t, err)
	require.NotNil(t, d.Context)

	t.Run("the point names where the content sits", func(t *testing.T) {
		assert.Equal(t, "App", d.Context.Point.Collection)
		assert.Equal(t, filepath.ToSlash(filepath.Join("locales", "en.json")), d.Context.Point.Path)
	})

	t.Run("the neighbourhood keeps document order", func(t *testing.T) {
		assert.Equal(t, "greeting", d.Context.Neighbourhood.Key)
		assert.Equal(t, host.DefaultReviewWindow, d.Context.Neighbourhood.Window)
		assert.Empty(t, d.Context.Neighbourhood.Before, "greeting is the first unit in the file")
		require.Len(t, d.Context.Neighbourhood.After, 1)
		assert.Equal(t, "farewell", d.Context.Neighbourhood.After[0].Key)
		assert.NotEmpty(t, d.Context.Neighbourhood.After[0].Source, "a neighbour travels as runs")
	})

	t.Run("the second unit sees the first behind it", func(t *testing.T) {
		later, lerr := app.GetReviewUnit(tab.ID, "fr-FR", filepath.Join("locales", "fr-FR.json"), "farewell")
		require.NoError(t, lerr)
		require.NotNil(t, later.Context)
		require.Len(t, later.Context.Neighbourhood.Before, 1)
		assert.Equal(t, "greeting", later.Context.Neighbourhood.Before[0].Key)
		assert.Empty(t, later.Context.Neighbourhood.After, "farewell is the last unit in the file")
	})

	t.Run("provenance is empty before anyone decides", func(t *testing.T) {
		assert.Empty(t, d.Context.Provenance.ReviewState)
		assert.Empty(t, d.Context.Provenance.By)
	})
}

// TestGetReviewUnit_DirectoryMirrorTarget covers collections with a bare target
// directory such as "{lang}". Path resolution must support these mappings as well
// as patterns containing {filename}, {relpath} or *. The sample's Contracts
// collection uses base legal and target "{lang}".
func TestGetReviewUnit_DirectoryMirrorTarget(t *testing.T) {
	app := newTestApp(t)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "legal", "en"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "legal", "ar"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "legal", "en", "pricing-schedule.json"),
		[]byte(`{"clause":"Net 30 days"}`), 0o644))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "legal", "ar", "pricing-schedule.json"),
		[]byte(`{"clause":"صافي 30 يومًا"}`), 0o644))

	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Contracts",
		Defaults: project.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"ar"},
		},
		Collections: []project.Collection{{
			Name: "Contracts",
			Base: "legal",
			Content: []project.ContentItem{{
				Path:   "en/*.json",
				Target: "{lang}",
			}},
		}},
	}
	path := filepath.Join(root, "project.kapi")
	require.NoError(t, project.Save(path, proj))

	tab, err := app.OpenProject(path)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })

	// Exactly the path a directory-mirror target resolves to, and exactly
	// what the review queue's File field would list.
	d, err := app.GetReviewUnit(tab.ID, "ar", filepath.Join("legal", "ar", "pricing-schedule.json"), "clause")
	require.NoError(t, err)
	assert.Equal(t, "Net 30 days", d.Source)
	assert.Equal(t, "صافي 30 يومًا", d.Target)
}

// The unit detail shows what the project's content memory holds approved for
// the unit's words, and nothing for a unit whose source only reads alike.
func TestGetReviewUnit_ShowsWhatWasApprovedForItsWords(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)
	db, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	require.NoError(t, db.Memory().Add(t.Context(), memory.Entry{
		ID:          "farewell",
		HintSrcLang: "en-US",
		Variants: map[model.LocaleID][]model.Run{
			"en-US": {{Text: &model.TextRun{Text: "Goodbye"}}},
			"fr-FR": {{Text: &model.TextRun{Text: "Au revoir"}}},
		},
	}))

	require.NoError(t, db.Memory().Add(t.Context(), memory.Entry{
		ID:          "alike",
		HintSrcLang: "en-US",
		Variants: map[model.LocaleID][]model.Run{
			"en-US": {{Text: &model.TextRun{Text: "Hello, {name}s"}}},
			"fr-FR": {{Text: &model.TextRun{Text: "Bonjour les {name}s"}}},
		},
	}))

	tests := []struct {
		key  string
		want string
	}{
		{key: "farewell", want: "Au revoir"},
		{key: "greeting"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			d, err := app.GetReviewUnit(tab.ID, "fr-FR", filepath.Join("locales", "fr-FR.json"), tt.key)
			require.NoError(t, err)
			require.NotNil(t, d.Context)
			if tt.want == "" {
				assert.Nil(t, d.Context.History.Match)
				return
			}
			require.NotNil(t, d.Context.History.Match)
			assert.Equal(t, tt.want, d.Context.History.Match.Target)
		})
	}
}

// A document names its texts by the source's path, whichever language it is
// read in, and a language with no translation yet has a unit with no target.
func TestGetReviewUnit_ByTheSourcesPath(t *testing.T) {
	app := newTestApp(t)
	tab, root := newReviewProject(t, app)

	d, err := app.GetReviewUnit(tab.ID, "fr-FR", "locales/en.json", "greeting")
	require.NoError(t, err)
	assert.Equal(t, "Hello {name}", d.Source)
	assert.Equal(t, "Bonjour {name}", d.Target)
	require.NotNil(t, d.Context)

	require.NoError(t, os.Remove(filepath.Join(root, "locales", "fr-FR.json")))
	d, err = app.GetReviewUnit(tab.ID, "fr-FR", "locales/en.json", "greeting")
	require.NoError(t, err)
	assert.Equal(t, "Hello {name}", d.Source)
	assert.Empty(t, d.Target)
	assert.Empty(t, d.Status)
}

func TestGetReviewUnit_NotFound(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)
	_, err := app.GetReviewUnit(tab.ID, "fr-FR", filepath.Join("locales", "fr-FR.json"), "missing")
	require.Error(t, err)
	_, err = app.GetReviewUnit(tab.ID, "fr-FR", "nope.json", "greeting")
	require.Error(t, err)
	_, err = app.GetReviewUnit("no-tab", "fr-FR", "locales/fr-FR.json", "greeting")
	require.Error(t, err)
}

func TestReviewQueue_MarksFindings(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newReviewProject(t, app)

	queue, err := app.ReviewQueue(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	items := queue.Pending
	require.Len(t, items, 4, "two units × two locales await review")
	assert.Equal(t, []host.ReviewLanguage{
		{Language: "en-US", Pending: 0, Source: true},
		{Language: "de-DE", Pending: 2},
		{Language: "fr-FR", Pending: 2},
	}, queue.Languages, "the summary counts the targets and always offers the source lane")
	counted, err := app.ReviewCounts(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	assert.Equal(t, queue.Languages, counted, "Home counts what Review lists")

	byID := map[string]host.ReviewQueueItem{}
	for _, it := range items {
		byID[it.Locale+":"+it.Key] = it
	}
	de := byID["de-DE:greeting"]
	require.NotNil(t, de.HasFindings, "queue items carry the findings marker")
	assert.True(t, *de.HasFindings, "de-DE greeting dropped its placeholder")
	assert.Equal(t, "en-US", de.SourceLocale, "items carry the project's source locale")
	fr := byID["fr-FR:greeting"]
	require.NotNil(t, fr.HasFindings)
	assert.False(t, *fr.HasFindings, "fr-FR greeting is clean")
	assert.Equal(t, "App", fr.Collection, "items carry their collection")
}

// recordLoopWrite records what a flow records for the translation into locale
// of the document doc: one transition per block, made from the source in
// front of it and stamped with producer.
func recordLoopWrite(t *testing.T, app *App, root, doc string, locale model.LocaleID, producer model.Origin) {
	t.Helper()
	ctx := context.Background()
	eng := app.hostEngine()
	svc, err := eng.ChangeService(ctx, host.ChangeServiceOptions{Project: filepath.Join(root, "project.kapi"), SourceLocale: "en-US"})
	require.NoError(t, err)
	k := model.EditionKey{Locale: locale}
	var transitions []change.Transition
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: doc, Editions: []model.EditionKey{k}}, func(b *model.Block, r change.BlockRead) error {
		ed, ok := b.Edition(k)
		if !ok {
			return nil
		}
		ed.Origin = producer
		b.SetEdition(k, ed)
		transitions = append(transitions, change.Transition{
			Ref: change.Ref{Doc: doc, Block: r.Ref.Block, Edition: k}, Role: change.RoleDerived,
			BeforeRev: model.AbsentRevision, AfterRev: model.EditionRevision(b, k),
			Basis: model.EditionRevision(b, b.EditionKeyOf(b.Authoritative(model.AuthorityPolicy{}))), Block: b,
		})
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, transitions)
	rec, err := eng.EditRecorder(ctx, root)
	require.NoError(t, err)
	_, err = rec.Record(ctx, change.Record{
		Actor: change.Actor{Kind: change.ActorTool, Name: "translate"}, Origin: "flow:translate",
		Docs:        []change.DocResult{{Doc: doc, Home: "file", Written: true}},
		Transitions: transitions,
	})
	require.NoError(t, err)
}

// TestReviewEdit_RecordsAHumanOrigin: the reviewer who rewrites an AI draft
// produced the wording in front of them, and the review model's provenance
// layer is where that is read. The edit is recorded in the block history with
// no decision, so the unit waits in the queue for an explicit approval of the
// text the reviewer typed.
func TestReviewEdit_RecordsAHumanOrigin(t *testing.T) {
	app := newTestApp(t)
	tab, root := newReviewProject(t, app)
	file := filepath.Join("locales", "fr-FR.json")

	// The record a convergence pass leaves for its own output, in the block
	// history: the source it translated, the translation it wrote, and the
	// model that wrote it.
	recordLoopWrite(t, app, root, "locales/en.json", "fr-FR",
		model.Origin{Kind: model.OriginAI, Engine: "claude", Timestamp: "2026-09-01T10:00:00Z"})

	asDrafted, err := app.GetReviewUnit(tab.ID, "fr-FR", file, "greeting")
	require.NoError(t, err)
	require.NotNil(t, asDrafted.Context)
	require.NotNil(t, asDrafted.Context.Provenance.Origin)
	require.Equal(t, model.OriginAI, asDrafted.Context.Provenance.Origin.Kind)

	fr := blockVia(t, app, tab.ID, filepath.ToSlash(file), "greeting")
	res := applyVia(t, app, tab.ID, change.Set{Ops: []change.Op{setText(fr.Ref, fr.Rev, strings.Replace(fr.Text, "Bonjour", "Salut", 1))}})
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	edited, err := app.GetReviewUnit(tab.ID, "fr-FR", file, "greeting")
	require.NoError(t, err)
	require.NotNil(t, edited.Context)
	require.NotNil(t, edited.Context.Provenance.Origin)
	assert.Equal(t, model.OriginHuman, edited.Context.Provenance.Origin.Kind)
	assert.Empty(t, edited.Context.Provenance.Origin.Engine, "the model that drafted it wrote none of this wording")
	assert.NotEmpty(t, edited.Context.Provenance.Origin.Timestamp)

	// Production, with no verdict on it.
	assert.Empty(t, edited.Context.Provenance.ReviewState)
	assert.Empty(t, edited.ReviewState)
	assert.Equal(t, "translated", edited.Status)

	queue, err := app.ReviewQueue(tab.ID, ProjectFilter{Languages: []string{"fr-FR"}})
	require.NoError(t, err)
	pending := false
	for _, it := range queue.Pending {
		if it.Key == "greeting" && it.Locale == "fr-FR" {
			pending = true
		}
	}
	assert.True(t, pending, "a hand edit leaves the unit in the review queue")
}

// The menu-bar Active Filter governs the Checks panel; a Review queue that
// ignored it left two controls that look alike behaving differently, and made
// the page enrich (and run every checker over) thousands of units the user had
// already narrowed away.
func TestReviewQueue_HonoursTheActiveFilter(t *testing.T) {
	app := newAIReviewApp(t, aiprovider.NewMockProvider())
	tab, _ := newReviewProject(t, app)

	whole, err := app.ReviewQueue(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	all := whole.Pending
	require.NotEmpty(t, all)

	locales := map[string]bool{}
	for _, it := range all {
		locales[it.Locale] = true
	}
	require.Greater(t, len(locales), 1, "the fixture needs more than one locale to narrow")

	french, err := app.ReviewQueue(tab.ID, ProjectFilter{Languages: []string{"fr-FR"}})
	require.NoError(t, err)
	only := french.Pending
	require.NotEmpty(t, only)
	for _, it := range only {
		assert.Equal(t, "fr-FR", it.Locale)
	}
	assert.Less(t, len(only), len(all))
	assert.Equal(t, []host.ReviewLanguage{
		{Language: "en-US", Pending: 0, Source: true},
		{Language: "fr-FR", Pending: len(only)},
	}, french.Languages, "target languages are queue-driven, but the source lane stays selectable")
	counted, err := app.ReviewCounts(tab.ID, ProjectFilter{Languages: []string{"fr-FR"}})
	require.NoError(t, err)
	assert.Equal(t, french.Languages, counted, "Home counts under the same filter")

	// A glob is written about the content, so it matches the SOURCE path.
	for _, it := range all {
		assert.Equal(t, "locales/en.json", it.Relative, "an item carries its source-relative path")
	}
	onSource, err := app.ReviewQueue(tab.ID, ProjectFilter{Glob: "locales/en.json"})
	require.NoError(t, err)
	assert.Len(t, onSource.Pending, len(all), "a glob naming the source keeps every item")

	// The same glob written against a TARGET path matches nothing. This is the
	// assertion that distinguishes the two: locales/de-DE.json is a real file in
	// this project, and a queue matching the target path would return its units.
	onTarget, err := app.ReviewQueue(tab.ID, ProjectFilter{Glob: "locales/de-DE.json"})
	require.NoError(t, err)
	assert.Empty(t, onTarget.Pending, "the glob is matched against the source, never the target")
}
