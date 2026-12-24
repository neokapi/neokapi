package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A segment under the server's writer name stored with no pusher before the
// server marked its own objects may be a claim token's forgery, so it is never
// admitted. On start the server rebuilds the rows of such a workspace from
// admitted, judged operations alone: the row only that segment produced is
// dropped and does not come back as established, and the row a person's
// judged push produced stays.
func TestServerSegment_ALegacyUnmarkedSegmentsRowIsDroppedAndAPersonsStays(t *testing.T) {
	s, owner := newTestServer(t)
	cs := withPostgresTerms(t, s)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	key := workspace.ProjectKey("prj_legacyseedlegacyseedlegacys")

	// The owner's own terms, pushed from a checkout: stamped and judged.
	co := openGateCheckout(t, key)
	require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-person", Terms: []termtypes.Term{{Text: "person", Locale: "en", Status: model.TermApproved}}}))
	co.push(t, hs.URL, p.ID, owner)
	require.NoError(t, s.materializeProjectTerms(ctx, p.ID))

	// A row the terms store held, written directly, and the segment that
	// recorded it, stored the way the server stored its own before the mark:
	// under its writer name, with no pusher.
	rows, err := sqlterms.NewPostgresStoreFromDB(cs.DB(), storekeytest.Key(t, "test"))
	require.NoError(t, err)
	legacy := termtypes.Concept{ID: "c-legacy", Terms: []termtypes.Term{{Text: "legacy", Locale: "en", Status: model.TermApproved}}}
	require.NoError(t, rows.AddConcept(ctx, legacy))
	at := time.Now().UTC()
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "seed"}, projector.TermsChange{PutConcepts: []termtypes.Concept{legacy}})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	_, err = cs.DB().ExecContext(ctx,
		`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by) VALUES ($1, $2, $3, '', '')`,
		p.ID, workspace.SegmentName(termslog.Writer, op.ID), data)
	require.NoError(t, err)

	workspaces, err := cs.UntrustedServerWorkspaces(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"test-ws"}, workspaces)

	held := func(id string) bool {
		t.Helper()
		tb, err := s.wsStores.getTerms(ctx, "test")
		require.NoError(t, err)
		_, ok, err := tb.GetConcept(ctx, id)
		require.NoError(t, err)
		return ok
	}
	require.True(t, held("c-legacy"), "the legacy row is there before the reset")

	for range 2 { // a second start changes nothing
		s.resetUnmarkedRows()
		assert.NotContains(t, admittedOps(t, s, p.ID), op.ID, "the legacy segment's write is not admitted")
		assert.False(t, held("c-legacy"), "the row only the legacy segment accounts for is dropped")
		assert.True(t, held("c-person"), "the person's judged terms stay")
	}

	// A later write of the workspace's terms does not bring it back.
	require.NoError(t, s.materializeProjectTerms(ctx, p.ID))
	assert.False(t, held("c-legacy"), "nothing re-records the dropped row")
}

// A seed the server recorded on its own account before it stopped seeding
// rows sits in a segment carrying the server's mark. The mark admits only the
// closed set of system writes, so the seed takes no effect: on start the
// server rebuilds that workspace's rows and the row only the seed accounts
// for is dropped, while a person's judged terms stay. A store refuses to
// write such a segment now; the test stores it the way the server did.
func TestServerSegment_AMarkedSeedIsNoSystemWriteAndItsRowIsDropped(t *testing.T) {
	s, owner := newTestServer(t)
	cs := withPostgresTerms(t, s)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	key := workspace.ProjectKey("prj_markedseedmarkedseedmarkeds")

	co := openGateCheckout(t, key)
	require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-person", Terms: []termtypes.Term{{Text: "person", Locale: "en", Status: model.TermApproved}}}))
	co.push(t, hs.URL, p.ID, owner)
	require.NoError(t, s.materializeProjectTerms(ctx, p.ID))

	rows, err := sqlterms.NewPostgresStoreFromDB(cs.DB(), storekeytest.Key(t, "test"))
	require.NoError(t, err)
	seeded := termtypes.Concept{ID: "c-seeded", Terms: []termtypes.Term{{Text: "seeded", Locale: "en", Status: model.TermApproved}}}
	require.NoError(t, rows.AddConcept(ctx, seeded))
	at := time.Now().UTC()
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "seed"}, projector.TermsChange{PutConcepts: []termtypes.Concept{seeded}})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	name := workspace.SegmentName(termslog.Writer, op.ID)

	err = cs.PutContextObjects(ctx, p.ID, platstore.ServerPusher(), []platstore.ContextObject{{Name: name, Data: data}})
	require.ErrorIs(t, err, platstore.ErrServerObject, "a store refuses the server's mark on a terms write")

	_, err = cs.DB().ExecContext(ctx,
		`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_server) VALUES ($1, $2, $3, '', '', TRUE)`,
		p.ID, name, data)
	require.NoError(t, err)

	workspaces, err := cs.UntrustedServerWorkspaces(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"test-ws"}, workspaces)

	held := func(id string) bool {
		t.Helper()
		tb, err := s.wsStores.getTerms(ctx, "test")
		require.NoError(t, err)
		_, ok, err := tb.GetConcept(ctx, id)
		require.NoError(t, err)
		return ok
	}
	require.True(t, held("c-seeded"), "the seeded row is there before the rebuild")
	s.resetUnmarkedRows()
	assert.NotContains(t, admittedOps(t, s, p.ID), op.ID, "the marked seed is not admitted")
	assert.False(t, held("c-seeded"), "the row only the seed accounts for is dropped")
	assert.True(t, held("c-person"), "the person's judged terms stay")
}
