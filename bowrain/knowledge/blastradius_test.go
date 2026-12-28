package knowledge

import (
	"context"
	"slices"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/terms"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/venue"
)

// ---------------------------------------------------------------------------
// Test doubles
// ---------------------------------------------------------------------------

// fakeBlockSource is an in-memory BlockSource (and CollectionResolver) for the
// engine tests. Blocks are keyed by project+stream; items map to collections so
// the per-collection grouping can be exercised.
type fakeBlockSource struct {
	projects []*store.Project
	streams  map[string][]*store.Stream      // projectID → streams (excludes implicit "main")
	blocks   map[string][]*venue.StoredBlock // projectID|stream → blocks
	items    map[string]*store.Item          // projectID|stream|itemName → item
	cols     map[string]*store.Collection    // projectID|collectionID → collection

	// itemLookups counts GetItem calls, so a test can pin that collection
	// resolution costs one lookup per item rather than one per block.
	itemLookups int
}

func newFakeBlockSource() *fakeBlockSource {
	return &fakeBlockSource{
		streams: map[string][]*store.Stream{},
		blocks:  map[string][]*venue.StoredBlock{},
		items:   map[string]*store.Item{},
		cols:    map[string]*store.Collection{},
	}
}

func (f *fakeBlockSource) addProject(p *store.Project) { f.projects = append(f.projects, p) }

func (f *fakeBlockSource) addBlocks(projectID, stream string, blocks ...*venue.StoredBlock) {
	key := projectID + "|" + stream
	for _, b := range blocks {
		b.ProjectID = projectID
	}
	f.blocks[key] = append(f.blocks[key], blocks...)
}

func (f *fakeBlockSource) addStream(projectID, name string) {
	f.streams[projectID] = append(f.streams[projectID], &store.Stream{ProjectID: projectID, Name: name})
}

func (f *fakeBlockSource) addItem(projectID, stream, itemName, collectionID string) {
	f.items[projectID+"|"+stream+"|"+itemName] = &store.Item{
		ProjectID: projectID, Name: itemName, CollectionID: collectionID,
	}
}

func (f *fakeBlockSource) addCollection(projectID, id, name string) {
	f.cols[projectID+"|"+id] = &store.Collection{ProjectID: projectID, ID: id, Name: name}
}

func (f *fakeBlockSource) ListWorkspaceProjects(_ context.Context, workspaceID string) ([]*store.Project, error) {
	var out []*store.Project
	for _, p := range f.projects {
		if p.WorkspaceID == workspaceID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeBlockSource) ListStreams(_ context.Context, projectID string, _ bool) ([]*store.Stream, error) {
	return f.streams[projectID], nil
}

func (f *fakeBlockSource) GetBlocks(_ context.Context, q store.BlockQuery) ([]*venue.StoredBlock, error) {
	stream := q.Stream
	if stream == "" {
		stream = "main"
	}
	return f.blocks[q.ProjectID+"|"+stream], nil
}

func (f *fakeBlockSource) GetItem(_ context.Context, projectID, stream, itemName string) (*store.Item, error) {
	f.itemLookups++
	return f.items[projectID+"|"+stream+"|"+itemName], nil
}

func (f *fakeBlockSource) GetCollection(_ context.Context, projectID, collectionID string) (*store.Collection, error) {
	return f.cols[projectID+"|"+collectionID], nil
}

// srcBlock builds a translatable StoredBlock with a single source TextRun.
// synergyBan is a change-set op that forbids "synergy" in English and German.
func synergyBan(t *testing.T) ChangeSetOp {
	return mustOp(t, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("synergy",
		term("synergy", "en-US", model.TermForbidden),
		term("synergy", "de-DE", model.TermForbidden),
	)})
}

func srcBlock(id, itemName string, locale model.LocaleID, text string) *venue.StoredBlock {
	b := &model.Block{ID: id, Translatable: true, SourceLocale: locale}
	b.SetSourceText(text)
	return &venue.StoredBlock{Block: b, ItemName: itemName}
}

// ---------------------------------------------------------------------------
// EvaluateChangeSet
// ---------------------------------------------------------------------------

func TestEvaluateChangeSet_TermStatusForbiddenFlagsBlocks(t *testing.T) {
	ctx := context.Background()

	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, concept("c1", term("foobar", "en-US", model.TermAdmitted))))

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Docs", WorkspaceID: "ws"})
	bs.addBlocks("proj1", "main",
		srcBlock("b1", "guide.md", "en-US", "Please use foobar here"),
		srcBlock("b2", "guide.md", "en-US", "Nothing to see"),
	)

	e := NewEngine(bs, tb, nil)
	ops := []ChangeSetOp{
		mustOp(t, 0, OpTermStatus, TermStatusPayload{ConceptID: "c1", Locale: "en-US", Text: "foobar", From: model.TermAdmitted, To: model.TermForbidden}),
	}

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 2, imp.TotalBlocks)
	assert.Equal(t, 1, imp.AffectedBlocks)
	assert.Equal(t, 1, imp.NewViolations)
	assert.Equal(t, 0, imp.Resolved)
	require.Len(t, imp.Samples, 1)
	assert.Equal(t, "b1", imp.Samples[0].BlockID)
	assert.Equal(t, passage.At("guide.md", "b1", model.EditionKey{}), imp.Samples[0].Place,
		"the source is read as the edition without a language")
}

// TestEvaluateChangeSet_SampleNamesItsTranslation: a sentence that a
// translation raised is read in that translation.
// The terms of a block are looked for as a check looks for them: a word beside
// a line break is found, in the original and in a translation.
func TestBlockText_ALineBreakIsBetweenTheWords(t *testing.T) {
	br := model.PhR(model.PlaceholderRun{ID: "1", Type: "struct:break", Data: "<br>"})
	b := &model.Block{ID: "b1"}
	b.SetSourceRuns([]model.Run{model.TextR("One"), br, model.TextR("synergy")})
	b.SetTargetRuns("de-DE", []model.Run{model.TextR("Eine"), br, model.TextR("Synergie")})
	sb, p := &venue.StoredBlock{Block: b}, &store.Project{DefaultSourceLanguage: "en-US"}
	assert.Equal(t, "One\nsynergy", blockText(sb, p, "en-US"))
	assert.Equal(t, "Eine\nSynergie", blockText(sb, p, "de-DE"))
	b.SourceLocale = "en-US"
	assert.Equal(t, "One\nsynergy", blockText(sb, nil, "en-US"))
	assert.Empty(t, blockText(sb, nil, "fr-FR"))
}

func TestEvaluateChangeSet_SampleNamesItsTranslation(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), concept("c1", term("dings", "de-DE", model.TermAdmitted))))

	b := srcBlock("b1", "guide.md", "", "Please use it here")
	b.SourceID = "u-1"
	b.SetTargetText("de-DE", "Bitte dings hier nutzen")
	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Docs", WorkspaceID: "ws", DefaultSourceLanguage: "en-US"})
	bs.addBlocks("proj1", "main", b)

	imp, err := NewEngine(bs, tb, nil).EvaluateChangeSet(t.Context(), "ws", ChangeSet{}, []ChangeSetOp{
		mustOp(t, 0, OpTermStatus, TermStatusPayload{ConceptID: "c1", Locale: "de-DE", Text: "dings", From: model.TermAdmitted, To: model.TermForbidden}),
	}, EvalOptions{Locales: []model.LocaleID{"en-US", "de-DE"}})
	require.NoError(t, err)
	require.Len(t, imp.Samples, 1)
	assert.Equal(t, passage.At("guide.md", "u-1", model.Variant("de-DE")), imp.Samples[0].Place)
}

func TestEvaluateChangeSet_RelationGuidanceChangeAffectsWithoutViolation(t *testing.T) {
	ctx := context.Background()

	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, concept("old", term("kaputt", "en-US", model.TermDeprecated))))
	require.NoError(t, tb.AddConcept(ctx, concept("new", term("fixed", "en-US", model.TermPreferred))))

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Docs", WorkspaceID: "ws"})
	bs.addBlocks("proj1", "main", srcBlock("b1", "g.md", "en-US", "the kaputt thing"))

	e := NewEngine(bs, tb, nil)
	ops := []ChangeSetOp{
		mustOp(t, 0, OpRelationAdd, RelationAddPayload{Relation: termtypes.ConceptRelation{
			ID: "r1", SourceID: "old", TargetID: "new", RelationType: graph.LabelUseInstead,
		}}),
	}

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 1, imp.AffectedBlocks, "USE_INSTEAD guidance change affects the block")
	assert.Equal(t, 0, imp.NewViolations)
	assert.Equal(t, 0, imp.Resolved)
}

func TestEvaluateChangeSet_GroupingAndWordSums(t *testing.T) {
	ctx := context.Background()

	bs := newFakeBlockSource()
	// Project 1: en-US, two collections.
	bs.addProject(&store.Project{ID: "p1", Name: "Marketing", WorkspaceID: "ws"})
	bs.addCollection("p1", "col-a", "Landing")
	bs.addCollection("p1", "col-b", "Blog")
	bs.addItem("p1", "main", "a.json", "col-a")
	bs.addItem("p1", "main", "b.json", "col-b")
	bs.addBlocks("p1", "main",
		srcBlock("a1", "a.json", "en-US", "pure synergy here now"), // 4 words, affected
		srcBlock("b1", "b.json", "en-US", "more synergy today"),    // 3 words, affected
		srcBlock("b2", "b.json", "en-US", "clean copy"),            // clean
	)
	// Project 2: de-DE, one collection.
	bs.addProject(&store.Project{ID: "p2", Name: "Site DE", WorkspaceID: "ws"})
	bs.addCollection("p2", "col-c", "Home DE")
	bs.addItem("p2", "main", "c.json", "col-c")
	bs.addBlocks("p2", "main",
		srcBlock("c1", "c.json", "de-DE", "wir lieben synergy hier"), // 4 words, affected
	)
	// A project in another workspace must be ignored.
	bs.addProject(&store.Project{ID: "other", Name: "Other", WorkspaceID: "ws2"})
	bs.addBlocks("other", "main", srcBlock("o1", "o.json", "en-US", "synergy synergy"))

	e := NewEngine(bs, terms.NewInMemoryStore(), nil)
	ops := []ChangeSetOp{
		synergyBan(t),
	}

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 4, imp.TotalBlocks, "the ws2 project is excluded")
	assert.Equal(t, 3, imp.AffectedBlocks)
	assert.Equal(t, 3, imp.NewViolations)
	assert.Equal(t, 4+3+4, imp.Words)

	require.Len(t, imp.Projects, 2)

	p1 := findProject(imp.Projects, "p1")
	require.NotNil(t, p1)
	assert.Equal(t, 2, p1.AffectedBlocks)
	require.Len(t, p1.Collections, 2)
	colA := findCollection(p1.Collections, "col-a")
	colB := findCollection(p1.Collections, "col-b")
	require.NotNil(t, colA)
	require.NotNil(t, colB)
	assert.Equal(t, "Landing", colA.CollectionName)
	assert.Equal(t, 4, colA.Words)
	assert.Equal(t, 3, colB.Words)
	require.Len(t, colA.Locales, 1)
	assert.Equal(t, model.LocaleID("en-US"), colA.Locales[0].Locale)

	p2 := findProject(imp.Projects, "p2")
	require.NotNil(t, p2)
	require.Len(t, p2.Collections, 1)
	require.Len(t, p2.Collections[0].Locales, 1)
	assert.Equal(t, model.LocaleID("de-DE"), p2.Collections[0].Locales[0].Locale)
}

func TestEvaluateChangeSet_EmptyChangeSetZeroImpact(t *testing.T) {
	ctx := context.Background()

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Site", WorkspaceID: "ws"})
	bs.addBlocks("proj1", "main", srcBlock("b1", "home.json", "en-US", "Embrace synergy"))

	e := NewEngine(bs, terms.NewInMemoryStore(), nil)

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, nil, EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 1, imp.TotalBlocks)
	assert.Equal(t, 0, imp.AffectedBlocks)
	assert.Equal(t, 0, imp.NewViolations)
	assert.Equal(t, 0, imp.Resolved)
	assert.Equal(t, 0, imp.Words)
	assert.NotNil(t, imp.Projects)
	assert.Empty(t, imp.Projects)
	assert.NotNil(t, imp.Samples)
	assert.Empty(t, imp.Samples)
}

func TestEvaluateChangeSet_SampleCap(t *testing.T) {
	ctx := context.Background()

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Site", WorkspaceID: "ws"})
	var blocks []*venue.StoredBlock
	for i := range 10 {
		blocks = append(blocks, srcBlock("b"+string(rune('0'+i)), "home.json", "en-US", "synergy everywhere"))
	}
	bs.addBlocks("proj1", "main", blocks...)

	e := NewEngine(bs, terms.NewInMemoryStore(), nil)
	ops := []ChangeSetOp{
		synergyBan(t),
	}

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{MaxSamples: 3})
	require.NoError(t, err)

	assert.Equal(t, 10, imp.AffectedBlocks)
	assert.Len(t, imp.Samples, 3, "samples are capped by MaxSamples")
}

func TestEvaluateChangeSet_PilotStream(t *testing.T) {
	ctx := context.Background()

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "proj1", Name: "Site", WorkspaceID: "ws"})
	bs.addStream("proj1", "pilot/rebrand")
	bs.addBlocks("proj1", "main", srcBlock("m1", "home.json", "en-US", "main synergy copy"))
	bs.addBlocks("proj1", "pilot/rebrand", srcBlock("p1b", "home.json", "en-US", "pilot synergy copy"))

	e := NewEngine(bs, terms.NewInMemoryStore(), nil)
	ops := []ChangeSetOp{
		synergyBan(t),
	}

	// Without pilot streams, only "main" is walked.
	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, imp.TotalBlocks)

	// With the pilot stream included, both are walked.
	imp, err = e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{
		PilotStreams: map[string][]string{"proj1": {"pilot/rebrand"}},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, imp.TotalBlocks)
	assert.Equal(t, 2, imp.AffectedBlocks)

	streams := map[string]bool{}
	for _, s := range imp.Samples {
		streams[s.Stream] = true
	}
	assert.True(t, streams["main"])
	assert.True(t, streams["pilot/rebrand"])
}

// ---------------------------------------------------------------------------
// ConceptUsage
// ---------------------------------------------------------------------------

func TestConceptUsage(t *testing.T) {
	ctx := context.Background()

	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, concept("c1",
		term("widget", "en-US", model.TermPreferred),
		term("Widget", "de-DE", model.TermPreferred),
	)))

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "p1", Name: "Docs", WorkspaceID: "ws"})
	bs.addCollection("p1", "col-a", "Guide")
	bs.addItem("p1", "main", "a.md", "col-a")
	bs.addBlocks("p1", "main",
		srcBlock("a1", "a.md", "en-US", "the widget and another widget"), // 2 occurrences
		srcBlock("a2", "a.md", "en-US", "nothing here"),                  // none
	)
	bs.addProject(&store.Project{ID: "p2", Name: "Docs DE", WorkspaceID: "ws"})
	bs.addBlocks("p2", "main", srcBlock("b1", "b.md", "de-DE", "ein Widget hier")) // 1 occurrence

	e := NewEngine(bs, tb, nil)
	usage, err := e.ConceptUsage(ctx, "ws", "c1", EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, "c1", usage.ConceptID)
	assert.Equal(t, 3, usage.TotalBlocks)
	assert.Equal(t, 2, usage.Blocks, "two (block, locale) rows contain the concept")
	assert.Equal(t, 3, usage.Occurrences)
	require.Len(t, usage.Projects, 2)

	p1 := findProjectUsage(usage.Projects, "p1")
	require.NotNil(t, p1)
	assert.Equal(t, 2, p1.Occurrences)
	require.Len(t, p1.Collections, 1)
	assert.Equal(t, "Guide", p1.Collections[0].CollectionName)

	require.Len(t, usage.Samples, 2)
}

// A term of a language is counted in the texts of its regions, where a check
// applies it too. A term that the region records as well counts once.
func TestImpact_ATermOfTheLanguageBeneath(t *testing.T) {
	ctx := t.Context()
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, concept("cart",
		term("panier", "fr", model.TermPreferred),
		term("chariot", "fr", model.TermAdmitted),
		term("chariot", "fr-BE", model.TermAdmitted),
	)))
	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "p1", Name: "Shop", WorkspaceID: "ws"})
	bs.addBlocks("p1", "main",
		srcBlock("ca", "a.md", "fr-CA", "Votre chariot est vide"),
		srcBlock("be", "a.md", "fr-BE", "Votre chariot est vide"),
		srcBlock("de", "a.md", "de", "Der chariot ist leer"),
	)
	e := NewEngine(bs, tb, nil)

	usage, err := e.ConceptUsage(ctx, "ws", "cart", EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, usage.Blocks)
	assert.Equal(t, 2, usage.Occurrences)

	ops := []ChangeSetOp{mustOp(t, 0, OpTermStatus, TermStatusPayload{ConceptID: "cart", Locale: "fr", Text: "chariot", From: model.TermAdmitted, To: model.TermForbidden})}
	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, ops, EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, imp.NewViolations, "fr-BE keeps its own rule")
	trial, err := e.TrialFindings(ctx, "ws", ChangeSet{ID: "cs"}, ops, "p1", "main", EvalOptions{})
	require.NoError(t, err)
	require.Len(t, trial.Raised, 1)
	assert.Equal(t, "ca", trial.Raised[0].BlockID)
}

func TestConceptUsage_MissingConcept(t *testing.T) {
	ctx := context.Background()

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "p1", Name: "Docs", WorkspaceID: "ws"})
	bs.addBlocks("p1", "main", srcBlock("a1", "a.md", "en-US", "the widget here"))

	e := NewEngine(bs, terms.NewInMemoryStore(), nil)
	usage, err := e.ConceptUsage(ctx, "ws", "ghost", EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 1, usage.TotalBlocks)
	assert.Equal(t, 0, usage.Blocks)
	assert.Empty(t, usage.Projects)
	assert.NotNil(t, usage.Samples)
	assert.Empty(t, usage.Samples)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func findProject(ps []ProjectImpact, id string) *ProjectImpact {
	for i := range ps {
		if ps[i].ProjectID == id {
			return &ps[i]
		}
	}
	return nil
}

func findCollection(cs []CollectionImpact, id string) *CollectionImpact {
	for i := range cs {
		if cs[i].CollectionID == id {
			return &cs[i]
		}
	}
	return nil
}

func findProjectUsage(ps []ProjectUsage, id string) *ProjectUsage {
	for i := range ps {
		if ps[i].ProjectID == id {
			return &ps[i]
		}
	}
	return nil
}

// A block read back from the content store carries its source runs but no
// source locale — the project owns the language, and the store keeps no column
// for it. Every such block must still be scanned in the project's own language,
// or the walk answers "nothing is affected" for a workspace full of content.
func TestEvaluateChangeSet_StoredBlockWithNoSourceLocale(t *testing.T) {
	ctx := context.Background()

	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, concept("c1", term("utilise", "en", model.TermAdmitted))))

	// Exactly what GetBlocks returns: source runs, no SourceLocale, no targets.
	stored := &venue.StoredBlock{Block: &model.Block{ID: "b1", Translatable: true}, ItemName: "pricing.json"}
	stored.SetSourceText("You can utilise the API here")

	bs := newFakeBlockSource()
	bs.addProject(&store.Project{
		ID: "proj1", Name: "Pricing", WorkspaceID: "ws", DefaultSourceLanguage: "en",
	})
	bs.addBlocks("proj1", "main", stored)

	e := NewEngine(bs, tb, nil)
	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, []ChangeSetOp{
		mustOp(t, 0, OpTermStatus, TermStatusPayload{
			ConceptID: "c1", Locale: "en", Text: "utilise",
			From: model.TermAdmitted, To: model.TermForbidden,
		}),
	}, EvalOptions{})
	require.NoError(t, err)

	assert.Equal(t, 1, imp.TotalBlocks, "the block is scanned in the project's language")
	assert.Equal(t, 1, imp.AffectedBlocks)
	assert.Equal(t, 1, imp.NewViolations)
	require.NotNil(t, imp.Reach)
	assert.Equal(t, 1, imp.Reach.Annotate.Blocks)
}

// TestEvaluateChangeSet_VisibleLimitsTheWalk: a project Visible reports false
// for is not walked, so none of its blocks are counted or sampled.
func TestEvaluateChangeSet_VisibleLimitsTheWalk(t *testing.T) {
	ctx := context.Background()
	bs := newFakeBlockSource()
	bs.addProject(&store.Project{ID: "open", Name: "Open", WorkspaceID: "ws"})
	bs.addProject(&store.Project{ID: "closed", Name: "Closed", WorkspaceID: "ws"})
	bs.addBlocks("open", "main", srcBlock("b1", "a.md", "en-US", "synergy here"))
	bs.addBlocks("closed", "main", srcBlock("b2", "a.md", "en-US", "synergy there"))
	e := NewEngine(bs, terms.NewInMemoryStore(), nil)

	imp, err := e.EvaluateChangeSet(ctx, "ws", ChangeSet{}, []ChangeSetOp{synergyBan(t)}, EvalOptions{
		Visible: func(id string) bool { return id == "open" },
	})
	require.NoError(t, err)
	assert.Equal(t, 1, imp.TotalBlocks)
	require.Len(t, imp.Samples, 1)
	assert.Equal(t, "b1", imp.Samples[0].BlockID)
	for _, p := range imp.Projects {
		assert.Equal(t, "open", p.ProjectID)
	}
}

// TestEvaluateChangeSet_ShowsTheProjectsAChangeReaches: a pushed rule applies
// in the project it was pushed from, and a term limited to a project is not
// compared with another project's texts.
func TestEvaluateChangeSet_ShowsTheProjectsAChangeReaches(t *testing.T) {
	limited := concept("held", term("legacy", "en-US", model.TermForbidden))
	termscope.Limit(&limited, "a", "b")
	wide := concept("wide", term("widget", "en-US", model.TermForbidden))
	remove := func(id string) ChangeSetOp { return mustOp(t, 0, OpConceptDelete, ConceptDeletePayload{ConceptID: id}) }
	allow := mustOp(t, 0, OpTermStatus, TermStatusPayload{
		ConceptID: "held", Locale: "en-US", Text: "legacy", From: model.TermForbidden, To: model.TermAdmitted,
	})
	pushed := ChangeSet{Origin: PushOrigin("a", "author", "")}
	for _, tc := range []struct {
		name string
		cs   ChangeSet
		op   ChangeSetOp
		in   []string
	}{
		{"a pushed rule", pushed, synergyBan(t), []string{"a"}},
		{"a rule for the whole workspace", ChangeSet{}, synergyBan(t), []string{"a", "b", "c"}},
		{"a pushed removal", pushed, remove("held"), []string{"a"}},
		{"a removal on the web", ChangeSet{}, remove("held"), []string{"a", "b"}},
		{"a pushed removal of a workspace term", pushed, remove("wide"), []string{"a", "b", "c"}},
		{"a pushed edit of a shared term", pushed, allow, []string{"a", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tb := terms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), limited))
			require.NoError(t, tb.AddConcept(t.Context(), wide))
			bs := newFakeBlockSource()
			for _, id := range []string{"a", "b", "c"} {
				bs.addProject(&store.Project{ID: id, Name: id, WorkspaceID: "ws"})
				bs.addStream(id, "trial")
				block := srcBlock("block-"+id, "guide.md", "en-US", "The synergy of a legacy widget")
				bs.addBlocks(id, "main", block)
				bs.addBlocks(id, "trial", block)
			}
			e := NewEngine(bs, tb, nil)

			impact, err := e.EvaluateChangeSet(t.Context(), "ws", tc.cs, []ChangeSetOp{tc.op}, EvalOptions{})
			require.NoError(t, err)
			var in []string
			for _, p := range impact.Projects {
				in = append(in, p.ProjectID)
			}
			assert.ElementsMatch(t, tc.in, in)

			for _, id := range []string{"a", "b", "c"} {
				report, err := e.TrialFindings(t.Context(), "ws", tc.cs, []ChangeSetOp{tc.op}, id, "trial", EvalOptions{})
				require.NoError(t, err)
				assert.Equal(t, slices.Contains(tc.in, id), report.ChangedBlocks > 0, "the trial in project %s", id)
			}
		})
	}
}
