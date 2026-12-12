package event

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSourceApprovalEvents_BatchAndReadBack(t *testing.T) {
	refs := make([]SourceApprovalRef, 0, SourceApprovalBatch+1)
	for i := range SourceApprovalBatch + 1 {
		refs = append(refs, SourceApprovalRef{
			ProposalID: "p-" + strconv.Itoa(i), BlockID: "b", Item: "en.json", Unit: "u" + strconv.Itoa(i),
			Revision: "r1", Proposer: "writer", WroteSource: i%2 == 0, New: true,
		})
	}
	base := Event{Type: EventSourceApprovalProposed, ProjectID: "p1", Data: map[string]string{"stream": "main"}}
	evs := SourceApprovalEvents(base, refs)
	require.Len(t, evs, 2)

	var got []SourceApprovalRef
	for _, ev := range evs {
		assert.Equal(t, "main", ev.Data["stream"])
		assert.Equal(t, "source_proposal", ev.ResourceType)
		got = append(got, SourceApprovals(ev)...)
	}
	assert.Equal(t, refs, got, "the batches carry every approval in full")
	assert.Equal(t, strconv.Itoa(SourceApprovalBatch), evs[0].Data["proposal_count"])
	assert.Empty(t, evs[0].Data["proposal_id"], "a batch of many has no flat fields")
	assert.Empty(t, evs[0].ResourceID)

	single := evs[1]
	assert.Equal(t, "1", single.Data["proposal_count"])
	assert.Equal(t, refs[SourceApprovalBatch].ProposalID, single.Data["proposal_id"])
	assert.Equal(t, refs[SourceApprovalBatch].ProposalID, single.ResourceID)
	assert.Equal(t, "true", single.Data["new"])
	assert.Equal(t, "true", single.Data["wrote_source"])
	assert.NotContains(t, base.Data, "proposals", "the base event is not changed")
}

func TestSourceApprovals_ReadsTheFlatFieldsOfOneApproval(t *testing.T) {
	ev := Event{Type: EventSourceApprovalLapsed, Data: map[string]string{
		"proposal_id": "p1", "block_id": "b1", "item": "en.json", "unit": "greeting",
		"revision": "r1", "current": "r2", "proposer": "writer",
	}}
	assert.Equal(t, []SourceApprovalRef{{
		ProposalID: "p1", BlockID: "b1", Item: "en.json", Unit: "greeting",
		Revision: "r1", Current: "r2", Proposer: "writer",
	}}, SourceApprovals(ev))
	assert.Nil(t, SourceApprovals(Event{Type: EventSourceApprovalLapsed, Data: map[string]string{}}))
}
