package jobs

import (
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storedBlock is a small helper to build a StoredBlock around a source-only
// model.Block, mirroring what the content store hands the worker.
func storedBlock(id, source string) *venue.StoredBlock {
	b := model.NewBlock(id, source)
	b.SourceLocale = "en"
	return &venue.StoredBlock{Block: b}
}

// seedMemoryEntry adds a single (en→fr) exact pair to the in-memory content memory.
func seedMemoryEntry(t *testing.T, tm memory.Store, source, target string) {
	t.Helper()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{
		ID: "seed-" + source,
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"fr": {{Text: &model.TextRun{Text: target}}},
		},
		HintSrcLang: "en",
	}))
}

// TestRecycleBlocks_FillsFromMemoryAndLeavesRemainder proves the content memory-first split
// (verification (a)): a convergence recycle pass fills the blocks that have an
// exact content-memory match and leaves only the genuinely-new blocks for AI.
func TestRecycleBlocks_FillsFromMemoryAndLeavesRemainder(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()
	// "Hello" has a content-memory match; "Brand new string" does not.
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	blocks := []*venue.StoredBlock{
		storedBlock("b1", "Hello"),
		storedBlock("b2", "Brand new string"),
	}

	res, err := recycleBlocks(ctx, tm, blocks, "en", "fr", nil, nil)
	require.NoError(t, err)

	assert.Equal(t, 1, res.memoryCount, "one block should be filled from content memory")
	require.Len(t, res.filled, 1)
	require.Len(t, res.remainder, 1)

	assert.Equal(t, "b1", res.filled[0].ID)
	assert.Equal(t, "Bonjour", res.filled[0].TargetText("fr"), "Memory fill lands on the target")

	assert.Equal(t, "b2", res.remainder[0].ID, "only the unmatched block goes to AI")
	assert.Empty(t, res.remainder[0].TargetText("fr"))
}

// TestRecycleBlocks_SkipsAlreadyTranslated confirms a block that already carries
// a target is neither recycled nor sent to AI — it's already done.
func TestRecycleBlocks_SkipsAlreadyTranslated(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	done := storedBlock("b1", "Hello")
	done.Block.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Salut"}}}})
	res, err := recycleBlocks(ctx, tm, []*venue.StoredBlock{done}, "en", "fr", nil, nil)
	require.NoError(t, err)
	assert.Zero(t, res.memoryCount)
	assert.Empty(t, res.filled)
	assert.Empty(t, res.remainder, "an already-translated block is excluded from both buckets")
}

// The locale helpers read the translations a block carries, never the edition
// it was read in, and take a locale's own edition before its tone and channel
// variants. Each lookup repeats so that an order-dependent choice shows.
func TestLocaleTargetHelpers(t *testing.T) {
	text := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	b := storedBlock("b1", "Save").Block
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: text("Enregistrer")})
	b.SetEdition(model.EditionKey{Locale: "fr", Tone: "formal"}, model.Edition{Runs: text("Veuillez enregistrer")})
	b.SetEdition(model.EditionKey{Locale: "fr", Channel: "short"}, model.Edition{Runs: text("Enreg.")})
	b.SetEdition(model.EditionKey{Locale: "de", Tone: "formal"}, model.Edition{Runs: text("Speichern Sie")})

	tests := []struct {
		name   string
		locale model.LocaleID
		has    bool
		want   string
	}{
		{"the locale's own edition", "fr", true, "Enregistrer"},
		{"a locale held only as a variant", "de", true, "Speichern Sie"},
		{"the language the block was read in", "en", false, ""},
		{"a locale the block lacks", "nb", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for range 32 {
				assert.Equal(t, tc.has, hasLocaleTarget(b, tc.locale))
				assert.Equal(t, tc.want, model.RunsText(localeTargetRuns(b, tc.locale)))
			}
		})
	}
}

// TestPromoteDecisionsToMemory pins the corpus's one door in: an approval
// promotes its (source, target) pair, a rejection evicts it, and a decision
// blessing a translation the store no longer holds moves nothing in either
// direction. Nil memory and empty source locale are no-ops.
func TestPromoteDecisionsToMemory(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-project"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))

	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, evicted := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Equal(t, 1, promoted)
	assert.Zero(t, evicted)
	count, err := tm.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// Idempotent: the entry ID is content-derived, and a second approval of
	// the pair records its origin on the entry that holds it.
	promoted, _ = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Equal(t, 1, promoted, "re-promotion records the approval on the same row")
	count, err = tm.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// A stale decision (blesses a different translation) moves nothing.
	stale := approval
	stale.Revision = frRevision("Salut")
	promoted, evicted = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{stale})
	assert.Zero(t, promoted)
	assert.Zero(t, evicted)

	// A rejection evicts the pair it condemns.
	rejection := approval
	rejection.ReviewState = "rejected"
	rejection.Status = "draft"
	_, evicted = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{rejection})
	assert.Equal(t, 1, evicted)
	count, err = tm.Count(ctx)
	require.NoError(t, err)
	assert.Zero(t, count, "rejected wording no origin still holds leaves the corpus")

	// Disabled paths are no-ops, never panics.
	p, e := PromoteDecisionsToMemory(ctx, deps.ContentStore, nil, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Zero(t, p+e)
	p, e = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "", []venue.UnitDecision{approval})
	assert.Zero(t, p+e)
}

// TestRecycleBlocks_FillsUnambiguousLeavesAmbiguous pins the fill policy the
// platform inherits from the one framework recycle tool: a clean exact match
// pre-fills, but an ambiguous exact — the same source with two differing stored
// targets — is left for review rather than filled by an arbitrary pick. Filling
// one of two disagreeing targets unattended was exactly the unattributable fill
// the consolidation removes; the block goes to the AI remainder instead.
func TestRecycleBlocks_FillsUnambiguousLeavesAmbiguous(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()

	// b1: a single unambiguous exact match.
	seedMemoryEntry(t, tm, "Hello", "Bonjour")

	// b2: two exact matches with differing targets → demoted and flagged
	// ambiguous, so the tool records both as candidates but fills neither.
	seedMemoryEntry(t, tm, "Goodbye", "Au revoir")
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID: "seed-Goodbye-alt",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Goodbye"}}},
			"fr": {{Text: &model.TextRun{Text: "Adieu"}}},
		},
		HintSrcLang: "en",
	}))

	blocks := []*venue.StoredBlock{
		storedBlock("b1", "Hello"),
		storedBlock("b2", "Goodbye"),
	}

	// minScore 0 → the default fuzzy floor.
	res, err := recycleBlocks(ctx, tm, blocks, "en", "fr", nil, nil)
	require.NoError(t, err)

	require.Len(t, res.filled, 1, "the unambiguous exact match fills")
	assert.Equal(t, "b1", res.filled[0].ID)
	assert.Equal(t, "Bonjour", res.filled[0].TargetText("fr"))

	require.Len(t, res.remainder, 1, "the ambiguous exact is left for review, not filled by an arbitrary pick")
	assert.Equal(t, "b2", res.remainder[0].ID)
	assert.Empty(t, res.remainder[0].TargetText("fr"))
}

// promotionMemory is the workspace content memory the promotion writes in
// production: the Bowrain PostgreSQL store, on a database of its own.
func promotionMemory(t *testing.T) *bmemory.PostgresStore {
	t.Helper()
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-promote"))
	require.NoError(t, err)
	return tm
}

// Two projects that approve the same pair share its entry, and the entry names
// the first and its text. Each reads the pair as its own text's earlier version,
// under the rules it approved it by, and a project that holds the same key and
// approved nothing reads none. German is approved last, and French still finds
// its own.
func TestPromotionGivesEachProjectItsEarlierVersion(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)
	text := map[string]string{"fr": "Bonjour", "de": "Hallo"}
	units := map[string]string{"docs": "greeting", "app": "welcome", "site": "greeting"}
	for _, project := range []string{"docs", "app"} {
		b := model.NewBlock(units[project], "Hello")
		b.SetTargetText("fr", text["fr"])
		b.SetTargetText("de", text["de"])
		require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: project, Name: project}))
		require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, project, "main", "en.json", []*model.Block{b}))
		for _, language := range []string{"fr", "de"} {
			promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, project, "main", "en", []venue.UnitDecision{{
				ItemName: "en.json", Unit: units[project], Variant: language,
				ReviewState: "approved", Status: "established",
				Revision: store.VariantRevision(language, []model.Run{model.TextR(text[language])}), Basis: srcRevision("Hello"),
				DecidedBy: "reviewer@example.com", GoverningFingerprint: "fp-" + project,
			}})
			require.Equal(t, 1, promoted)
		}
	}
	count, err := tm.Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "one entry for each pair")
	for language, want := range text {
		ask := func(project string) []memory.Version {
			got, err := tm.Versions(ctx, memory.VersionQuery{Unit: units[project], Project: project, Locale: model.LocaleID(language), Limit: 1}, "")
			require.NoError(t, err)
			return got
		}
		for _, project := range []string{"docs", "app"} {
			require.Len(t, ask(project), 1, "%s %s", project, language)
			assert.Equal(t, want, ask(project)[0].Entry.VariantText(model.LocaleID(language)))
		}
		assert.Equal(t, "fp-docs", ask("docs")[0].ContextFingerprint, "from its own approval")
		assert.Equal(t, "fp-app", ask("app")[0].ContextFingerprint, "from its own approval")
		assert.Empty(t, ask("site"))
	}
}

// pairText is one text that says the pair: "Hello", translated "Bonjour".
type pairText struct{ project, unit string }

// The texts that say the same pair. Two projects each have a unit of their own
// for it, as a rule. They share the unit where they hold the same file. And one
// project can say it twice.
var (
	ownUnits = map[string]pairText{"docs": {"docs", "greeting"}, "app": {"app", "welcome"}}
	oneUnit  = map[string]pairText{"docs": {"docs", "greeting"}, "app": {"app", "greeting"}}
	twice    = map[string]pairText{"docs": {"docs", "greeting"}, "app": {"docs", "welcome"}}
)

// sharedPair is a memory in which several texts say one pair, and what is
// decided about each. A text has a file and a collection of its own.
type sharedPair struct {
	t     *testing.T
	deps  *WorkerDeps
	tm    *bmemory.PostgresStore
	texts map[string]pairText
}

func newSharedPair(t *testing.T, tm *bmemory.PostgresStore, texts map[string]pairText) *sharedPair {
	t.Helper()
	p := &sharedPair{t, newTestWorkerDeps(t), tm, texts}
	cs := p.deps.ContentStore
	for name, text := range texts {
		if held, _ := cs.GetProject(t.Context(), text.project); held == nil {
			require.NoError(t, cs.CreateProject(t.Context(), &store.Project{ID: text.project, Name: text.project}))
		}
		at := p.collection(name)
		require.NoError(t, cs.CreateCollection(t.Context(), at))
		require.NoError(t, cs.StoreItem(t.Context(), text.project, "main", &store.Item{
			Name: name + ".json", Format: "json", ItemType: "file", CollectionID: at.ID,
		}))
		b := model.NewBlock(text.unit, "Hello")
		b.SetTargetText("fr", "Bonjour")
		require.NoError(t, cs.StoreBlocksForItem(t.Context(), text.project, "main", name+".json", []*model.Block{b}))
	}
	return p
}

// collection is where the text of that name stands.
func (p *sharedPair) collection(name string) *store.Collection {
	return &store.Collection{ProjectID: p.texts[name].project, Name: name + " texts", Kind: store.CollectionUploaded, ItemLabel: "file", Stream: "main"}
}

func (p *sharedPair) decide(name, verdict string) (promoted, evicted int) {
	text := p.texts[name]
	return PromoteDecisionsToMemory(p.t.Context(), p.deps.ContentStore, p.tm, text.project, "main", "en", []venue.UnitDecision{{
		ItemName: name + ".json", Unit: text.unit, Variant: "fr", ReviewState: verdict,
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com", GoverningFingerprint: "fp-" + name,
	}})
}

// held is the rules each text's own version of the pair stands under, for the
// texts that have one. From where the text stands asks as a draft does.
func (p *sharedPair) held(fromWhereItStands bool) map[string]string {
	p.t.Helper()
	out := map[string]string{}
	for name, text := range p.texts {
		q := memory.VersionQuery{Unit: text.unit, Project: text.project, Locale: "fr"}
		if fromWhereItStands {
			q.Point = CollectionPoint(p.collection(name))
		}
		got, err := p.tm.Versions(p.t.Context(), q, "")
		require.NoError(p.t, err)
		if len(got) > 0 {
			assert.Equal(p.t, "Bonjour", got[0].Entry.VariantText("fr"))
			out[name] = got[0].ContextFingerprint
		}
	}
	return out
}

// Texts that say the same pair share its entry, and a rejection takes back the
// approval of the text it is given on. The entry goes with the last one. An
// approval given again, as every push sends it, is still one approval.
func TestRejectionWithdrawsOnlyTheTextsOwnApproval(t *testing.T) {
	type step struct {
		text, verdict string
		evicted       int
		held          map[string]string
	}
	docs, app := map[string]string{"docs": "fp-docs"}, map[string]string{"app": "fp-app"}
	both := map[string]string{"docs": "fp-docs", "app": "fp-app"}
	for name, texts := range map[string]map[string]pairText{
		"two projects": ownUnits, "two projects with the same file": oneUnit, "one project that says it twice": twice,
	} {
		for first, steps := range map[string][]step{
			"the text that came second": {{"app", "rejected", 0, docs}, {"docs", "rejected", 1, map[string]string{}}},
			"the text the entry names": {
				{"docs", "rejected", 0, app}, {"docs", "approved", 0, both},
				{"app", "rejected", 0, docs}, {"docs", "rejected", 1, map[string]string{}},
			},
		} {
			t.Run(name+"/"+first, func(t *testing.T) {
				pair := newSharedPair(t, promotionMemory(t), texts)
				for _, text := range []string{"docs", "app", "docs", "app"} {
					promoted, _ := pair.decide(text, "approved")
					require.Equal(t, 1, promoted)
				}
				entries, err := pair.tm.Entries(t.Context())
				require.NoError(t, err)
				require.Len(t, entries, 1)
				var approved []string
				for _, o := range entries[0].Origins {
					approved = append(approved, o.ProjectID+" "+o.Unit)
				}
				assert.Equal(t, []string{texts["docs"].project + " " + texts["docs"].unit, texts["app"].project + " " + texts["app"].unit},
					approved, "one approval for each text, by name")
				assert.Equal(t, both, pair.held(true))
				for i, s := range steps {
					_, evicted := pair.decide(s.text, s.verdict)
					assert.Equal(t, s.evicted, evicted, "step %d: %s %s", i, s.text, s.verdict)
					assert.Equal(t, s.held, pair.held(true), "step %d: %s %s", i, s.text, s.verdict)
				}
				count, err := pair.tm.Count(t.Context())
				require.NoError(t, err)
				assert.Zero(t, count, "nothing holds the pair any more")
			})
		}
	}
}

// A database the version before wrote, with approvals that name neither the
// project nor the text. It kept one approval for each unit, whoever gave it, so
// projects that share the unit have one between them. The review history says
// whose an approval is where its person and time are there. Where only one
// project can have given it, it is that project's. Where either of two can have,
// it is neither's and no draft is steered by it, and it holds the pair until
// both have rejected it.
func TestRejectionOfAnApprovalFromAnEarlierVersion(t *testing.T) {
	type step struct {
		text    string
		evicted int
		held    map[string]string
	}
	type approval struct{ text, person, at, rules string }
	none, docs, app := map[string]string{}, map[string]string{"docs": ""}, map[string]string{"app": "fp-ben"}
	const at, earlier = "2026-12-20T10:00:00.5Z", "2026-12-19T10:00:00Z"
	ana, ben := approval{"docs", "ana", earlier, "fp-ana"}, approval{"app", "ben", at, "fp-ben"}
	each := map[string]string{"docs": "fp-ana", "app": "fp-ben"}
	for name, tc := range map[string]struct {
		texts   map[string]pairText
		given   []approval
		history []approval
		held    map[string]string
		steps   []step
	}{
		"two projects, the second rejects": {
			ownUnits, []approval{ana, ben}, []approval{ana, ben}, each,
			[]step{{"app", 0, map[string]string{"docs": "fp-ana"}}, {"docs", 1, none}},
		},
		"two projects, the first rejects": {
			ownUnits, []approval{ana, ben}, []approval{ana, ben}, each,
			[]step{{"docs", 0, app}, {"app", 1, none}},
		},
		"two projects, before there was a history": {
			ownUnits, []approval{ben, ana}, nil, map[string]string{"docs": "fp-ben"},
			[]step{{"app", 0, docs}, {"docs", 1, none}},
		},
		"one project that says it twice": {
			twice, []approval{ana, ben}, []approval{ana, ben}, each,
			[]step{{"docs", 0, app}, {"app", 1, none}},
		},
		"one unit, the history names its project": {
			oneUnit, []approval{ben}, []approval{ana, ben}, map[string]string{"docs": "", "app": "fp-ben"},
			[]step{{"docs", 0, app}, {"app", 1, none}},
		},
		"one unit, the one it names rejects first": {
			oneUnit, []approval{ben}, []approval{ana, ben}, map[string]string{"docs": "", "app": "fp-ben"},
			[]step{{"app", 0, docs}, {"docs", 1, none}},
		},
		"one unit, only one project can have given it": {
			oneUnit, []approval{ben}, nil, map[string]string{"docs": "fp-ben"}, []step{{"docs", 1, none}},
		},
		"one unit, either of two can have given it": {
			oneUnit, []approval{ben}, []approval{{"app", "ben", earlier, ""}}, map[string]string{"docs": "", "app": ""},
			[]step{{"app", 0, docs}, {"docs", 1, none}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, db := t.Context(), pgtest.NewTestDB(t)
			// The test database holds the current schema. The memory's part of it
			// is made again as the version before left it.
			for _, table := range []string{"tm_schema_migrations", "tm_entries", "tm_variants", "tm_entry_entities",
				"tm_entry_entity_values", "tm_entry_origins", "tm_import_sessions", "memory_entry_decisions"} {
				_, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table+" CASCADE")
				require.NoError(t, err)
			}
			before := bmemory.Migrations[:slices.IndexFunc(bmemory.Migrations, func(m storage.Migration) bool { return m.Version == 16 })]
			require.Equal(t, 15, before[len(before)-1].Version, "the version before the columns")
			require.NoError(t, storage.MigratePostgresNS(db, "tm_schema_migrations", before))
			source, target := []model.Run{model.TextR("Hello")}, []model.Run{model.TextR("Bonjour")}
			id, hash := memoryEntryID("en", "fr", source, target), memory.PairHash("en", "fr", source, target)
			exec := func(query string, args ...any) {
				t.Helper()
				_, err := db.ExecContext(ctx, query, args...)
				require.NoError(t, err)
			}
			exec(`INSERT INTO tm_entries (workspace_id, id, project_id, unit, hint_src_lang, revision, created_at, updated_at)
				VALUES ('ws-promote', $1, 'docs', 'greeting', 'en', 'r1', $2, $2)`, id, earlier)
			for locale, text := range map[string]string{"en": "Hello", "fr": "Bonjour"} {
				exec(`INSERT INTO tm_variants (workspace_id, entry_id, locale, coded, plain, struct_key, general_key)
					VALUES ('ws-promote', $1, $2, $3, $4, $4, $4)`, id, locale, `[{"text":"`+text+`"}]`, strings.ToLower(text))
			}
			for i, a := range tc.given {
				exec(`INSERT INTO tm_entry_origins (workspace_id, entry_id, ordinal, source, key, reference, added_at, added_by, context_fp)
					VALUES ('ws-promote', $1, $2, 'approval', $3, $4, $5, $6, $7)`, id, i, tc.texts[a.text].unit+"|fr", a.at, a.at, a.person, a.rules)
			}
			for _, a := range tc.history {
				text := tc.texts[a.text]
				exec(`INSERT INTO memory_entry_decisions (workspace_id, entry_id, locale, unit, action, decided_by, decided_at, project_id, pair_hash)
					VALUES ('ws-promote', $1, 'fr', $2, 'approved', $3, $4, $5, $6)`, id, text.unit, a.person, a.at, text.project, hash)
			}

			tm, err := bmemory.NewPostgresStoreFromDB(db, storekeytest.Key(t, "ws-promote"))
			require.NoError(t, err)
			pair := newSharedPair(t, tm, tc.texts)
			assert.Equal(t, tc.held, pair.held(false))
			for i, s := range tc.steps {
				_, evicted := pair.decide(s.text, "rejected")
				assert.Equal(t, s.evicted, evicted, "step %d: %s", i, s.text)
				assert.Equal(t, s.held, pair.held(false), "step %d: %s", i, s.text)
			}
			count, err := tm.Count(ctx)
			require.NoError(t, err)
			assert.Zero(t, count, "nothing holds the pair any more")
		})
	}
}

// TestPromotionKeepsAPersonsEdit is the first of the two ways the promotion
// lost a person's work. It keys an entry by its (source, target) pair, and a
// person's edit of the entry kept the key while changing the target. The next
// promotion of the same approval (every push replays the decisions) wrote the
// approved pair back over the edit.
func TestPromotionKeepsAPersonsEdit(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-edit"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))
	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	require.Equal(t, 1, promoted)
	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	// A person changes the target of the promoted entry, as the editor's
	// content-memory page writes it.
	edited := entries[0]
	edited.Variants["fr"] = []model.Run{{Text: &model.TextRun{Text: "Salut"}}}
	require.NoError(t, tm.Add(ctx, edited))

	_, _ = PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})

	kept, ok, err := tm.GetEntry(ctx, edited.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Salut", kept.VariantText("fr"), "a promotion never writes over a person's edit")
}

// An approval of a pair is recorded only on an entry that still holds the
// pair: an entry under the pair's id whose text a person changed is theirs,
// and it neither takes the approval's text nor carries the approval as if it
// had approved that text.
func TestPromotionDoesNotClaimAnEntryWhoseTextChanged(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)

	projectID := "promote-claim"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Promote"}))
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	hello := []model.Run{{Text: &model.TextRun{Text: "Hello"}}}
	bonjour := []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}
	entryID := memoryEntryID("en", "fr", hello, bonjour)
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID:          entryID,
		Variants:    map[model.LocaleID][]model.Run{"en": hello, "fr": {{Text: &model.TextRun{Text: "Salut"}}}},
		HintSrcLang: "en",
		Origins:     []memory.Origin{{Source: bmemory.OriginPerson, Key: "alice"}},
	}))

	approval := venue.UnitDecision{
		ItemName: "en.json", Unit: "greeting", Variant: "fr",
		ReviewState: "approved", Status: "established",
		Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "reviewer@example.com",
	}
	promoted, _ := PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", []venue.UnitDecision{approval})
	assert.Zero(t, promoted)

	got, ok, err := tm.GetEntry(ctx, entryID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Salut", got.VariantText("fr"))
	for _, o := range got.Origins {
		assert.NotEqual(t, promotionOrigin, o.Source, "the approval is not recorded on text it did not approve")
	}
}

// Two editions of one language with the same wording share a memory pair,
// and each approval holds its own origin on it: rejecting one edition leaves
// the other's approval in the corpus. An origin written before origins named
// their edition is the language's own edition's.
func TestPromotionKeepsEachEditionsApproval(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	tm := promotionMemory(t)
	projectID := "promote-editions"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Editions"}))

	bonjour := []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}
	toned := model.EditionKey{Locale: "fr", Tone: "x"}
	b := model.NewBlock("greeting", "Hello")
	b.SetEdition(model.Variant("fr"), model.Edition{Runs: bonjour})
	b.SetEdition(toned, model.Edition{Runs: bonjour})
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{b}))

	decide := func(variant, state string) venue.UnitDecision {
		return venue.UnitDecision{
			ItemName: "en.json", Unit: "greeting", Variant: variant, ReviewState: state,
			Revision: store.VariantRevision(variant, bonjour), Basis: srcRevision("Hello"),
			DecidedBy: "reviewer@example.com",
		}
	}
	apply := func(ds ...venue.UnitDecision) {
		PromoteDecisionsToMemory(ctx, deps.ContentStore, tm, projectID, "main", "en", ds)
	}
	count := func() int {
		n, err := tm.Count(ctx)
		require.NoError(t, err)
		return n
	}

	apply(decide("fr", "approved"), decide("fr;tone=x", "approved"))
	require.Equal(t, 1, count(), "one pair, approved under both editions")
	apply(decide("fr;tone=x", "rejected"))
	assert.Equal(t, 1, count(), "rejecting the toned edition leaves the fr approval")
	apply(decide("fr", "rejected"))
	assert.Zero(t, count(), "and rejecting fr too leaves no approval")

	// An origin keyed by the unit alone belongs to the language's own edition.
	apply(decide("fr;tone=x", "approved"))
	_, err := promote(ctx, tm, memory.Entry{
		ID:          memoryEntryID("en", "fr", []model.Run{model.TextR("Hello")}, bonjour),
		Variants:    map[model.LocaleID][]model.Run{"en": {model.TextR("Hello")}, "fr": bonjour},
		HintSrcLang: "en",
		Origins:     []memory.Origin{{Source: promotionOrigin, Key: "greeting", AddedBy: "reviewer@example.com"}},
	})
	require.NoError(t, err)
	apply(decide("fr;tone=x", "rejected"))
	assert.Equal(t, 1, count(), "the unit-only origin is the fr edition's, and stays")
	apply(decide("fr", "rejected"))
	assert.Zero(t, count(), "rejecting fr removes it")
}
