package store

import (
	"slices"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedShipGateProject stores two translatable blocks in one collection and one
// in another, each with a French target, plus a non-translatable block that no
// verdict should ever be asked for.
func seedShipGateProject(t *testing.T, s *PostgresStore) *platstore.Project {
	t.Helper()
	ctx := t.Context()
	p := &platstore.Project{
		Name:                  "ship gate",
		DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages:       []model.LocaleID{model.LocaleFrench},
		Properties:            map[string]string{},
	}
	require.NoError(t, s.CreateProject(ctx, p))
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{
		Name: "a.json", Format: "json", ItemType: "file", CollectionID: "col-a",
	}))
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{
		Name: "b.json", Format: "json", ItemType: "file", CollectionID: "col-b",
	}))

	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", shipGateItemA("traduit")))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "b.json",
		[]*model.Block{shipGateBlock("b4", "four", "traduit four", true)}))
	return p
}

// shipGateItemA is a.json's three blocks, with b1's target under the caller's
// control. Rewriting one block of an item means storing the item's blocks
// again, so the fixture is a function rather than a literal.
func shipGateItemA(b1Target string) []*model.Block {
	return []*model.Block{
		shipGateBlock("b1", "one", b1Target, true),
		shipGateBlock("b2", "two", "traduit two", true),
		shipGateBlock("b3", "three", "", false),
	}
}

// shipGateBlock builds one block whose source_id the store keeps, so a test can
// name the pairs a rollup reports. The store mints its own project-unique block
// ids, so the caller's id survives as source_id and nothing else.
func shipGateBlock(sourceID, text, target string, translatable bool) *model.Block {
	b := &model.Block{ID: sourceID, Translatable: translatable}
	b.SetSourceText(text)
	if translatable {
		b.SetTargetText(model.LocaleFrench, target)
	}
	return b
}

// shipGateNames maps the store's minted block ids to the source ids the
// fixtures name them by, and back, so an assertion reads b1/b2/b4 rather than a
// mint.
func shipGateNames(t *testing.T, s *PostgresStore, projectID string) (names, ids map[string]string) {
	t.Helper()
	blocks, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	names = make(map[string]string, len(blocks))
	ids = make(map[string]string, len(blocks))
	for _, b := range blocks {
		names[b.Block.ID] = b.SourceID
		ids[b.SourceID] = b.Block.ID
	}
	return names, ids
}

func shipGateQuery(projectID, gate string) platstore.ShipGateQuery {
	return platstore.ShipGateQuery{
		ProjectID: projectID, Stream: "main", Gate: gate,
		Locales: []string{string(model.LocaleFrench)},
	}
}

// staleUnder lists every pair a query finds left to judge.
func staleUnder(t *testing.T, s *PostgresStore, q platstore.ShipGateQuery) []platstore.ShipGateStale {
	t.Helper()
	stale, err := s.StaleShipGate(t.Context(), q, platstore.ShipGateRef{}, 1000)
	require.NoError(t, err)
	return stale
}

// rollupOf counts what holds under a query.
func rollupOf(t *testing.T, s *PostgresStore, q platstore.ShipGateQuery) platstore.ShipGateRollup {
	t.Helper()
	got, err := s.ShipGateRollup(t.Context(), q)
	require.NoError(t, err)
	return got
}

// storeVerdicts records a verdict against every stale pair named, which is what
// the dashboard's derivation does once it has judged them, and returns how many
// were recorded. A pair absent from fails passes the checks. One absent from
// terms is recorded compliant, and one absent from voices held to no voice.
func storeVerdicts(t *testing.T, s *PostgresStore, projectID, gate string, stale []platstore.ShipGateStale, fails map[string]bool, terms map[string]platstore.TermCompliance, voices map[string]platstore.VoiceCompliance) int {
	t.Helper()
	verdicts := make([]platstore.ShipGateVerdict, 0, len(stale))
	for _, st := range stale {
		v := platstore.ShipGateVerdict{
			ShipGateRef: st.ShipGateRef, Gate: gate, Basis: st.Basis, Fails: fails[st.BlockID],
			Terms: platstore.TermComplianceCompliant, Voice: platstore.VoiceComplianceNotGoverned,
		}
		if got, ok := terms[st.BlockID]; ok {
			v.Terms = got
		}
		if got, ok := voices[st.BlockID]; ok {
			v.Voice = got
		}
		verdicts = append(verdicts, v)
	}
	n, err := s.PutShipGateVerdicts(t.Context(), projectID, "main", verdicts)
	require.NoError(t, err)
	return n
}

// staleNames lists the stale pairs by the source id their fixture named them
// by, sorted so the assertion does not depend on the mint's ordering.
func staleNames(names map[string]string, stale []platstore.ShipGateStale) []string {
	out := make([]string, 0, len(stale))
	for _, st := range stale {
		out = append(out, names[st.BlockID])
	}
	slices.Sort(out)
	return out
}

// TestShipGateRollup covers the contract the dashboard leans on: every
// translated pair is stale until it has a verdict, a stored verdict is counted
// in its collection's scope, and it stops being counted the moment the content
// or the governance it was computed under moves.
func TestShipGateRollup(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	names, ids := shipGateNames(t, s, p.ID)
	const gate = "gate-1"
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, gate)

	t.Run("every translated pair is stale before anything is stored", func(t *testing.T) {
		got := rollupOf(t, s, q)
		assert.Equal(t, platstore.ShipGateCounts{NotJudged: 2}, got.CountsFor("col-a", fr))
		assert.Equal(t, platstore.ShipGateCounts{NotJudged: 1}, got.CountsFor("col-b", fr))
		assert.Equal(t, 3, got.Pending())
		assert.Equal(t, []string{"b1", "b2", "b4"}, staleNames(names, staleUnder(t, s, q)),
			"the untranslatable block is not a pair the gate judges")
	})

	assert.Equal(t, 3, storeVerdicts(t, s, p.ID, gate, staleUnder(t, s, q), map[string]bool{ids["b2"]: true}, nil, nil))

	t.Run("stored verdicts are counted in their collection", func(t *testing.T) {
		got := rollupOf(t, s, q)
		assert.Empty(t, staleUnder(t, s, q), "nothing has changed, so nothing needs judging")
		assert.Zero(t, got.Pending())
		assert.Equal(t, platstore.ShipGateCounts{Clean: 1, Failing: 1}, got.CountsFor("col-a", fr))
		assert.Equal(t, platstore.ShipGateCounts{Clean: 1}, got.CountsFor("col-b", fr))
	})

	t.Run("a different gate retires every verdict", func(t *testing.T) {
		other := shipGateQuery(p.ID, "gate-2")
		got := rollupOf(t, s, other)
		assert.Equal(t, platstore.ShipGateCounts{NotJudged: 2}, got.CountsFor("col-a", fr))
		assert.Equal(t, []string{"b1", "b2", "b4"}, staleNames(names, staleUnder(t, s, other)))
	})

	t.Run("a rewritten item retires its verdicts and no other item's", func(t *testing.T) {
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", shipGateItemA("réécrit")))
		// Storing an item writes the target rows whose content changed, so
		// b1 is judged again and b2, stored with the target it already held,
		// keeps its verdict.
		assert.Equal(t, []string{"b1"}, staleNames(names, staleUnder(t, s, q)))
		got := rollupOf(t, s, q)
		assert.Equal(t, platstore.ShipGateCounts{Failing: 1, NotJudged: 1}, got.CountsFor("col-a", fr),
			"b1's clean verdict no longer applies, and b2 keeps its failing one")
		assert.Equal(t, 1, got.CountsFor("col-b", fr).Clean, "b.json was not written and keeps its own")
	})
}

// A translation somebody emptied is not translated: the dashboard doesn't count
// it, and the gate has nothing to judge.
func TestAnEmptiedTranslationIsNotTranslated(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	names, _ := shipGateNames(t, s, p.ID)
	q := shipGateQuery(p.ID, "gate-1")
	translated := func() int {
		stats, err := s.GetBlockStats(ctx, p.ID, "main")
		require.NoError(t, err)
		n := 0
		for _, b := range stats {
			n += len(b.TargetLocales)
		}
		return n
	}
	require.Equal(t, 3, translated())

	emptied := shipGateItemA("traduit")
	emptied[0].SetTargetRuns(model.LocaleFrench, []model.Run{})
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", emptied))

	assert.Equal(t, 2, translated())
	assert.Equal(t, []string{"b2", "b4"}, staleNames(names, staleUnder(t, s, q)))
	assert.Equal(t, 2, rollupOf(t, s, q).Pending())
}

// A failing verdict says whether the source's own text is all that is wrong, and
// whether the checks changed under a translation that passed. The mark goes when
// the translation passes, and a violation of the terms never has it.
func TestShipGateRollup_SaysWhyATranslationFails(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	fr := string(model.LocaleFrench)
	// judge stores a verdict for every pair that needs one under the gate, and
	// returns the counts of a.json's two pairs.
	judge := func(gate, checks string, fails bool, terms platstore.TermCompliance) platstore.ShipGateCounts {
		t.Helper()
		q := shipGateQuery(p.ID, gate)
		var verdicts []platstore.ShipGateVerdict
		for _, st := range staleUnder(t, s, q) {
			verdicts = append(verdicts, platstore.ShipGateVerdict{
				ShipGateRef: st.ShipGateRef, Gate: gate, Basis: st.Basis, Checks: checks, Fails: fails, SameText: true, Terms: terms, Voice: platstore.VoiceComplianceNotGoverned,
			})
		}
		_, err := s.PutShipGateVerdicts(t.Context(), p.ID, "main", verdicts)
		require.NoError(t, err)
		return rollupOf(t, s, q).CountsFor("col-a", fr)
	}
	assert.Equal(t, platstore.ShipGateCounts{Clean: 2}, judge("gate-1", "1", false, platstore.TermComplianceCompliant))
	assert.Equal(t, platstore.ShipGateCounts{Failing: 2, SameText: 2}, judge("gate-2", "1", true, platstore.TermComplianceCompliant), "the same checks, after a change of the project's rules")
	assert.Equal(t, platstore.ShipGateCounts{Clean: 2}, judge("gate-3", "1", false, platstore.TermComplianceCompliant))
	assert.Equal(t, platstore.ShipGateCounts{Failing: 2, SameText: 2, FoundByNewChecks: 2}, judge("gate-4", "2", true, platstore.TermComplianceCompliant), "the checks changed")
	assert.Equal(t, platstore.ShipGateCounts{Failing: 2, SameText: 2, FoundByNewChecks: 2}, judge("gate-5", "2", true, platstore.TermComplianceCompliant), "judged again")

	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "a.json", shipGateItemA("réécrit")))
	assert.Equal(t, platstore.ShipGateCounts{Failing: 2, SameText: 2, FoundByNewChecks: 2}, judge("gate-5", "2", true, platstore.TermComplianceCompliant), "b1 has other words and fails as well")
	assert.Equal(t, platstore.ShipGateCounts{Failing: 2, SameText: 2}, judge("gate-6", "2", true, platstore.TermComplianceViolation), "the terms fail them")

	assert.Equal(t, platstore.ShipGateCounts{Clean: 2}, judge("gate-7", "2", false, platstore.TermComplianceCompliant))
	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "a.json", shipGateItemA("traduit encore")))
	assert.Equal(t, platstore.ShipGateCounts{Clean: 1, Failing: 1, SameText: 1}, judge("gate-7", "3", true, platstore.TermComplianceCompliant), "b1 was written since it passed")
}

// A verdict holds the translation's standing against the voice. A clean pair
// below the bar is withheld, and one the voice could not score is not checked.
func TestShipGateRollup_CountsTheVoiceStanding(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	_, ids := shipGateNames(t, s, p.ID)
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, "gate-1")
	storeVerdicts(t, s, p.ID, q.Gate, staleUnder(t, s, q), nil, nil, map[string]platstore.VoiceCompliance{
		ids["b1"]: platstore.VoiceComplianceBelowBar,
		ids["b2"]: platstore.VoiceCompliancePassing,
		ids["b4"]: platstore.VoiceComplianceUnchecked,
	})
	got := rollupOf(t, s, q)
	assert.Equal(t, platstore.ShipGateCounts{Clean: 2, CleanBelowBar: 1}, got.CountsFor("col-a", fr))
	assert.Equal(t, platstore.ShipGateCounts{Clean: 1, NotChecked: 1}, got.CountsFor("col-b", fr))
}

// A standing the present scoring did not judge does not count, and the rest of
// its verdict does: what a language ships as waits for no score.
func TestShipGateRollup_AStandingOfAnotherScoringIsJudgedAgain(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	names, ids := shipGateNames(t, s, p.ID)
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, "gate-1")
	for name, moved := range map[string]string{
		"a row written before the standing was kept": `UPDATE ship_verdicts SET voice='', voice_scoring=0, voice_at=NULL WHERE project_id=$1`,
		"a standing judged by an earlier scoring":    `UPDATE ship_verdicts SET voice_scoring=voice_scoring-1 WHERE project_id=$1`,
		// The upsert of the release before the standing was kept.
		"a verdict an older server wrote over it": `UPDATE ship_verdicts SET fails=fails, updated_at=updated_at + interval '1 second' WHERE project_id=$1`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.db.ExecContext(t.Context(), `DELETE FROM ship_verdicts WHERE project_id=$1`, p.ID)
			require.NoError(t, err)
			judge := func(stale []platstore.ShipGateStale) {
				storeVerdicts(t, s, p.ID, q.Gate, stale, map[string]bool{ids["b2"]: true}, nil,
					map[string]platstore.VoiceCompliance{ids["b1"]: platstore.VoiceComplianceBelowBar})
			}
			judge(staleUnder(t, s, q))
			require.Empty(t, staleUnder(t, s, q))

			_, err = s.db.ExecContext(t.Context(), moved, p.ID)
			require.NoError(t, err)
			got := rollupOf(t, s, q)
			assert.Equal(t, platstore.ShipGateCounts{Clean: 1, Failing: 1, VoicePending: 1, FailingUnscored: 1}, got.CountsFor("col-a", fr))
			assert.Equal(t, 3, got.Pending())
			stale := staleUnder(t, s, q)
			assert.Equal(t, []string{"b1", "b2", "b4"}, staleNames(names, stale), "b2 fails, and the averages wait for its score")

			judge(stale)
			assert.Equal(t, platstore.ShipGateCounts{Clean: 1, Failing: 1, CleanBelowBar: 1}, rollupOf(t, s, q).CountsFor("col-a", fr))
			assert.Empty(t, staleUnder(t, s, q))
		})
	}
}

// A collection held to rules of its own has a gate of its own, and a file that
// moves into it or out of it is judged again.
func TestShipGateRollup_ACollectionWithItsOwnGate(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	names, _ := shipGateNames(t, s, p.ID)
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, "stream-gate")
	q.CollectionGates = map[string]string{"col-b": "own-gate"}
	judge := func() {
		blocks, err := s.ItemCollections(t.Context(), p.ID, "main", []string{"col-b"})
		require.NoError(t, err)
		for _, st := range staleUnder(t, s, q) {
			b, err := s.GetBlock(t.Context(), p.ID, "main", st.BlockID)
			require.NoError(t, err)
			storeVerdicts(t, s, p.ID, q.GateFor(blocks[b.ItemName]), []platstore.ShipGateStale{st}, nil, nil, nil)
		}
	}
	judge()
	assert.Empty(t, staleUnder(t, s, q))
	assert.Equal(t, 1, rollupOf(t, s, q).CountsFor("col-b", fr).Clean)

	// The stream's own rules move, and the collection's content stays judged.
	q.Gate = "stream-gate-2"
	assert.Equal(t, []string{"b1", "b2"}, staleNames(names, staleUnder(t, s, q)))
	judge()

	require.NoError(t, s.StoreItem(t.Context(), p.ID, "main", &platstore.Item{
		Name: "b.json", Format: "json", ItemType: "file", CollectionID: "col-a",
	}))
	assert.Equal(t, []string{"b4"}, staleNames(names, staleUnder(t, s, q)))
}

// The pairs left to judge are read a page at a time, each once.
func TestStaleShipGate_ReadsAPageAtATime(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	names, _ := shipGateNames(t, s, p.ID)
	q := shipGateQuery(p.ID, "gate-1")
	var got []platstore.ShipGateStale
	var after platstore.ShipGateRef
	for {
		page, err := s.StaleShipGate(t.Context(), q, after, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		got = append(got, page...)
		after = page[len(page)-1].ShipGateRef
	}
	assert.Equal(t, []string{"b1", "b2", "b4"}, staleNames(names, got))
}

// The listing reports what makes each pair due, and the revision of the checks
// that made its last verdict.
func TestStaleShipGate_ReportsWhyAPairIsDue(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	names, ids := shipGateNames(t, s, p.ID)
	due := func(gate string) map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, st := range staleUnder(t, s, shipGateQuery(p.ID, gate)) {
			out[names[st.BlockID]] = string(st.Due) + " " + st.LastChecks
		}
		return out
	}
	assert.Equal(t, map[string]string{"b1": "new ", "b2": "new ", "b4": "new "}, due("gate-1"))

	stale := staleUnder(t, s, shipGateQuery(p.ID, "gate-1"))
	verdicts := make([]platstore.ShipGateVerdict, 0, len(stale))
	for _, st := range stale {
		verdicts = append(verdicts, platstore.ShipGateVerdict{ShipGateRef: st.ShipGateRef, Basis: st.Basis, Gate: "gate-1", Checks: "7",
			Terms: platstore.TermComplianceCompliant, Voice: platstore.VoiceComplianceNotGoverned})
	}
	stored, err := s.PutShipGateVerdicts(t.Context(), p.ID, "main", verdicts)
	require.NoError(t, err)
	require.Equal(t, 3, stored)
	assert.Empty(t, due("gate-1"))
	assert.Equal(t, map[string]string{"b1": "rules 7", "b2": "rules 7", "b4": "rules 7"}, due("gate-2"))

	_, err = s.DB().ExecContext(t.Context(), `UPDATE translations SET updated_at = updated_at + interval '1 second' WHERE project_id=$1 AND block_id=$2`, p.ID, ids["b2"])
	require.NoError(t, err)
	_, err = s.DB().ExecContext(t.Context(), `UPDATE ship_verdicts SET voice_at = NULL WHERE project_id=$1 AND block_id=$2`, p.ID, ids["b4"])
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b2": "text 7", "b4": "voice 7"}, due("gate-1"))
	assert.Equal(t, map[string]string{"b1": "rules 7", "b2": "text 7", "b4": "rules 7"}, due("gate-2"),
		"a pair whose text was written since is due for that, whatever the rules are")
}

func TestItemCollections(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	got, err := s.ItemCollections(t.Context(), p.ID, "main", []string{"col-b", "no-such"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b.json": "col-b"}, got)
	got, err = s.ItemCollections(t.Context(), p.ID, "main", nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// TestPutShipGateVerdictsRefusesAMovedBasis asserts the write-side half of the
// bargain: a verdict computed against content that has since changed is not
// recorded at all. Recording it would leave a counter claiming to have judged
// text nothing ever read.
func TestPutShipGateVerdictsRefusesAMovedBasis(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	names, _ := shipGateNames(t, s, p.ID)
	q := shipGateQuery(p.ID, "gate-1")
	stale := staleUnder(t, s, q)
	require.NotEmpty(t, stale)

	// The target moves after the pass read it and before it writes back.
	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "a.json", shipGateItemA("déplacé")))
	assert.Equal(t, 2, storeVerdicts(t, s, p.ID, q.Gate, stale, nil, nil, nil))

	assert.Equal(t, []string{"b1"}, staleNames(names, staleUnder(t, s, q)),
		"the pair whose basis moved keeps no verdict and is judged again; b2 was stored unchanged")
	assert.Equal(t, 1, rollupOf(t, s, q).CountsFor("col-b", string(model.LocaleFrench)).Clean,
		"the pair whose basis held is recorded as normal")
}

// A verdict is computed from the source as well as the translation, and a
// check that compares their codes reads a link: a change to an inline code in
// the source alone, the translation untouched, has the pair judged again.
func TestShipGateRollup_ALinkMovedInTheSourceIsJudgedAgain(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	q := shipGateQuery(p.ID, "gate-codes")
	guide := linkedBlock("b5", "the guide", "/v1/guide")
	guide.SetTargetText(model.LocaleFrench, "Lisez le guide")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "b.json", []*model.Block{guide}))
	names, _ := shipGateNames(t, s, p.ID)
	storeVerdicts(t, s, p.ID, q.Gate, staleUnder(t, s, q), nil, nil, nil)
	require.Empty(t, staleUnder(t, s, q), "every pair holds a verdict")

	// The source's link moves, as a push carries it: source only.
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "b.json",
		[]*model.Block{linkedBlock("b5", "the guide", "/v2/guide")}))
	assert.Equal(t, []string{"b5"}, staleNames(names, staleUnder(t, s, q)), "the pair is judged again against the new link")
}

// TestShipGateRollupCountsUncheckedTerminology asserts the stored terminology
// verdict reaches the counts: a clean pair in a governed locale with no
// terminology verdict is not checked, and a pair no terms govern is not.
func TestShipGateRollupCountsUncheckedTerminology(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	_, ids := shipGateNames(t, s, p.ID)
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, "gate-terms")
	storeVerdicts(t, s, p.ID, q.Gate, staleUnder(t, s, q), nil, map[string]platstore.TermCompliance{
		ids["b1"]: platstore.TermComplianceUnchecked,
		ids["b4"]: platstore.TermComplianceNotGoverned,
	}, nil)

	got := rollupOf(t, s, q)
	assert.Equal(t, platstore.ShipGateCounts{Clean: 2, TermsNotChecked: 1, NotChecked: 1}, got.CountsFor("col-a", fr),
		"b1 is clean with no terminology verdict")
	assert.Equal(t, platstore.ShipGateCounts{Clean: 1}, got.CountsFor("col-b", fr), "terminology that governs nothing owes no verdict")
}

// What the public manifest last said is kept by language, and it goes with its
// stream, as the stream's verdicts do.
func TestShipFeed_KeptByLanguageUntilTheStreamGoes(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	since := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	entries := map[string]platstore.ShipFeedEntry{
		"fr": {State: "translated", TermsNotGoverned: true},
		"de": {State: "established", WaitingSince: since},
	}
	for _, stream := range []string{"main", "feature"} {
		require.NoError(t, s.PutShipFeed(ctx, p.ID, stream, entries))
	}
	require.NoError(t, s.PutShipFeed(ctx, p.ID, "main", map[string]platstore.ShipFeedEntry{"fr": {State: "withheld"}}))
	require.NoError(t, s.PutShipFeed(ctx, p.ID, "main", nil))
	held := func(stream string) map[string]platstore.ShipFeedEntry {
		t.Helper()
		got, err := s.ShipFeed(ctx, p.ID, stream)
		require.NoError(t, err)
		for l, e := range got {
			e.WaitingSince = e.WaitingSince.UTC()
			got[l] = e
		}
		return got
	}
	assert.Equal(t, map[string]platstore.ShipFeedEntry{"fr": {State: "withheld"}, "de": entries["de"]}, held("main"))
	assert.Equal(t, entries, held("feature"))

	require.NoError(t, s.DeleteStream(ctx, p.ID, "feature"))
	assert.Empty(t, held("feature"))
	assert.Len(t, held("main"), 2)
}

// The verdicts of a stream go with it: a stream made later under the same name
// starts with none.
func TestDeleteStream_TakesItsShipVerdicts(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	require.NoError(t, s.StoreItem(ctx, p.ID, "feature", &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "feature", "a.json", shipGateItemA("traduit")))
	q := shipGateQuery(p.ID, "gate-1")
	q.Stream = "feature"
	stale := staleUnder(t, s, q)
	require.NotEmpty(t, stale)
	verdicts := make([]platstore.ShipGateVerdict, 0, len(stale))
	for _, st := range stale {
		verdicts = append(verdicts, platstore.ShipGateVerdict{ShipGateRef: st.ShipGateRef, Gate: q.Gate, Basis: st.Basis})
	}
	_, err := s.PutShipGateVerdicts(ctx, p.ID, "feature", verdicts)
	require.NoError(t, err)
	kept := func() (n int) {
		require.NoError(t, s.db.QueryRowContext(ctx, `SELECT count(*) FROM ship_verdicts WHERE project_id=$1 AND stream='feature'`, p.ID).Scan(&n))
		return n
	}
	require.Equal(t, len(stale), kept())
	require.NoError(t, s.DeleteStream(ctx, p.ID, "feature"))
	assert.Zero(t, kept())
}
