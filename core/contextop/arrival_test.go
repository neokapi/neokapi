package contextop_test

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// A pull notes in the log that a workspace's terminology arrived. kapi
// 1.3.0-rc1 to 1.5.0-rc9 wrote one wording and nothing that said it was a
// record, so the log gives it the source a later release writes beside it:
// the note is then read as a record of where terms came from, and offered to
// nobody as a rule. The operation in the log stays as it was written.
func TestLedger_AnArrivalNoteOfAnOlderReleaseIsARecord(t *testing.T) {
	hq := optypes.Actor{Kind: optypes.ActorTool, Name: "acme-hq"}
	note := func(text string) optypes.Subject { return optypes.Subject{Kind: optypes.SubjectNote, Text: text} }
	terms := func(n int) *contextop.ImportSource {
		return &contextop.ImportSource{Source: contextop.ImportTerms, Count: n}
	}
	tests := []struct {
		name string
		rec  contextop.Record
		want *contextop.ImportSource
	}{
		{"kapi 1.3.0-rc1 to 1.5.0-rc9, many concepts",
			contextop.Record{Actor: hq, Subject: note("terminology from acme-hq: 67 concepts in the project's terms store")}, terms(67)},
		{"kapi 1.3.0-rc1 to 1.5.0-rc9, one concept",
			contextop.Record{Actor: hq, Subject: note("terminology from acme-hq: 1 concept in the project's terms store")}, terms(1)},
		{"kapi 1.3.0-rc1 to 1.5.0-rc9, the last concept removed",
			contextop.Record{Actor: hq, Subject: note("terminology from acme-hq: 0 concepts in the project's terms store")}, terms(0)},
		{"a server names the tool after the token that pushed the note",
			contextop.Record{Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}, Subject: note("terminology from acme-hq: 67 concepts in the project's terms store")}, terms(67)},
		{"a person writes the same words",
			contextop.Record{Actor: person("ada"), Subject: note("terminology from acme-hq: 67 concepts in the project's terms store")}, nil},
		{"an agent writes the same words",
			contextop.Record{Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Subject: note("terminology from acme-hq: 67 concepts in the project's terms store")}, nil},
		{"a tool says something about the arrival",
			contextop.Record{Actor: hq, Subject: note("terminology from acme-hq: 67 concepts in the project's terms store read as nouns")}, nil},
		{"a tool notes something else",
			contextop.Record{Actor: hq, Subject: note("Address the reader as you.")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := openWorkspace(t)
			ledger := contextop.NewLedger(ws, nil)
			tt.rec.Project, tt.rec.Kind = "p", contextop.KindObserve
			appended, err := ledger.Append(t.Context(), tt.rec)
			require.NoError(t, err)

			records, err := ledger.Records(t.Context(), contextop.Filter{})
			require.NoError(t, err)
			require.Len(t, records, 1)
			assert.Equal(t, tt.want, records[0].Import)
			assert.Equal(t, tt.want != nil, records[0].Provenance())
			assert.Equal(t, tt.want != nil, records[0].Arrival())

			// Someone who lists the suggestions is not shown an arrival.
			open, err := ledger.Records(t.Context(), contextop.Filter{Status: optypes.StatusSuggested})
			require.NoError(t, err)
			if tt.want != nil {
				assert.Empty(t, open)
			}
			assert.Equal(t, tt.rec.Subject, records[0].Subject)

			// The log keeps what the release wrote.
			ops, err := ws.Select(t.Context(), workspace.OpQuery{Project: "p"})
			require.NoError(t, err)
			require.Len(t, ops, 1)
			assert.Equal(t, appended.ID, ops[0].ID)
			var held map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(ops[0].Payload, &held))
			assert.NotContains(t, held, "import")
		})
	}
}
