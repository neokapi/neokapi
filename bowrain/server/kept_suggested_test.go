package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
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
		var all suggestedByProject
		kept := readings(t, func() { _, all = suggestedNow(t, p.s, project) })
		require.Len(t, kept, 1)
		for _, in := range all {
			for _, sg := range in.writes {
				require.NotNil(t, sg.effect)
			}
		}
		return textOf(t, all)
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
	assert.Equal(t, before, content())
}

// A request that needs another effect than those kept has the logs replayed, and
// what others asked for is kept with it.
func TestKeptSuggested_TheEffectsOfOthersStay(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.suggestTranslation(t, pTranslator, "alarm")
	p.suggestTranslation(t, pTranslator, "alarmen")
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	_, all := suggestedNow(t, p.s, project)
	require.Len(t, all[p.f.A].writes, 2)
	p.s.keptSuggested.kept.drop(project.WorkspaceID)

	read := func(ops ...int) func() {
		return func() {
			_, err := p.s.suggestedTerms(t.Context(), project, func(_ string, sg suggestedTerm) bool {
				return slices.ContainsFunc(ops, func(i int) bool { return all[p.f.A].writes[i].op.ID == sg.op.ID })
			})
			require.NoError(t, err)
		}
	}
	assert.Equal(t, []bool{false}, readings(t, read(0)))
	assert.Equal(t, []bool{false}, readings(t, read(1)))
	assert.Equal(t, []bool{true}, readings(t, read(0, 1)))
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

// replayUnderWay begins a replay for the key that returns read once finish is
// called.
func replayUnderWay(t *testing.T, s *Server, key string, read suggestedRead) (finish func()) {
	t.Helper()
	began, end, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	ctx := context.WithoutCancel(t.Context()) // the clean-up ends it
	go func() {
		defer close(ended)
		_, joined, err := s.suggestedReads.do(ctx, key, func(context.Context) (suggestedRead, error) {
			close(began)
			<-end
			return read, nil
		})
		assert.NoError(t, err)
		assert.False(t, joined)
	}()
	<-began
	finish = sync.OnceFunc(func() { close(end); <-ended })
	t.Cleanup(finish)
	return finish
}

// waitsFor waits until n callers wait for the replay of the key.
func waitsFor(t *testing.T, s *Server, key string, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		s.suggestedReads.mu.Lock()
		defer s.suggestedReads.mu.Unlock()
		one := s.suggestedReads.open[key]
		return one != nil && one.waiting == n
	}, 30*time.Second, time.Millisecond)
}

// suggestedNow is what the logs of a project's workspace hold, with every effect,
// and the key of a replay of them.
func suggestedNow(t *testing.T, s *Server, project *platstore.Project) (key string, terms suggestedByProject) {
	t.Helper()
	terms, err := s.suggestedTerms(t.Context(), project, everyEffect)
	require.NoError(t, err)
	held, ok := s.keptSuggested.kept.of(project.WorkspaceID)
	require.True(t, ok)
	return suggestedReadKey(project.WorkspaceID, held.at), terms
}

func everyEffect(string, suggestedTerm) bool { return true }

// textOf is the terms as text, to compare them. The keep that an effect simulates
// has a new id for each replay, so equal text means one replay.
func textOf(t *testing.T, terms suggestedByProject) string {
	t.Helper()
	out := map[string][]any{}
	for projectID, in := range terms {
		out[projectID] = append(out[projectID], in.key, in.pushers)
		for _, sg := range in.writes {
			out[projectID] = append(out[projectID], sg.op, sg.by, sg.change, sg.heldBy, sg.lands, sg.points, sg.effect)
		}
	}
	text, err := json.Marshal(out)
	require.NoError(t, err)
	return string(text)
}

// Requests that ask at the same time wait for one replay of the logs.
func TestSharedSuggested_OneReplayForThoseWhoAskTogether(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.suggestTranslation(t, pTranslator, "alarm")
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	key, _ := suggestedNow(t, p.s, project)
	p.s.keptSuggested.kept.drop(project.WorkspaceID)

	// Nobody's replay begins before all of them have asked.
	var others []func()
	for i := range maxSharedReads {
		others = append(others, replayUnderWay(t, p.s, fmt.Sprint("another workspace ", i), suggestedRead{}))
	}
	const callers = 4
	got := make([]suggestedByProject, callers)
	rec := recordSpans(t)
	var all sync.WaitGroup
	for i := range callers {
		all.Go(func() {
			var err error
			got[i], err = p.s.suggestedTerms(t.Context(), project, everyEffect)
			assert.NoError(t, err)
		})
	}
	waitsFor(t, p.s, key, callers)
	for _, finish := range others {
		finish()
	}
	all.Wait()

	require.Len(t, got[0][p.f.A].writes, 1)
	require.NotNil(t, got[0][p.f.A].writes[0].effect)
	for _, terms := range got[1:] {
		assert.Equal(t, textOf(t, got[0]), textOf(t, terms))
	}
	spans := map[string]int{}
	for _, sp := range rec.byName("context log: read suggested terms") {
		spans["kept "+sp.attrs["kept"]+" joined "+sp.attrs["joined"]]++
	}
	assert.Equal(t, map[string]int{"kept 0 joined 0": 1, "kept 0 joined 1": callers - 1}, spans)
}

// A request takes the result of a replay under way only when that has all it
// needs. Otherwise it has the logs replayed again.
func TestSharedSuggested_AReplayUnderWay(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.suggestTranslation(t, pTranslator, "alarm")
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	key, terms := suggestedNow(t, p.s, project)
	noEffects, _ := terms.asked(func(string, suggestedTerm) bool { return false })

	for _, tc := range []struct {
		what   string
		read   suggestedRead
		effect func(string, suggestedTerm) bool
		joins  bool
	}{
		{"with every effect", suggestedRead{terms: terms, whole: true}, everyEffect, true},
		{"without an effect that the request needs", suggestedRead{terms: noEffects, whole: true}, everyEffect, false},
		{"without an effect that the request does not need", suggestedRead{terms: noEffects, whole: true}, func(string, suggestedTerm) bool { return false }, true},
		{"that missed something", suggestedRead{terms: suggestedByProject{}}, everyEffect, false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			p.s.keptSuggested.kept.drop(project.WorkspaceID)
			finish := replayUnderWay(t, p.s, key, tc.read)
			var got suggestedByProject
			var err error
			rec := recordSpans(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				got, err = p.s.suggestedTerms(t.Context(), project, tc.effect)
			}()
			waitsFor(t, p.s, key, 2)
			finish()
			<-done

			require.NoError(t, err)
			require.Len(t, got[p.f.A].writes, 1)
			sg := got[p.f.A].writes[0]
			assert.Equal(t, tc.effect("", sg), sg.effect != nil)
			spans := rec.byName("context log: read suggested terms")
			require.Len(t, spans, 1)
			assert.Equal(t, oneIf(tc.joins), spans[0].attrs["joined"])
			_, kept := p.s.keptSuggested.kept.of(project.WorkspaceID)
			assert.Equal(t, !tc.joins, kept, "the logs were replayed for the request")
		})
	}
}

// A request that asks after a change does not wait for a replay of the logs as
// they were before it.
func TestSharedSuggested_AChangeDuringAReplay(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	key, before := suggestedNow(t, p.s, project)
	require.Empty(t, before[p.f.A].writes)
	replayUnderWay(t, p.s, key, suggestedRead{terms: before, whole: true})

	p.suggestTranslation(t, pTranslator, "alarm")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	after, err := p.s.suggestedTerms(ctx, project, everyEffect)
	require.NoError(t, err)
	assert.Len(t, after[p.f.A].writes, 1)
	waitsFor(t, p.s, key, 1)
}
