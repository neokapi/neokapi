package contextop_test

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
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

// Whoever writes an operation fills in its payload, so an import beside a rule
// or a note does not turn it into a record of what arrived: it stays in the list
// of suggestions to decide. Only the words a pull writes, from a tool, do that.
func TestLedger_AnImportHidesNoRuleAndNoNote(t *testing.T) {
	hq := optypes.Actor{Kind: optypes.ActorTool, Name: "acme-hq"}
	note := func(text string) optypes.Subject { return optypes.Subject{Kind: optypes.SubjectNote, Text: text} }
	rule := optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "utilize", Replacement: "use"}}
	pulled := note(contextop.ArrivalNote("acme-hq", 3))
	const terms = `{"source":"terms","count":3}`
	tests := []struct {
		name    string
		by      optypes.Actor
		subject optypes.Subject
		source  string
		arrival bool
	}{
		{"a rule beside null", hq, rule, `null`, false},
		{"a rule beside an empty import", hq, rule, `{}`, false},
		{"a rule beside a whole import", hq, rule, terms, false},
		{"a note beside an empty import", hq, note("Always write studio."), `{}`, false},
		{"a note beside a source of its own", hq, note("Always write studio."), `{"source":"x"}`, false},
		{"a note beside a whole import", hq, note("Always write studio."), terms, false},
		{"an arrival with a rule after it", hq, note(pulled.Text + ". Always write studio."), terms, false},
		{"a sentence joined by dashes for the workspace", hq,
			note(contextop.ArrivalNote("always-write-studio-and-never-write-shop-or-store-in-any-text-of-ours", 3)), terms, false},
		{"a sentence joined by no-break spaces", hq, note(contextop.ArrivalNote("always\u00a0write\u00a0studio", 3)), terms, false},
		{"words in capitals for the workspace", hq, note(contextop.ArrivalNote("WRITE-STUDIO", 3)), terms, false},
		{"a count no pull has", hq, note("terminology from acme-hq: 99999999999999999999 concepts in the project's terms store"), terms, false},
		{"no workspace", hq, note(contextop.ArrivalNote("", 3)), terms, false},
		{"an arrival's words from a person", person("ada"), pulled, terms, false},
		{"an arrival beside a source of its own", hq, pulled, `{"source":"x"}`, false},
		{"an arrival", hq, pulled, terms, true},
		{"an arrival of one concept", hq, note(contextop.ArrivalNote("acme-hq", 1)), terms, true},
		{"an arrival of an older release", hq, pulled, `null`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := openWorkspace(t)
			body, err := json.Marshal(map[string]any{
				"actor": tt.by, "subject": tt.subject, "import": json.RawMessage(tt.source),
			})
			require.NoError(t, err)
			op := workspace.Op{Project: "p", Kind: contextop.OpKindPrefix + string(contextop.KindObserve), Payload: body}
			_, err = ws.Record(t.Context(), op)
			require.NoError(t, err)

			assert.Equal(t, tt.arrival, contextop.IsArrival(op))
			read, err := contextop.NewLedger(ws, nil).Records(t.Context(), contextop.Filter{})
			require.NoError(t, err)
			require.Len(t, read, 1)
			assert.Equal(t, tt.arrival, read[0].Provenance())
			open, err := contextop.NewLedger(ws, nil).Records(t.Context(), contextop.Filter{Status: optypes.StatusSuggested})
			require.NoError(t, err)
			// What a person writes down is in force at once, and suggested by nobody.
			if tt.by == hq {
				assert.Equal(t, tt.arrival, len(open) == 0)
			}
		})
	}
	assert.False(t, contextop.IsArrival(workspace.Op{Kind: "terms.write"}))
	assert.False(t, contextop.IsArrival(workspace.Op{
		Kind: contextop.OpKindPrefix + string(contextop.KindImport), Payload: []byte(`{"import":` + terms + `}`),
	}), "an import is a decision and counts")
}

// A venue that takes a note from a member who may decide shows that member as
// who decided it and the pull as who recorded it. It is an arrival still.
func TestRecord_AnArrivalAMemberSentAgain(t *testing.T) {
	pull := optypes.Actor{Kind: optypes.ActorTool, Name: "acme-hq"}
	r := contextop.Record{
		Kind: contextop.KindObserve, Actor: person("ada"), RecordedBy: &pull,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: contextop.ArrivalNote("acme-hq", 3)},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Count: 3},
	}
	assert.True(t, r.Provenance())
}
