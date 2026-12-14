package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// An item whose drafts keep coming back unusable needs a person after
// MaxDraftAttempts drafts: later runs queue no job for it, send it to no
// model, and park with needs_person over the rest of the stream, which they
// translate. A change to the item's source returns it to the runs.
func TestNeedsPerson_DraftsThatKeepFailingLeaveTheItemToAPerson(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("needs-person")
	theOutageFake.blank("Alpha")

	var last *bstore.ConvergenceRun
	for range bstore.MaxDraftAttempts + 1 {
		last = h.await(h.start(h.s, p).ID)
		if last.StallReason == StallNeedsPerson {
			break
		}
	}
	require.Equal(t, bstore.ConvergenceRunParked, last.State)
	require.Equal(t, StallNeedsPerson, last.StallReason, "the item's drafts kept failing")
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"), "the rest of the stream is translated")
	assert.Zero(t, h.frenchTargets(p, "Alpha"))

	scope, err := h.runs.ReadDraftScope(ctx, p, "main", "a.json", "fr")
	require.NoError(t, err)
	assert.Equal(t, bstore.WorkNeedsPerson, scope.State)
	assert.Equal(t, bstore.MaxDraftAttempts, scope.Attempts)

	// Another run leaves the item alone.
	before := theOutageFake.callsWith("Alpha")
	again := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, again.State)
	assert.Equal(t, StallNeedsPerson, again.StallReason)
	assert.Equal(t, before, theOutageFake.callsWith("Alpha"), "no model saw the item again")

	// Its source changes, and the runs draft it again.
	theOutageFake.blank("")
	h.s.convergence.markWork(ctx, p, "main", bstore.WorkMark{Item: "a.json", Kind: bstore.WorkDraft, Source: true})
	done := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, done.State)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	left, err := h.runs.NeedsPerson(ctx, p, "main")
	require.NoError(t, err)
	assert.Empty(t, left)
}

// An item that needs a person and that a person has since translated owes no
// draft: the next derive resolves it, and the run converges.
func TestNeedsPerson_APersonsTranslationResolvesIt(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("resolved")

	// The stream converges, then a.json is recorded as needing a person.
	require.Equal(t, bstore.ConvergenceRunConverged, h.await(h.start(h.s, p).ID).State)
	for range bstore.MaxDraftAttempts {
		_, err := h.runs.RecordDraftAttempt(ctx, p, "main", "a.json", "fr", 0, true)
		require.NoError(t, err)
	}
	left, err := h.runs.NeedsPerson(ctx, p, "main")
	require.NoError(t, err)
	require.Equal(t, map[string]map[string]bool{"fr": {"a.json": true}}, left)

	run := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, run.State, "a.json owes no draft")
	left, err = h.runs.NeedsPerson(ctx, p, "main")
	require.NoError(t, err)
	assert.Empty(t, left)
}
