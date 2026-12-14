package contextnav

import (
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
)

func TestOperationsOnConceptByIDOrSpelling(t *testing.T) {
	rule := func(term, replacement, concept string) optypes.Subject {
		return optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: term, Replacement: replacement, ConceptID: concept}}
	}
	records := []contextop.Record{
		{ID: "4", Kind: contextop.KindObserve, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: "Ana"}, Subject: rule("Translation Memory", "content memory", "")},
		{ID: "3", Kind: contextop.KindObserve, Subject: rule("berth", "kaiplass", "")},
		{ID: "2", Kind: contextop.KindObserve, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Subject: rule("TM", "", "c-memory")},
		{ID: "1", Kind: contextop.KindObserve, Subject: rule("translation memory", "", "c-other")},
		{ID: "0", Kind: contextop.KindObserve, Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "content memory"}},
	}
	concept := termtypes.Concept{ID: "c-memory", Terms: []termtypes.Term{{Text: "content memory"}, {Text: "translation memory"}}}
	ops, total := OperationsOnConcept(records, concept, 1)
	assert.Equal(t, 2, total, "the spelled rule and the one naming the concept; not another concept's, nor a note")
	require.Len(t, ops, 1)
	assert.Equal(t, "4", ops[0].ID)
	assert.Equal(t, "Ana", ops[0].Actor)
	all, _ := OperationsOnConcept(records, concept, 10)
	require.Len(t, all, 2)
	assert.Equal(t, "agent claude", all[1].Actor)
}
