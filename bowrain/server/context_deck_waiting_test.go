package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A card for a rule approves the waiting keep of it and the terms written to
// carry out the rule or the keep, which wait with it. A waiting write of another cause, or of none,
// is not the card's.
func TestDeckSource_AKeepsWritesWaitWithIt(t *testing.T) {
	const key = workspace.ProjectKey("prj_deckwaitingdeckwaitingdeckwa")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	write := func(id, cause string) admission.Entry {
		op, err := projector.TermsWrite(key, at, projector.Origin{By: "keep", Cause: cause},
			projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-" + id}}})
		require.NoError(t, err)
		op.ID = id
		return admission.Entry{Op: op}
	}
	keep := admission.Entry{Op: workspace.Op{ID: "op-keep", Project: key}}
	src := deckSource{
		log: []admission.Entry{keep, write("op-write", "op-keep"), write("op-landed", "rule-1"), write("op-other", "op-elsewhere"), write("op-plain", "")},
		waiting: map[string]string{
			"op-keep": "ada", "op-write": "ada", "op-landed": "ada", "op-other": "ada", "op-plain": "ada",
		},
	}
	records := map[string]contextop.Record{"op-keep": {ID: "op-keep", Target: "rule-1"}}

	ids, senders := src.waitingFor("rule-1", records)
	assert.Equal(t, []string{"op-keep", "op-write", "op-landed"}, ids)
	assert.Equal(t, []string{"ada"}, senders)
}
