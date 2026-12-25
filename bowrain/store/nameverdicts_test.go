package store

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// migrateFrom applies the store's migrations again from version on.
func migrateFrom(t *testing.T, s *PostgresStore, version int) {
	t.Helper()
	_, err := s.db.ExecContext(t.Context(), `DELETE FROM store_schema_migrations WHERE version >= $1`, version)
	require.NoError(t, err)
	require.NoError(t, storage.MigratePostgresNS(s.db, "store_schema_migrations", Migrations))
}

// unnamedVerdictOf is a verdict on the Norwegian translation of unit in
// en.json as a push stored it before it named one that names no wording.
func unnamedVerdictOf(unit, review string) venue.UnitDecision {
	status := model.TargetStatusEstablished
	if review == venue.ReviewStateRejected {
		status = model.TargetStatusDraft
	}
	return venue.UnitDecision{
		ItemName: "en.json", Unit: unit, Variant: "nb", Status: string(status), ReviewState: review,
		DecidedBy: "u-reviewer", DecidedAt: "2026-10-10T10:00:00Z", Updated: "2026-10-10T10:00:00Z",
	}
}

// Version 118 gives a verdict without a wording the one it judged, where the
// store shows it, and otherwise nothing.
func TestMigrations_AVerdictNamesTheWordingItJudged(t *testing.T) {
	const first, second = "Hei", "Hallo"
	approved, rejected := venue.ReviewStateApproved, venue.ReviewStateRejected
	source := sourceRevision("Hello")

	// Each case is one text with the translation first and a verdict on it, and
	// what happened to them afterwards.
	type stage struct {
		t    *testing.T
		s    *PostgresStore
		p    *platstore.Project
		unit string
	}
	write := func(st stage, src, target string, status model.TargetStatus) {
		require.NoError(st.t, st.s.StoreBlocksForItem(st.t.Context(), st.p.ID, "main", "en.json",
			[]*model.Block{blockWithTarget(st.unit, src, target, status)}))
	}
	decide := func(st stage, d venue.UnitDecision) {
		_, err := st.s.UpsertUnitDecisions(st.t.Context(), st.p.ID, "main", []venue.UnitDecision{d})
		require.NoError(st.t, err)
	}
	sql := func(st stage, query string, args ...any) {
		_, err := st.s.db.ExecContext(st.t.Context(), query, append([]any{st.p.ID, st.unit}, args...)...)
		require.NoError(st.t, err)
	}
	const ofUnit = `(SELECT id FROM blocks WHERE project_id = $1 AND source_id = $2)`

	cases := []struct {
		name            string
		review          string
		status          model.TargetStatus // of the translation at the verdict
		then            func(stage)
		revision, basis string
	}{
		{name: "an approval that stands", review: approved, status: model.TargetStatusEstablished,
			revision: nbTextRevision(first)},
		{name: "an approval of a wording since replaced", review: approved, status: model.TargetStatusEstablished,
			then:     func(st stage) { write(st, "Hello", second, model.TargetStatusTranslated) },
			revision: nbTextRevision(first)},
		{name: "an approval of a wording since replaced by one that is approved", review: approved, status: model.TargetStatusEstablished,
			then:     func(st stage) { write(st, "Hello", second, model.TargetStatusEstablished) },
			revision: nbTextRevision(first)},
		{name: "an approval the translation never got", review: approved, status: model.TargetStatusTranslated},
		{name: "an approval of the translation of an earlier text", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) { write(st, "Hello again", first, model.TargetStatusEstablished) }},
		{name: "an approval followed by a text that came back", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				write(st, "Hello again", first, model.TargetStatusTranslated)
				write(st, "Hello", first, model.TargetStatusTranslated)
				sql(st, `UPDATE translations SET target_json = jsonb_set(target_json, '{status}', '"established"')
					WHERE project_id = $1 AND block_id = `+ofUnit)
			},
			revision: nbTextRevision(first)},
		{name: "an approval of a wording whose codes changed", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				b := blockWithTarget(st.unit, "Hello", first, model.TargetStatusEstablished)
				b.SetTargetRuns("nb", []model.Run{
					model.PcOpenR(model.PcOpenRun{ID: "1", Type: "bold", Data: "<b>"}), model.TextR(first),
					model.PcCloseR(model.PcCloseRun{ID: "1", Type: "bold", Data: "</b>"}),
				})
				b.SetEditionStatus(model.Variant("nb"), model.Status(model.TargetStatusEstablished))
				require.NoError(st.t, st.s.StoreBlocksForItem(st.t.Context(), st.p.ID, "main", "en.json", []*model.Block{b}))
			}},
		{name: "an approval with a note added after the wording changed", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				write(st, "Hello", second, model.TargetStatusEstablished)
				d := unnamedVerdictOf(st.unit, approved)
				d.Note, d.Updated = "Good", "2026-10-11T10:00:00Z"
				decide(st, d)
			}},
		{name: "an approval with a note added", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				d := unnamedVerdictOf(st.unit, approved)
				d.Note, d.Updated = "Good", "2026-10-11T10:00:00Z"
				decide(st, d)
			},
			revision: nbTextRevision(first)},
		{name: "an approval after a rejection of another wording", review: rejected, status: model.TargetStatusTranslated,
			then: func(st stage) {
				write(st, "Hello", second, model.TargetStatusEstablished)
				d := unnamedVerdictOf(st.unit, approved)
				d.Updated = "2026-10-11T10:00:00Z"
				decide(st, d)
			},
			revision: nbTextRevision(second)},
		{name: "an approval of a translation written before the history", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				sql(st, `DELETE FROM block_history WHERE change_type = 'target_added' AND project_id = $1 AND block_id = `+ofUnit)
			},
			revision: nbTextRevision(first)},
		{name: "an approval no longer in force of a translation written before the history", review: approved, status: model.TargetStatusTranslated,
			then: func(st stage) {
				sql(st, `DELETE FROM block_history WHERE change_type = 'target_added' AND project_id = $1 AND block_id = `+ofUnit)
			}},
		{name: "an approval of a wording the history lost", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				sql(st, `DELETE FROM block_history WHERE change_type = 'target_added' AND project_id = $1 AND block_id = `+ofUnit)
				write(st, "Hello", second, model.TargetStatusEstablished)
			}},
		{name: "an approval that another gave way to", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				sql(st, `INSERT INTO block_history (project_id, stream, block_id, locale, change_type, origin)
					SELECT $1, 'main', `+ofUnit+`, 'nb', 'decision_superseded', 'approved'`)
			}},
		{name: "an approval the history does not have", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				sql(st, `DELETE FROM block_history WHERE change_type = 'decision' AND project_id = $1 AND block_id = `+ofUnit)
			}},
		{name: "an approval of a translation since removed", review: approved, status: model.TargetStatusEstablished,
			then: func(st stage) {
				w, err := st.s.BeginBlockWrite(st.t.Context(), st.p.ID, "main")
				require.NoError(st.t, err)
				held, err := w.Hold(st.t.Context(), "en.json", []string{st.unit})
				require.NoError(st.t, err)
				require.Len(st.t, held, 1)
				require.True(st.t, held[0].Block.RemoveEdition(model.Variant("nb")))
				require.NoError(st.t, w.Store(st.t.Context(), held))
				require.NoError(st.t, w.Commit())
			},
			revision: nbTextRevision(first)},
		{name: "a rejection that stands", review: rejected, status: model.TargetStatusTranslated,
			revision: nbTextRevision(first)},
		{name: "a rejection of a wording since replaced", review: rejected, status: model.TargetStatusTranslated,
			then:     func(st stage) { write(st, "Hello", second, model.TargetStatusTranslated) },
			revision: nbTextRevision(first)},
		{name: "a rejection of a translation with a draft mark", review: rejected, status: model.TargetStatusTranslated,
			then: func(st stage) {
				sql(st, `UPDATE unit_decisions SET draft_basis = $3 WHERE project_id = $1 AND unit = $2`, source)
			}},
		{name: "a rejection that named its text", review: rejected, status: model.TargetStatusTranslated,
			then: func(st stage) {
				sql(st, `UPDATE unit_decisions SET basis = 'r:named' WHERE project_id = $1 AND unit = $2`)
			},
			revision: nbTextRevision(first), basis: "r:named"},
	}

	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	var named, unnamed verdictCount
	for i, c := range cases {
		st := stage{t: t, s: s, p: p, unit: "case-" + string(rune('a'+i))}
		write(st, "Hello", first, c.status)
		decide(st, unnamedVerdictOf(st.unit, c.review))
		if c.then != nil {
			c.then(st)
		}
		// The store of that time gave a rejection no name either when a write
		// replaced its translation (markWritten).
		sql(st, `UPDATE unit_decisions SET revision = '' WHERE project_id = $1 AND unit = $2`)
		// The last verdict counts, which then may have changed.
		v := &unnamedVerdict{review: listDecisions(t, s, p.ID)["en.json|"+st.unit+"|nb"].ReviewState}
		if c.revision != "" {
			named.add(v)
		} else {
			unnamed.add(v)
		}
	}
	require.NotZero(t, unnamed.rejections)
	// A record that decides nothing on a translation, the approval of a source
	// and a verdict that names its wording are none of the migration's.
	untouched := []venue.UnitDecision{
		{ItemName: "en.json", Unit: "case-a", Variant: "de", Note: "Ask Kari", Updated: "2026-10-10T10:00:00Z"},
		{ItemName: "en.json", Unit: "case-a", Variant: "en", Status: string(model.TargetStatusEstablished),
			ReviewState: approved, Basis: source, Updated: "2026-10-10T10:00:00Z"},
		{ItemName: "en.json", Unit: "case-b", Variant: "de", Status: string(model.TargetStatusEstablished),
			ReviewState: approved, Revision: "r:elsewhere", Updated: "2026-10-10T10:00:00Z"},
	}
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", untouched)
	require.NoError(t, err)

	before, position, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", 0)
	require.NoError(t, err)
	times := decisionTimes(t, s, p.ID)
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}})))
	migrateFrom(t, s, 118)

	got := listDecisions(t, s, p.ID)
	for i, c := range cases {
		d := got["en.json|case-"+string(rune('a'+i))+"|nb"]
		assert.Equal(t, c.revision, d.Revision, "the wording of %s", c.name)
		assert.Equal(t, c.basis, d.Basis, "the source of %s", c.name)
	}
	for _, d := range untouched {
		assert.Equal(t, d.Revision, got[d.ItemName+"|"+d.Unit+"|"+d.Variant].Revision, d.Variant)
	}
	assert.Equal(t, times, decisionTimes(t, s, p.ID), "a name is no new decision")
	left := " unnamed_approvals=" + itoa(unnamed.approvals) + " unnamed_rejections=" + itoa(unnamed.rejections) + "\n"
	assert.Equal(t, "level=INFO msg=\"named the wording of stored verdicts\" approvals="+itoa(named.approvals)+
		" rejections="+itoa(named.rejections)+left, log.String())

	// A client that read the ledger before gets each name with the next part.
	since, _, err := s.ListUnitDecisionsSince(ctx, p.ID, "main", position)
	require.NoError(t, err)
	sent := map[string]string{}
	for _, d := range since {
		sent[d.Unit+"|"+d.Variant] = d.Revision
	}
	for _, d := range before {
		k := d.Unit + "|" + d.Variant
		if now := got["en.json|"+k].Revision; now != d.Revision {
			assert.Equal(t, now, sent[k], k)
		}
	}

	log.Reset()
	migrateFrom(t, s, 118)
	assert.Equal(t, got, listDecisions(t, s, p.ID), "a second pass finds no more")
	assert.Contains(t, log.String(), " approvals=0 rejections=0"+left)
}

func itoa(n int) string { return slog.IntValue(n).String() }

// decisionTimes are the times of each decision that a reader orders it by.
func decisionTimes(t *testing.T, s *PostgresStore, projectID string) map[string][3]string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(),
		`SELECT unit, variant, updated, updated_at::text, COALESCE(verdict_at::text, '') FROM unit_decisions WHERE project_id = $1`, projectID)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string][3]string{}
	for rows.Next() {
		var unit, variant string
		var at [3]string
		require.NoError(t, rows.Scan(&unit, &variant, &at[0], &at[1], &at[2]))
		out[unit+"|"+variant] = at
	}
	require.NoError(t, rows.Err())
	return out
}

// storeApprovals stores one approved translation and an unnamed approval of it
// for each unit.
func storeApprovals(t *testing.T, s *PostgresStore, projectID string, units ...string) {
	t.Helper()
	var blocks []*model.Block
	var decisions []venue.UnitDecision
	for _, u := range units {
		blocks = append(blocks, blockWithTarget(u, "Hello", "Hei", model.TargetStatusEstablished))
		decisions = append(decisions, unnamedVerdictOf(u, venue.ReviewStateApproved))
	}
	require.NoError(t, s.StoreBlocksForItem(t.Context(), projectID, "main", "en.json", blocks))
	_, err := s.UpsertUnitDecisions(t.Context(), projectID, "main", decisions)
	require.NoError(t, err)
}

// holdDecision writes to the decision on unit in a transaction it leaves open,
// as a push of a server of the previous release does while it applies.
func holdDecision(t *testing.T, s *PostgresStore, projectID, unit string) (commit func()) {
	t.Helper()
	tx, err := s.db.DB.BeginTx(context.WithoutCancel(t.Context()), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(t.Context(),
		`UPDATE unit_decisions SET draft_basis = 'r:other' WHERE project_id = $1 AND unit = $2`, projectID, unit)
	require.NoError(t, err)
	return func() { require.NoError(t, tx.Commit()) }
}

// A push that holds a row does not hold up the migration, and a row that
// changed under it keeps what the push wrote.
func TestMigrations_NamingVerdictsWaitsForNoPush(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeApprovals(t, s, p.ID, "free", "held", "released")

	holdDecision(t, s, p.ID, "held")
	commit := holdDecision(t, s, p.ID, "released")
	go func() {
		time.Sleep(nameVerdictsPause / 2)
		commit()
	}()
	migrateFrom(t, s, 118)

	got := listDecisions(t, s, p.ID)
	assert.Equal(t, nbTextRevision("Hei"), got["en.json|free|nb"].Revision)
	assert.Empty(t, got["en.json|held|nb"].Revision, "a row a push holds is left")
	assert.Empty(t, got["en.json|released|nb"].Revision, "so is one a push has changed")
}

// A pass that ends early changes nothing, and the next one does all of it.
func TestMigrations_NamingVerdictsStartsAgain(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeApprovals(t, s, p.ID, "free", "held")
	commit := holdDecision(t, s, p.ID, "held")

	_, err := s.db.ExecContext(t.Context(), `DELETE FROM store_schema_migrations WHERE version >= 118`)
	require.NoError(t, err)
	ctx, stop := context.WithTimeout(t.Context(), nameVerdictsPause/2)
	defer stop()
	require.Error(t, storage.MigratePostgresNSContext(ctx, s.db, "store_schema_migrations", Migrations))
	got := listDecisions(t, s, p.ID)
	assert.Empty(t, got["en.json|free|nb"].Revision)

	commit()
	migrateFrom(t, s, 118)
	got = listDecisions(t, s, p.ID)
	assert.Equal(t, nbTextRevision("Hei"), got["en.json|free|nb"].Revision)
	assert.Equal(t, nbTextRevision("Hei"), got["en.json|held|nb"].Revision)
}

// The facts of a review deck go by the time of a decision, which a name does
// not move, so the ones about a rejection are due again. Those about any other
// translation stay.
func TestMigrations_ANamedRejectionIsSortedIntoTheDeckAgain(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	storeApprovals(t, s, p.ID, "approved")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "fr.json",
		[]*model.Block{blockWithTarget("rejected", "Hello", "Hei", model.TargetStatusTranslated)}))
	d := unnamedVerdictOf("rejected", venue.ReviewStateRejected)
	d.ItemName = "fr.json"
	_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{d})
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO review_deck_facts (project_id, stream, block_id, locale, target_updated_at, policy, group_rank, deck_group)
		SELECT project_id, stream, id, 'nb', NOW(), 'now', 0, 'fast' FROM blocks WHERE project_id = $1`, p.ID)
	require.NoError(t, err)

	migrateFrom(t, s, 118)

	policy := map[string]string{}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.source_id, f.policy FROM review_deck_facts f JOIN blocks b ON b.project_id = f.project_id AND b.id = f.block_id
		 WHERE f.project_id = $1`, p.ID)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var unit, under string
		require.NoError(t, rows.Scan(&unit, &under))
		policy[unit] = under
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]string{"approved": "now", "rejected": ""}, policy)
}
