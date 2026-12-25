package termspush

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/graph"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

func TestValidate(t *testing.T) {
	approved := []apiclient.TermInfo{{Text: "Sign up", Locale: "en", Status: "approved"}}
	for _, tc := range []struct {
		name     string
		edits    *apiclient.TermsEdits
		governed bool
		invalid  bool
	}{
		{name: "nothing to check", edits: nil},
		{name: "an ordinary create", edits: &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{Terms: approved}}}},
		{
			name:     "a create with a forbidden term",
			edits:    &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{Terms: []apiclient.TermInfo{{Text: "x", Locale: "en", Status: "forbidden"}}}}},
			governed: true,
		},
		{
			name:     "a create with a rival's name",
			edits:    &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{Terms: []apiclient.TermInfo{{Text: "x", Locale: "en", Status: "approved", CompetitorTerm: true}}}}},
			governed: true,
		},
		{
			name:     "a create with the do-not-translate flag",
			edits:    &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{DoNotTranslate: true, Terms: approved}}},
			governed: true,
		},
		{
			name:     "a REPLACED_BY relation on the direct path",
			edits:    &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{TargetID: "b", RelationType: graph.LabelReplacedBy}}}},
			governed: true,
		},
		{
			name:    "a relation with no target",
			edits:   &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a"}}},
			invalid: true,
		},
		{
			name:    "a concept edit naming no concept",
			edits:   &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{{}}},
			invalid: true,
		},
		{
			name: "a malformed proposed operation",
			edits: &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Ops: []apiclient.ChangeSetOpInput{{Op: "concept.delete", Payload: json.RawMessage(`{}`)}},
			}},
			invalid: true,
		},
		{
			name: "a proposal naming log operations to release",
			edits: &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Ops: []apiclient.ChangeSetOpInput{{Op: "log.release", Payload: json.RawMessage(`{"project_id":"p","ops":["x"],"digest":"d"}`)}},
			}},
			invalid: true,
		},
		{
			name: "a well-formed proposal",
			edits: &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Ops: []apiclient.ChangeSetOpInput{{Op: "concept.delete", Payload: json.RawMessage(`{"concept_id":"c1"}`)}},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.edits)
			switch {
			case tc.governed:
				require.ErrorIs(t, err, ErrGoverned)
			case tc.invalid:
				require.Error(t, err)
				require.NotErrorIs(t, err, ErrGoverned)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestWaitingNames(t *testing.T) {
	require.Equal(t, []string{"dash board", "dashboard"}, waitingNames([]knowledge.LogReleaseChange{
		{Kind: "ledger", ID: "0way58"}, {Kind: "term", ID: "c1", Text: "dash board"}, {Kind: "term", ID: "c1", Text: "dashboard"}, {Kind: "term", ID: "c1", Text: "dashboard"},
	}))
	require.Equal(t, []string{"c2"}, waitingNames([]knowledge.LogReleaseChange{{Kind: "do_not_translate", ID: "c2"}}))
	// A kept rule is named by what it says. One whose terms the release also
	// changes is named by them.
	require.Equal(t, []string{"dash board", "dashboard", `"sign in", not "log in"`}, waitingNames([]knowledge.LogReleaseChange{
		{Kind: "ledger", ID: "0way58", Text: `"Dashboard", not "dash board"`}, {Kind: "ledger", ID: "0way59", Text: `"sign in", not "log in"`},
		{Kind: "term", ID: "c1", Text: "dash board"}, {Kind: "term", ID: "c1", Text: "dashboard"},
	}))
	require.Equal(t, []string{`"sign in", not "log in"`}, waitingNames([]knowledge.LogReleaseChange{
		{Kind: "ledger", ID: "0way59", Text: `"sign in", not "log in"`},
	}))
}
