package server

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// readings has do run, and reports for each read of the suggested terms in it
// whether the kept result was used.
func readings(t *testing.T, do func()) []bool {
	t.Helper()
	rec := recordSpans(t)
	do()
	var kept []bool
	for _, sp := range rec.byName("context log: read suggested terms") {
		assert.True(t, sp.ended)
		for k, v := range sp.attrs {
			assert.Regexp(t, `^[0-9]+$`, v, "%s is a count", k)
		}
		kept = append(kept, sp.attrs["kept"] == "1")
	}
	return kept
}

// A suggestion shows at the next request for the queue, and the logs are
// replayed for that request alone.
func TestKeptSuggested_ANewSuggestionShowsAtTheNextRequest(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	count := func() (entries int) { return len(suggestedIn(t, p.matrixEnv, p.f, pManager, "")) }
	require.Zero(t, count())
	assert.Equal(t, []bool{true}, readings(t, func() { require.Zero(t, count()) }))

	p.suggestTranslation(t, pTranslator, "alarm")
	assert.Equal(t, []bool{false}, readings(t, func() { assert.Equal(t, 1, count()) }))
	assert.Equal(t, []bool{true}, readings(t, func() { assert.Equal(t, 1, count()) }))
}

// After each thing that can change what the suggested terms are, a server that
// kept them returns what one that kept nothing returns.
func TestKeptSuggested_AfterEachChange(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	pier := addTerm(t, p.matrixEnv, p.f, pAdmin, p.f.B, "mx pier", "a place ships tie up")
	readers := []principalKind{pManager, pAdmin, pTranslator, pViewer}
	all := func() map[principalKind]asked {
		out := map[principalKind]asked{}
		for _, who := range readers {
			out[who] = p.asks(t, who)
		}
		return out
	}
	answer := func(action string) func() {
		return func() {
			entries := suggestedIn(t, p.matrixEnv, p.f, pManager, "")
			require.NotEmpty(t, entries)
			answerSuggested(t, p.matrixEnv, p.f, pManager, entries[0], action)
		}
	}
	suggest := func(projectID, writer string, key workspace.ProjectKey, change projector.TermsChange) workspace.Op {
		op := newOp(t)(projector.TermsWrite(key, time.Now(), projector.Origin{By: "apply"}, change))
		require.Less(t, p.commitOps(t, pTranslator, p.f, projectID, writer, op), 300)
		return op
	}
	jetty := projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: pier, Definition: "a place ships tie up", Terms: enTerm("mx jetty")}}}
	var inB workspace.Op
	all()

	for _, tc := range []struct {
		what   string
		change func()
		// replays is whether the logs are read again for it.
		replays bool
	}{
		{"nothing", func() {}, false},
		{"a suggestion", func() { p.suggestTranslation(t, pTranslator, "alarm") }, true},
		{"a second one for the term", func() { p.suggestTranslation(t, pTranslator, "alarmen") }, true},
		{"a drop", answer(deckActionReject), true},
		{"an edit of the term", func() {
			p.editConcept(t, pManager, p.f, "alert", func(c *termtypes.Concept) { c.Definition = "a sentence that warns a reader" })
		}, true},
		{"a keep", answer(deckActionKeep), true},
		{"a suggestion in another project", func() { inB = suggest(p.f.B, "mxothers", p.f.KeyB, jetty) }, true},
		{"a proposal of the server", func() { proposeTranslation(t, p.s, "test-ws", p.cid, "de", "Warnung") }, false},
		{"a proposal beside a suggestion", func() {
			p.editConcept(t, pTranslator, p.f, "alert", func(c *termtypes.Concept) {
				c.Terms = append(c.Terms, termtypes.Term{Text: "Alarm", Locale: "de", Status: "approved"})
			})
		}, true},
		{"the proposal answered", func() {
			taken, err := termproposal.Take(t.Context(), p.cs.DB(), "test-ws", termproposal.Pair{Concept: p.cid, Locale: "de"}, "Warnung")
			require.NoError(t, err)
			require.True(t, taken)
		}, false},
		{"a write that another server stored", func() {
			op := newOp(t)(projector.DropSuggestion(inB, time.Now()))
			p.logWriteIn(t, p.f.B, platstore.Member(matrixAdmin), op)
		}, true},
		{"a project that joins", func() { boundProject(t, p.cs, "mx-joined", "mxjoined") }, true},
		{"a project that is archived", func() { require.NoError(t, p.cs.ArchiveProject(t.Context(), p.f.B)) }, true},
	} {
		tc.change()
		var got map[principalKind]asked
		kept := readings(t, func() { got = all() })
		require.NotEmpty(t, kept, tc.what)
		assert.Equal(t, !tc.replays, kept[0], "%s: the first read uses what was kept", tc.what)
		assert.True(t, kept[len(kept)-1], "%s: the last read uses what was kept", tc.what)
		p.s.keptSuggested.kept.drop("test-ws")
		require.Equal(t, all(), got, tc.what)
	}
}

// Every reader gets the same writes, so none may change them.
func TestKeptSuggested_ReadersLeaveItAsItWas(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.suggestTranslation(t, pTranslator, "alarm")
	suggestWrite(t, p.matrixEnv, p.f, pTranslator, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "mx-c-new", Terms: enTerm("mx quay")}}})
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	content := func() string {
		out := map[string][]any{}
		kept := readings(t, func() {
			all, err := p.s.suggestedTerms(t.Context(), project, func(string, suggestedTerm) bool { return true })
			require.NoError(t, err)
			for projectID, in := range all {
				out[projectID] = append(out[projectID], in.key, in.pushers)
				for _, sg := range in.writes {
					require.NotNil(t, sg.effect)
					out[projectID] = append(out[projectID], sg.op, sg.by, sg.change, sg.heldBy, sg.lands, sg.points, sg.effect)
				}
			}
		})
		require.Len(t, kept, 1)
		text, err := json.Marshal(map[string]any{"writes": out})
		require.NoError(t, err)
		return string(text)
	}
	before := content()
	require.Contains(t, before, "mx quay")

	kept := readings(t, func() {
		for _, who := range []principalKind{pManager, pAdmin, pTranslator, pViewer} {
			p.asks(t, who)
			entries := suggestedIn(t, p.matrixEnv, p.f, who, "")
			for _, e := range entries {
				suggestedCard(t, p.matrixEnv, p.f, who, e)
			}
		}
	})
	assert.NotContains(t, kept, false, "the readers used what was kept")
	// The keep that an effect simulates has a new id each time the logs are
	// replayed, so equal text also shows that they were not.
	assert.Equal(t, before, content())
}

// A write can stand in a log before the content it refers to is stored. The
// logs read otherwise once the content is there, and no log changed.
func TestKeptSuggested_ContentThatArrivesLater(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	op := newOp(t)(projector.TermsWrite(p.f.KeyA, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{{ID: "mx-c-late", Terms: enTerm("mx quay")}},
	}))
	var body struct {
		Origin json.RawMessage `json:"origin"`
		Steps  json.RawMessage `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(op.Payload, &body))
	address := workspace.BlobAddress(body.Steps)
	op.Payload = fmt.Appendf(nil, `{"origin":%s,"blob":%q}`, body.Origin, address)
	segment, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	put := func(name string, data []byte) {
		require.NoError(t, p.cs.PutContextObjects(t.Context(), p.f.A, platstore.Member(matrixTranslator), []platstore.ContextObject{{Name: name, Data: data}}))
	}
	put(workspace.SegmentName("mxlate", op.ID), segment)

	shown := func() int { return len(suggestedIn(t, p.matrixEnv, p.f, pManager, "")) }
	for range 2 {
		assert.Equal(t, []bool{false}, readings(t, func() { assert.Zero(t, shown()) }))
	}
	put(workspace.BlobObjectName(address), body.Steps)
	assert.Equal(t, []bool{false}, readings(t, func() { assert.Equal(t, 1, shown()) }))
	assert.Equal(t, []bool{true}, readings(t, func() { assert.Equal(t, 1, shown()) }))
}
