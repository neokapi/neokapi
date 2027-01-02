package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// largeProject is a project with more French translations than a request judges
// before it answers, and than a pass judges in one page.
func largeProject(t *testing.T) (s *Server, cs *bstore.PostgresStore, proj *platstore.Project, texts int) {
	t.Helper()
	texts = shipJudgeInline + 200
	s, cs, proj = unjudgedProject(t, texts)
	return s, cs, proj, texts
}

// unjudgedProject is a project with a number of French translations that nothing has
// judged.
func unjudgedProject(t *testing.T, texts int) (s *Server, cs *bstore.PostgresStore, proj *platstore.Project) {
	t.Helper()
	s, wsID, _ := newRecheckHarness(t)
	blocks := make([]*model.Block, 0, texts)
	for i := range texts {
		blocks = append(blocks, pendingFrBlock(fmt.Sprintf("b%d", i), fmt.Sprintf("Hello %d", i), fmt.Sprintf("Bonjour %d", i)))
	}
	projID, _ := seedGovernedProject(t, s, wsID, blocks)
	cs = s.ContentStore.(*bstore.PostgresStore)
	proj, err := cs.GetProject(t.Context(), projID)
	require.NoError(t, err)
	return s, cs, proj
}

func verdictsOf(t *testing.T, cs *bstore.PostgresStore, projectID string) (n int) {
	t.Helper()
	require.NoError(t, cs.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM ship_verdicts WHERE project_id=$1`, projectID).Scan(&n))
	return n
}

// A request leaves a large pass to the background and says how much waits. A
// small change it judges itself.
func TestShipStats_ARequestDoesNotWaitForALargePass(t *testing.T) {
	s, cs, proj, texts := largeProject(t)
	s.shipJudge = &shipJudge{s: s, db: cs.DB().DB, kick: make(chan struct{}, 1)}
	french := func() platstore.LocaleTranslationStats {
		t.Helper()
		stats, err := s.shipStats(t.Context(), proj, "main", proj.WorkspaceID)
		require.NoError(t, err)
		return localeByCode(t, stats.LocaleStats, "fr")
	}

	fr := french()
	assert.Equal(t, texts, fr.CheckPendingBlocks)
	assert.Nil(t, fr.ComplianceRate, "there is no rate over what nothing has judged")
	assert.Equal(t, platstore.ShipStatePending, fr.ShipState)
	assert.Zero(t, verdictsOf(t, cs, proj.ID), "the request judged nothing")
	french()
	require.Len(t, s.shipJudge.queue, 1, "one pass is asked for, however often the page is read")

	w, _ := s.shipJudge.next()
	more, err := s.shipJudge.slice(t.Context(), w)
	require.NoError(t, err)
	assert.False(t, more)
	fr = french()
	assert.Zero(t, fr.CheckPendingBlocks)
	assert.Equal(t, texts, fr.NotGovernedBlocks, "judged, with no terms and no voice in force")
	assert.Equal(t, platstore.ShipStateTranslated, fr.ShipState)
	assert.Empty(t, s.shipJudge.queue)

	stored, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", Limit: 1})
	require.NoError(t, err)
	changeTargetText(t, cs, proj.ID, stored[0].Block.ID, "fr", "Salut")
	fr = french()
	assert.Zero(t, fr.CheckPendingBlocks)
	assert.Empty(t, s.shipJudge.queue, "one changed translation needs no pass")
}

// A pass counts the translations it judged, those of the stream, and what made
// each one due. The verdicts of another revision of the checks are counted apart
// from those under other terms or another voice.
func TestShipJudge_CountsWhatMadeTranslationsDue(t *testing.T) {
	s, cs, proj, texts := largeProject(t)
	pass := func() *shipJudgeWork {
		t.Helper()
		w := &shipJudgeWork{shipStream: shipStream{proj.ID, "main"}, locales: []string{"fr"}}
		more, err := (&shipJudge{s: s, db: cs.DB().DB}).slice(t.Context(), w)
		require.NoError(t, err)
		require.False(t, more)
		return w
	}
	exec := func(query string) {
		t.Helper()
		_, err := cs.DB().ExecContext(t.Context(), query, proj.ID)
		require.NoError(t, err)
	}

	w := pass()
	assert.Equal(t, shipJudgeDue{platstore.ShipGateDueNew: texts}, w.why)
	assert.Equal(t, texts, w.stored)
	assert.Equal(t, texts, w.of)
	assert.Equal(t, "new", w.why.most())

	w = pass()
	assert.Empty(t, w.why)
	assert.Equal(t, "none", w.why.most())
	assert.Zero(t, w.of, "a pass that finds nothing to judge counts nothing")

	exec(`UPDATE ship_verdicts SET gate = 'before' WHERE project_id=$1`)
	assert.Equal(t, shipJudgeDue{platstore.ShipGateDueRules: texts}, pass().why)

	exec(`UPDATE ship_verdicts SET gate = 'before', checks = 'before' WHERE project_id=$1`)
	exec(`UPDATE translations SET updated_at = updated_at + interval '1 second'
		WHERE project_id=$1 AND block_id = (SELECT min(block_id) FROM translations WHERE project_id=$1)`)
	w = pass()
	assert.Equal(t, shipJudgeDue{shipGateDueChecks: texts - 1, platstore.ShipGateDueText: 1}, w.why)
	assert.Equal(t, "checks", w.why.most())
}

// refreshCounter counts how often the statistics of the database are refreshed.
type refreshCounter struct {
	*bstore.PostgresStore
	refreshes int
}

func (s *refreshCounter) RefreshStatistics(ctx context.Context, projectID string) error {
	s.refreshes++
	return s.PostgresStore.RefreshStatistics(ctx, projectID)
}

// The first pass over a large project fills the table of verdicts, and the
// database plans the next pages for an empty table until its statistics are
// refreshed. The pass refreshes them once. A later pass over verdicts that are
// there does not.
func TestShipJudge_TheFirstPassRefreshesTheStatisticsOnce(t *testing.T) {
	const texts = shipJudgeRefresh + shipJudgePage + 200
	s, cs, proj := unjudgedProject(t, texts)
	counter := &refreshCounter{PostgresStore: cs}
	s.ContentStore = counter
	pass := func() {
		t.Helper()
		w := &shipJudgeWork{shipStream: shipStream{proj.ID, "main"}, locales: []string{"fr"}}
		for more := true; more; {
			var err error
			more, err = (&shipJudge{s: s, db: cs.DB().DB}).slice(t.Context(), w)
			require.NoError(t, err)
		}
		require.Equal(t, texts, w.stored)
	}

	pass()
	assert.Equal(t, 1, counter.refreshes)
	var rows float64
	require.NoError(t, cs.DB().QueryRowContext(t.Context(),
		`SELECT reltuples FROM pg_class WHERE oid = 'ship_verdicts'::regclass`).Scan(&rows))
	assert.GreaterOrEqual(t, int(rows), shipJudgeRefresh, "the statistics include the verdicts stored so far")

	_, err := cs.DB().ExecContext(t.Context(), `UPDATE ship_verdicts SET gate = 'before' WHERE project_id=$1`, proj.ID)
	require.NoError(t, err)
	pass()
	assert.Equal(t, 1, counter.refreshes)
}

// stoppingStore ends a pass once it has stored a page.
type stoppingStore struct {
	*bstore.PostgresStore
	stop context.CancelFunc
}

func (s *stoppingStore) PutShipGateVerdicts(ctx context.Context, projectID, stream string, verdicts []platstore.ShipGateVerdict) (int, error) {
	defer s.stop()
	return s.PostgresStore.PutShipGateVerdicts(ctx, projectID, stream, verdicts)
}

// A pass that stops keeps what it judged, and the next one judges the rest. A
// server that restarts in the middle starts nothing over.
func TestShipJudge_AStoppedPassGoesOnWhereItWas(t *testing.T) {
	s, cs, proj, texts := largeProject(t)
	ctx, cancel := context.WithCancel(t.Context())
	s.ContentStore = &stoppingStore{PostgresStore: cs, stop: cancel}
	pass := func(ctx context.Context) (*shipJudgeWork, error) {
		j := &shipJudge{s: s, db: cs.DB().DB}
		w := &shipJudgeWork{shipStream: shipStream{proj.ID, "main"}, locales: []string{"fr"}}
		_, err := j.slice(ctx, w)
		return w, err
	}
	_, err := pass(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, shipJudgePage, verdictsOf(t, cs, proj.ID))

	s.ContentStore = cs
	w, err := pass(t.Context())
	require.NoError(t, err)
	assert.Equal(t, texts-shipJudgePage, w.stored)
	assert.Equal(t, texts, verdictsOf(t, cs, proj.ID))
}

// A pass that cannot read the stream judges nothing: which voice the stream
// binds is not known. It leaves the verdicts it finds, and the next read of a
// page asks for the pass again.
func TestShipJudge_WaitsForTheStreamToBeRead(t *testing.T) {
	s, cs, proj, texts := largeProject(t)
	unread := &streamUnread{PostgresStore: cs, unread: true}
	s.ContentStore = unread
	s.shipJudge = &shipJudge{s: s, db: cs.DB().DB, kick: make(chan struct{}, 1)}
	pass := func() (int, error) {
		w := &shipJudgeWork{shipStream: shipStream{proj.ID, "main"}, locales: []string{"fr"}}
		_, err := s.shipJudge.slice(t.Context(), w)
		return w.stored, err
	}
	_, err := pass()
	require.ErrorIs(t, err, errStreamUnread)
	assert.Zero(t, verdictsOf(t, cs, proj.ID))
	rec := failedReadCall(t, s, s.HandleApprovePassing,
		changeCaller{user: "u", perms: platauth.PermAll, ws: proj.WorkspaceID}, proj.ID, http.MethodPost, `{"dry_run":true}`)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body)
	assert.Contains(t, rec.Body.String(), codeStreamLookupFailed, "a page answers as every route does for a stream it could not read")

	unread.unread = false
	_, err = s.shipStats(t.Context(), proj, "main", proj.WorkspaceID)
	require.NoError(t, err)
	require.Len(t, s.shipJudge.queue, 1, "the pass is asked for again")
	stored, err := pass()
	require.NoError(t, err)
	assert.Equal(t, texts, stored)

	unread.unread = true
	_, err = pass()
	require.ErrorIs(t, err, errStreamUnread)
	assert.Equal(t, texts, verdictsOf(t, cs, proj.ID), "what was judged stays")
}

// What a pass finds is on the public manifest without anybody reading a page of
// the project first.
func TestShipJudge_AFinishedPassUpdatesThePublicManifest(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	cs := s.ContentStore.(*bstore.PostgresStore)
	projID, _ := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	proj, err := cs.GetProject(t.Context(), projID)
	require.NoError(t, err)
	proj.Properties[ShipFeedProperty] = "true"
	require.NoError(t, cs.UpdateProject(t.Context(), proj))
	before := map[string]platstore.ShipFeedEntry{"fr": {State: "established"}}
	require.NoError(t, cs.PutShipFeed(t.Context(), proj.ID, "main", before))

	j := &shipJudge{s: s, db: cs.DB().DB}
	_, err = j.slice(t.Context(), &shipJudgeWork{shipStream: shipStream{proj.ID, "main"}, locales: []string{"fr"}})
	require.NoError(t, err)
	entries, err := cs.ShipFeed(t.Context(), proj.ID, "main")
	require.NoError(t, err)
	assert.Equal(t, map[string]platstore.ShipFeedEntry{"fr": {State: "translated", TermsNotGoverned: true}}, entries)
}
