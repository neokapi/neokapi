package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// avoiding is a concept with a word in use and the words to avoid for it.
func avoiding(id, use string, avoid ...string) termtypes.Concept {
	c := concept(id, use, model.TermApproved)
	for _, word := range avoid {
		c.Terms = append(c.Terms, termtypes.Term{Text: word, Locale: "en", Status: model.TermForbidden})
	}
	return c
}

// TestHeldWrites: the writes a venue holds back read as one change for each
// wording and voice, and a rule goes by the word it says to avoid. What was
// recorded after the position asked about, and a wording that was added and
// removed again, are left out.
func TestHeldWrites(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	terms, voices := p.Terms(), p.Voice()
	held := func() (map[string]bool, int64) {
		t.Helper()
		ops, err := ws.Select(ctx, workspace.OpQuery{Project: key})
		require.NoError(t, err)
		ids := map[string]bool{}
		for _, op := range ops {
			ids[op.ID] = true
		}
		head, err := ws.Head(ctx)
		require.NoError(t, err)
		return ids, head
	}
	require.NoError(t, terms.AddConcept(ctx, concept("c-berth", "berth", model.TermApproved)))
	require.NoError(t, terms.AddConcept(ctx, concept("c-quay", "quay", model.TermApproved)))
	require.NoError(t, terms.AddConcept(ctx, avoiding("c-crew", "crew", "hands")))
	require.NoError(t, terms.AddConcept(ctx, avoiding("c-wharf", "wharf", "jetty")))
	house := &profile.VoiceProfile{ID: "v-house", Name: "House"}
	require.NoError(t, voices.CreateProfile(ctx, house))
	earlier, _ := held()

	require.NoError(t, terms.AddConcept(ctx, concept("c-berth", "berth", model.TermForbidden)))
	require.NoError(t, terms.DeleteConcept(ctx, "c-quay"))
	require.NoError(t, terms.AddConcept(ctx, concept("c-pier", "pier", model.TermApproved)))
	require.NoError(t, terms.AddConcept(ctx, concept("c-pier", "pier", model.TermForbidden)))
	require.NoError(t, terms.AddConcept(ctx, concept("c-dock", "dock", model.TermApproved)))
	require.NoError(t, terms.DeleteConcept(ctx, "c-dock"))
	require.NoError(t, terms.AddConcept(ctx, avoiding("c-ship", "ship", "vessel")))
	require.NoError(t, terms.AddConcept(ctx, concept("c-crew", "crew", model.TermApproved)))
	require.NoError(t, terms.AddConcept(ctx, avoiding("c-wharf", "wharf", "jetty", "staith")))
	require.NoError(t, voices.DeleteProfile(ctx, "v-house"))
	ids, head := held()
	require.NoError(t, terms.AddConcept(ctx, concept("c-late", "late", model.TermApproved)))
	all, _ := held()
	for id := range earlier {
		delete(all, id)
		delete(ids, id)
	}
	require.Greater(t, len(all), len(ids))

	got, err := projector.HeldWrites(ctx, ws, key, all, head)
	require.NoError(t, err)
	type change struct {
		log, id, name string
		change        projector.HeldChange
	}
	var changes []change
	for _, w := range got {
		changes = append(changes, change{w.Log, w.ID, w.Name, w.Change})
	}
	assert.Equal(t, []change{
		{projector.KindTerms, "c-berth", "berth", projector.HeldChanged},
		{projector.KindTerms, "c-quay", "quay", projector.HeldRemoved},
		{projector.KindTerms, "c-pier", "pier", projector.HeldAdded},
		{projector.KindTerms, "c-ship", "vessel", projector.HeldAdded},
		{projector.KindTerms, "c-crew", "hands", projector.HeldRemoved},
		{projector.KindTerms, "c-wharf", "staith", projector.HeldAdded},
		{projector.KindVoice, "v-house", "House", projector.HeldRemoved},
	}, changes)
	none, err := projector.HeldWrites(ctx, ws, key, nil, head)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// TestHeldBack: only a verdict received after the position counts, and only
// for an operation that was in force until then and was not put back.
func TestHeldBack(t *testing.T) {
	at := time.Now()
	verdict := func(seq int64, id string, demoted, reinstated []string) workspace.Op {
		op, err := workspace.GateVerdictOf(key, at, demoted, reinstated)
		require.NoError(t, err)
		op.Seq, op.ID = seq, id
		return op
	}
	verdicts := []workspace.Op{
		verdict(3, "v1", []string{"old"}, nil),
		verdict(8, "v2", []string{"old", "rule", "approved"}, nil),
		verdict(9, "v3", nil, []string{"approved"}),
	}
	assert.Equal(t, map[string]bool{"rule": true}, workspace.HeldBack(verdicts, 5))
	assert.Empty(t, workspace.HeldBack(verdicts, 9))
	assert.Empty(t, workspace.HeldBack(nil, 0))
}

// TestHeldBack_LeavesOutWhatLeftReview: an operation that waited for review does
// so no more when a later verdict demotes it without review, whatever the order
// they are read in. One that lapsed after its approval has to be decided again.
func TestHeldBack_LeavesOutWhatLeftReview(t *testing.T) {
	at := time.Now()
	verdict := func(seq int64, id string, v workspace.Verdict) workspace.Op {
		op, err := workspace.GateVerdictOn(key, at, v)
		require.NoError(t, err)
		op.Seq, op.ID = seq, id
		return op
	}
	review := func(ids ...string) workspace.Verdict {
		return workspace.Verdict{Demoted: ids, Review: ids, By: "ann"}
	}
	lapse, err := workspace.GateLapse(key, at, map[string]workspace.Lapse{"lapsed": {By: "ben", Why: workspace.LapseRights}})
	require.NoError(t, err)
	lapse.Seq, lapse.ID = 9, "v5"
	verdicts := []workspace.Op{
		lapse,
		verdict(8, "v4", workspace.Verdict{Reinstated: []string{"lapsed"}, By: "ben"}),
		verdict(7, "v3", review("sent-again")),
		verdict(6, "v2", workspace.Verdict{Demoted: []string{"dropped", "sent-again"}, By: "ben"}),
		verdict(5, "v1", review("dropped", "waits", "sent-again", "lapsed")),
		// kapi's own verdict, on what the server had not judged.
		verdict(4, "v0", workspace.Verdict{Demoted: []string{"dropped", "waits"}}),
	}
	assert.Equal(t, map[string]bool{"waits": true, "sent-again": true, "lapsed": true}, workspace.HeldBack(verdicts, 0))
}
