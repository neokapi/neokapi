package jobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// ruleObserved and ruleKept are an assistant's suggestion of a term rule, and
// a person's keep of it, as a checkout records them.
var (
	ruleAt       = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ruleObserved = workspace.Op{
		ID: "000000000000000000000022", Project: "prj_parts", Kind: "context.observe", At: ruleAt,
		Payload: []byte(`{"actor":{"kind":"agent","name":"claude","session":"s1"},"subject":{"kind":"term","term":{"term":"cart","replacement":"basket"}}}`),
	}
	ruleKept = workspace.Op{
		ID: "000000000000000000000023", Project: "prj_parts", Kind: "context.keep", At: ruleAt,
		Payload: []byte(`{"actor":{"kind":"person"},"target":"000000000000000000000022"}`),
	}
	// ruleDropped is the same person's later drop of it.
	ruleDropped = workspace.Op{
		ID: "000000000000000000000024", Project: "prj_parts", Kind: "context.drop", At: ruleAt.Add(time.Minute),
		Payload: []byte(`{"actor":{"kind":"person"},"target":"000000000000000000000022"}`),
	}
)

// ledgerParts is a push's ledger part that carries ops in one segment.
func ledgerParts(t *testing.T, ops ...workspace.Op) map[string]any {
	t.Helper()
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	return map[string]any{
		"context_objects":    []apiclient.ContextObjectWire{{Name: workspace.SegmentName("w1", ops[0].ID), Data: data}},
		"context_operations": len(ops),
		"actor_name":         "Bo",
	}
}

// contextEvents are the context changes published on bus.
func contextEvents(bus *recordingBus) []platev.Event {
	return eventsOf(bus, platev.EventContextRecorded)
}

func eventsOf(bus *recordingBus, typ platev.EventType) []platev.Event {
	var out []platev.Event
	for _, ev := range bus.published() {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// A push tells the feed what admission decided, so a keep that waits for
// review is proposed and not kept. It is the same whatever the pusher may do:
// one who may not manage terms leaves a suggestion, and a manager's change to
// a governed rule waits for another member.
func TestPushParts_TheFeedIsToldWhatAdmissionDecided(t *testing.T) {
	for _, tc := range []struct {
		name    string
		granted platauth.Permission
	}{
		{"translator", platauth.PermViewContent | platauth.PermTranslate},
		{"manager", platauth.PermAll},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnvGranting(t, tc.granted)
			bus := &recordingBus{}
			e.deps.EventBus = bus

			first := ledgerParts(t, ruleObserved)
			first["context_key"] = "prj_parts"
			require.NoError(t, e.push(t, "job-observe", first))
			// The keep acts on an operation only the project's log holds.
			require.NoError(t, e.push(t, "job-keep", ledgerParts(t, ruleKept)))

			events := contextEvents(bus)
			require.Len(t, events, 2)
			for _, ev := range events {
				assert.Equal(t, "user-1", ev.Actor)
				assert.Equal(t, partsWorkspace, ev.WorkspaceID)
				assert.Equal(t, partsSlug, ev.Data["workspace_slug"])
				assert.Equal(t, "push", ev.Data["source"])
			}
			assert.Equal(t, platev.ContextCounts{
				platev.ContextItemTermRule: {platev.ContextOpAdd: 1},
				platev.ContextItemBinding:  {platev.ContextOpAdd: 1},
			}, platev.ParseContextChange(events[0].Data).Counts)
			assert.Equal(t, "agent", events[0].Data["actor_kind"])
			assert.Equal(t, "claude", events[0].Data["actor_name"], "the agent has its own name")

			kept := platev.ParseContextChange(events[1].Data)
			assert.Equal(t, platev.ContextCounts{
				platev.ContextItemTermRule: {platev.ContextOpPropose: 1},
			}, kept.Counts)
			assert.Equal(t, ruleObserved.ID, kept.ItemID, "the event names the rule, not the operation on it")
			assert.Equal(t, []platev.ContextSample{{
				Kind: platev.ContextItemTermRule, Operation: platev.ContextOpPropose, Term: "cart", Replacement: "basket",
			}}, kept.Samples)
			assert.Equal(t, "person", events[1].Data["actor_kind"])
			assert.Equal(t, "Bo", events[1].Data["actor_name"], "a person has the name of the member who pushed")
		})
	}
}

// A push job redelivered after its transaction committed admits nothing again,
// and publishes the change the first run made.
func TestPushParts_ARedeliveredJobTellsTheFeedTheSame(t *testing.T) {
	e := newPartsEnv(t)
	bus := &recordingBus{}
	e.deps.EventBus = bus
	real := e.deps.JobStore
	e.deps.JobStore = &failCompletionOnce{JobStore: real}

	parts := ledgerParts(t, ruleObserved, ruleKept)
	parts["context_key"] = "prj_parts"
	require.ErrorContains(t, e.push(t, "job-again", parts), "mark sync push job completed")
	require.Empty(t, contextEvents(bus), "the first run ended before it published")

	require.NoError(t, real.UpdateJobStatus(t.Context(), "job-again", StatusQueued, ""))
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), e.deps, "job-again"))
	events := contextEvents(bus)
	require.Len(t, events, 1)
	assert.Equal(t, platev.ContextCounts{
		platev.ContextItemTermRule: {platev.ContextOpAdd: 1, platev.ContextOpPropose: 1},
		platev.ContextItemBinding:  {platev.ContextOpAdd: 1},
	}, platev.ParseContextChange(events[0].Data).Counts)
	assert.Equal(t, "claude", events[0].Data["actor_name"], "an agent's operation beside a person's makes the push the agent's")
}

// An answer that takes a change out of review tells the server, which holds the
// change-sets. A job that is redelivered after it committed tells it too, and a
// push without such an answer does not.
func TestPushParts_AnAnswerThatSettlesAChangeIsPublished(t *testing.T) {
	for _, redelivered := range []bool{false, true} {
		t.Run(map[bool]string{false: "first run", true: "redelivered"}[redelivered], func(t *testing.T) {
			e := newPartsEnv(t)
			bus := &recordingBus{}
			e.deps.EventBus = bus
			first := ledgerParts(t, ruleObserved, ruleKept)
			first["context_key"] = "prj_parts"
			require.NoError(t, e.push(t, "job-keep", first))
			require.Empty(t, eventsOf(bus, platev.EventContextAnswered), "the keep waits")

			drop := ledgerParts(t, ruleDropped)
			if redelivered {
				real := e.deps.JobStore
				e.deps.JobStore = &failCompletionOnce{JobStore: real}
				require.ErrorContains(t, e.push(t, "job-drop", drop), "mark sync push job completed")
				require.Empty(t, eventsOf(bus, platev.EventContextAnswered), "the first run ended before it published")
				require.NoError(t, real.UpdateJobStatus(t.Context(), "job-drop", StatusQueued, ""))
				require.NoError(t, ProcessSyncPushJobForTest(t.Context(), e.deps, "job-drop"))
			} else {
				require.NoError(t, e.push(t, "job-drop", drop))
			}
			events := eventsOf(bus, platev.EventContextAnswered)
			require.Len(t, events, 1)
			assert.Equal(t, partsProject, events[0].ProjectID)
			assert.Equal(t, partsWorkspace, events[0].WorkspaceID)
			assert.Equal(t, "user-1", events[0].Actor)
			assert.Equal(t, partsSlug, events[0].Data["workspace_slug"])

			entries, err := admission.ReadProjectLog(t.Context(), e.cs, partsProject, "prj_parts")
			require.NoError(t, err)
			assert.Empty(t, admission.WaitingIn(entries))
		})
	}
}

// A manifest an older server queued carries the change that server counted
// before admission. The worker applies the push and counts for itself.
func TestPushParts_AnOlderServersCountIsIgnored(t *testing.T) {
	e := newPartsEnv(t)
	bus := &recordingBus{}
	e.deps.EventBus = bus

	parts := ledgerParts(t, ruleObserved, ruleKept)
	parts["context_key"] = "prj_parts"
	parts["context_fresh"] = []string{ruleObserved.ID, ruleKept.ID}
	parts["context_event"] = map[string]string{
		"source": "push", "count": "2", "counts": `{"term_rule":{"add":1,"keep":1}}`,
	}
	delete(parts, "actor_name")
	require.NoError(t, e.push(t, "job-older", parts))
	events := contextEvents(bus)
	require.Len(t, events, 1)
	assert.Equal(t, 1, platev.ParseContextChange(events[0].Data).Counts[platev.ContextItemTermRule][platev.ContextOpPropose])
	assert.Zero(t, platev.ParseContextChange(events[0].Data).Counts[platev.ContextItemTermRule][platev.ContextOpKeep])
}

// A checkout names a segment after the first operation it has not sent, so a
// push that failed comes back under the same name with what was recorded
// since. The log then holds what the second push brought, and names the member
// who sent it: nothing of the push that was rolled back is read again.
func TestPushParts_APushSentAgainAfterARollbackIsReadAsItLanded(t *testing.T) {
	e := newPartsEnv(t)
	first := ledgerParts(t, ruleObserved)
	first["context_key"] = "prj_parts"
	require.NoError(t, e.push(t, "job-observe", first))

	refused := ledgerParts(t, ruleKept)
	edits := partsTerms(t, false)
	edits.Updates = []apiclient.ConceptEdit{{ConceptID: "c-missing", Concept: apiclient.UpdateConceptParams{Definition: "gone"}}}
	refused["terms"] = edits
	require.ErrorContains(t, e.push(t, "job-refused", refused), "no such concept")

	since := ruleObserved
	since.ID = "000000000000000000000024"
	since.Payload = []byte(`{"actor":{"kind":"person"},"subject":{"kind":"term","term":{"term":"sign in","replacement":"log in"}}}`)
	require.NoError(t, e.push(t, "job-again", ledgerParts(t, ruleKept, since)))

	entries, err := admission.ReadProjectLog(t.Context(), e.cs, partsProject, "prj_parts")
	require.NoError(t, err)
	stored, err := e.cs.GetContextObject(t.Context(), partsProject, workspace.SegmentName("w1", ruleKept.ID))
	require.NoError(t, err)
	var ids []string
	for _, entry := range entries {
		if entry.Writer != "w1" {
			continue
		}
		ids = append(ids, entry.Op.ID)
		if entry.Segment == stored.Name {
			assert.Equal(t, stored.PushedAt.UnixNano(), entry.AcceptedAt, "accepted when the second push landed")
		}
	}
	assert.Equal(t, []string{ruleObserved.ID, ruleKept.ID, since.ID}, ids)
}
