package knowledge

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The events of a push are one decision, apart from the ones of the change-set it
// opened. An event that names its decision keeps it.
func TestOneDecision(t *testing.T) {
	events := []MergeEvent{
		{Type: EventConceptCreated, ConceptID: "a"},
		{Type: EventChangeSetSubmitted, ChangesetID: "cs"},
		{Type: EventConceptUpdated, ConceptID: "b"},
		{Type: EventConceptCreated, ConceptID: "c", DecisionID: "kept"},
	}
	decision := OneDecision(events)
	assert.NotEmpty(t, decision)
	assert.Equal(t, []string{decision, "", decision, "kept"},
		[]string{events[0].DecisionID, events[1].DecisionID, events[2].DecisionID, events[3].DecisionID})
	assert.Equal(t, decision, PlatformEvent(events[2], "test", "ws", "", nil, time.Now()).Data["decision_id"])
	assert.Empty(t, OneDecision(events[1:2]))
}
