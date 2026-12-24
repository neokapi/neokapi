package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// suggestedIn is the entries of the review queue that a suggested write of
// terms stands behind, as p reads them.
func suggestedIn(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, query string) []queueEntry {
	t.Helper()
	var q queueResponse
	env.ask(t, p, f, http.MethodGet, "/review/queue?limit=200&project="+f.A+query, nil, &q)
	return slices.DeleteFunc(ofKind(q, queueSuggestion), func(e queueEntry) bool {
		return e.Term == nil || e.Term.Item.Kind != contextop.ItemOp
	})
}

// answerSuggested sends p's decision about an entry of the queue, as the card
// of the entry offers it.
func answerSuggested(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, e queueEntry, action string) (contextDeckCard, contextDeckDecideResponse) {
	t.Helper()
	var card contextDeckCard
	env.ask(t, p, f, http.MethodGet, "/"+f.A+"/context/deck/card?kind="+string(e.Term.Item.Kind)+"&item="+e.Term.Item.ID, nil, &card)
	require.Contains(t, card.Actions, action)
	var out contextDeckDecideResponse
	env.ask(t, p, f, http.MethodPost, "/"+f.A+"/context/deck/decide", answerTo(card, action), &out)
	return card, out
}

// answerTo is a decision about what card showed.
func answerTo(card contextDeckCard, action string) contextDeckDecideRequest {
	return contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: action}
}

// suggestedCard reads the card of an entry of the queue, and its JSON.
func suggestedCard(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, e queueEntry) (contextDeckCard, string) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck/card?kind="+string(e.Term.Item.Kind)+"&item="+e.Term.Item.ID, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var card contextDeckCard
	require.NoError(t, json.Unmarshal(raw, &card))
	return card, string(raw)
}

// refusedDecision sends a decision that must be refused with code, and returns
// the card the refusal carries.
func refusedDecision(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, d contextDeckDecideRequest, status int, code string) contextDeckCard {
	t.Helper()
	got, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", d)
	require.Equal(t, status, got, string(raw))
	var refused struct {
		Code string          `json:"code"`
		Card contextDeckCard `json:"card"`
	}
	require.NoError(t, json.Unmarshal(raw, &refused))
	require.Equal(t, code, refused.Code, string(raw))
	return refused.Card
}

// addTerm writes a term of project A, or of projectID, as p.
func addTerm(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, projectID, text, definition string) string {
	t.Helper()
	env.ask(t, p, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: projectID, Definition: definition, Terms: approvedTerms(map[string]string{"en": text})}, nil)
	return env.conceptIDWithTerm(t, text)
}

// suggestWrite pushes one write of terms of project A that stands as p's
// suggestion.
func suggestWrite(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, change projector.TermsChange) {
	t.Helper()
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, change))
	require.Less(t, env.commitOps(t, p, f, f.A, "mxsuggests", op), 300)
}

func enTerm(text string) []termtypes.Term {
	return []termtypes.Term{{Text: text, Locale: "en", Status: model.TermApproved}}
}

func approvedTerms(texts map[string]string) []TermInfoResponse {
	var out []TermInfoResponse
	for _, locale := range []string{"en", "nb"} {
		if text := texts[locale]; text != "" {
			out = append(out, TermInfoResponse{Text: text, Locale: locale, Status: string(model.TermApproved)})
		}
	}
	return out
}

// A term from a member who may not manage terms is an entry of the review
// queue of whoever may, with what it says and who wrote it. A keep brings it
// into the terms store and a reject drops it, and either way it leaves the
// queue.
func TestSuggestedTerm_IsDecidedInTheReviewQueue(t *testing.T) {
	env, f := writerEnv(t)
	suggest := func(text, translation string) {
		t.Helper()
		status, raw := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/concepts", AddConceptRequest{
			ProjectID: f.A, Definition: "a body of work", Terms: approvedTerms(map[string]string{"en": text, "nb": translation}),
		})
		require.Equal(t, http.StatusAccepted, status, string(raw))
	}
	suggest("mx quay", "kai")
	suggest("mx pier", "")

	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 2)
	assert.Equal(t, []string{"Add “mx quay” to the terms", "Add “mx pier” to the terms"}, []string{entries[0].Line, entries[1].Line}, "oldest first")
	assert.Equal(t, "mx quay", entries[0].Term.Text)
	assert.Equal(t, "a body of work", entries[0].Term.Definition)
	assert.False(t, entries[0].Mine)
	assert.NotNil(t, entries[0].At)
	assert.Empty(t, suggestedIn(t, env, f, pTranslator, ""), "whoever may not decide it")

	card, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Equal(t, env.s.personName(t.Context(), matrixTranslator), card.Author.Name)
	assert.Equal(t, contextop.BasisPeer, card.Basis)
	assert.Equal(t, 1, card.WriteCount)
	require.Len(t, card.Writes, 1)
	assert.Nil(t, card.Writes[0].Was, "a term the project does not hold")
	assert.Equal(t, []contextDeckConceptTerm{{Text: "mx quay", Locale: "en", Status: "approved"}, {Text: "kai", Locale: "nb", Status: "approved"}}, card.Writes[0].Terms)
	env.conceptIDWithTerm(t, "mx quay")

	_, out = answerSuggested(t, env, f, pManager, entries[1], deckActionReject)
	assert.Equal(t, deckOutcomeDropped, out.Outcome)
	assert.Empty(t, suggestedIn(t, env, f, pManager, ""))
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	concepts, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(concepts, func(cp termtypes.Concept) bool { return termcandidate.SourceText(cp, "en") == "mx pier" }))

	status, raw := env.send(t, pManager, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		answerTo(card, deckActionKeep))
	require.Equal(t, http.StatusConflict, status, string(raw))
	var refused ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &refused))
	assert.Equal(t, deckCodeNotPending, refused.Code)
}

// A suggested change to a term the project holds says so: the translation it
// adds, listed under its language, or a change, with the terms as they are now
// beside what they would become.
func TestSuggestedTerm_ChangesATermTheProjectHolds(t *testing.T) {
	env, f := writerEnv(t)
	env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: approvedTerms(map[string]string{"en": "mx quay"})}, nil)

	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) {
		r.Terms = append(r.Terms, approvedTerms(map[string]string{"nb": "kai"})...)
	})
	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, "Translate “mx quay” as “kai”", entries[0].Line)
	assert.Equal(t, "kai", entries[0].Term.Translation)
	assert.Equal(t, "nb", entries[0].Locale)
	assert.Len(t, suggestedIn(t, env, f, pManager, "&locale=nb"), 1)
	assert.Empty(t, suggestedIn(t, env, f, pManager, "&locale=fr"), "a translation waits in its own language")
	card, _ := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, &contextDeckWrite{
		Definition: "a body of work", Applies: appliesInProject, Terms: []contextDeckConceptTerm{{Text: "mx quay", Locale: "en", Status: "approved"}},
	}, card.Writes[0].Was)
	assert.False(t, card.Writes[0].MoreDetails)

	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	entries = suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, "Change the term “mx quay”", entries[0].Line)
	assert.True(t, entries[0].Term.Edit)
}

// A write of several terms is one entry, which is decided as one.
func TestSuggestedTerm_AWriteOfSeveralIsOneEntry(t *testing.T) {
	env, f := writerEnv(t)
	put := func(ids ...string) (out []termtypes.Concept) {
		for _, id := range ids {
			out = append(out, termtypes.Concept{ID: id, ProjectID: f.A, Terms: []termtypes.Term{{Text: "mx " + id, Locale: "en", Status: model.TermApproved}}})
		}
		return out
	}
	suggestWrite(t, env, f, pTranslator, projector.TermsChange{PutConcepts: put("quay", "pier", "jetty")})

	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, 2, entries[0].Term.More)
	card, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Len(t, card.Writes, 3)
	assert.Equal(t, "mx quay", card.Terms[0].Text, "in the order of the write")
	for _, id := range []string{"quay", "pier", "jetty"} {
		env.conceptIDWithTerm(t, "mx "+id)
	}
}

// A tool's term is reviewed first by the member who issued its token where the
// workspace asks a second person. It then leaves their queue, and another
// member keeps it.
func TestSuggestedTerm_AToolsTermMovesToAPeer(t *testing.T) {
	env, f := writerEnv(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	status, raw := env.send(t, pTool, f, http.MethodPost, "/api/v1/test/concepts",
		AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: approvedTerms(map[string]string{"en": "mx quay"})})
	require.Equal(t, http.StatusAccepted, status, string(raw))

	entries := suggestedIn(t, env, f, pOwner, "")
	require.Len(t, entries, 1)
	card, out := answerSuggested(t, env, f, pOwner, entries[0], deckActionKeep)
	assert.Equal(t, string(optypes.ActorTool), card.Author.Kind)
	assert.Equal(t, deckOutcomeSelfReviewed, out.Outcome)
	assert.Empty(t, suggestedIn(t, env, f, pOwner, ""))

	entries = suggestedIn(t, env, f, pAdmin, "")
	require.Len(t, entries, 1)
	card, out = answerSuggested(t, env, f, pAdmin, entries[0], deckActionKeep)
	require.NotNil(t, card.SelfReview)
	assert.Equal(t, env.s.personName(t.Context(), matrixOwner), card.SelfReview.By)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	env.conceptIDWithTerm(t, "mx quay")
}

// A write that a change waits to settle is listed as that change.
func TestSuggestedTerm_OneInAChangeIsNotListedTwice(t *testing.T) {
	env, f := writerEnv(t)
	op := pushWaitingConcept(t, env, f, pManager, termtypes.Concept{
		ID: "c-mx-quay", ProjectID: f.A, Terms: []termtypes.Term{{Text: "mx quay", Locale: "en", Status: model.TermForbidden}},
	})
	var src deckSource
	require.NoError(t, env.s.readWaiting(t.Context(), f.A, &src))
	require.Contains(t, src.waiting, op.ID)
	assert.Empty(t, suggestedIn(t, env, f, pAdmin, ""))
}

// A write that names a term of another project says so and shows nothing of it.
// Nobody keeps it from this project, not even a member who manages both, and
// the other project's term stays as it is.
func TestSuggestedTerm_OfAnotherProjectIsNotShownOrKept(t *testing.T) {
	env, f := writerEnv(t)
	theirs := addTerm(t, env, f, pAdmin, f.B, "mx berth", "known to project B alone")
	before, _, _ := env.conceptRow(t, theirs)
	suggestWrite(t, env, f, pTranslator, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: theirs, ProjectID: f.A, Terms: enTerm("mx quay")}}})

	for _, p := range []principalKind{pManager, pAdmin} {
		entries := suggestedIn(t, env, f, p, "")
		require.Len(t, entries, 1)
		assert.Equal(t, "Change a term of another project", entries[0].Line)
		assert.True(t, entries[0].Term.OtherProject)
		card, raw := suggestedCard(t, env, f, p, entries[0])
		assert.NotContains(t, raw, "mx berth")
		assert.NotContains(t, raw, "known to project B")
		require.Len(t, card.Writes, 1)
		assert.True(t, card.Writes[0].OtherProject)
		assert.Nil(t, card.Writes[0].Was)
		assert.Equal(t, keepRefusedOtherProject, card.KeepRefused)
		assert.NotContains(t, card.Actions, deckActionKeep)
		refusedDecision(t, env, f, p, answerTo(card, deckActionKeep), http.StatusForbidden, deckCodeNotOffered)
		status, raw2 := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+entries[0].ID+"/keep", nil)
		assert.Equal(t, http.StatusForbidden, status, string(raw2))
	}
	after, _, ok := env.conceptRow(t, theirs)
	require.True(t, ok)
	assert.Equal(t, before, after)

	_, out := answerSuggested(t, env, f, pManager, suggestedIn(t, env, f, pManager, "")[0], deckActionReject)
	assert.Equal(t, deckOutcomeDropped, out.Outcome)
}

// A write that removes terms or links them says how many and which, in the
// queue and on the card, and a keep does all of it.
func TestSuggestedTerm_ShowsWhatElseItWrites(t *testing.T) {
	env, f := writerEnv(t)
	pier, jetty := addTerm(t, env, f, pAdmin, f.A, "mx pier", ""), addTerm(t, env, f, pAdmin, f.A, "mx jetty", "")
	mole := addTerm(t, env, f, pAdmin, f.A, "mx mole", "")
	link := func(id, from, to string) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: id, SourceID: from, TargetID: to, RelationType: graph.LabelRelated}
	}
	env.putConcept(t, pAdmin, f, projector.TermsChange{PutRelations: []termtypes.ConceptRelation{link("r-old", pier, mole)}})
	require.True(t, env.relationHeld(t, pier, "r-old"))

	suggestWrite(t, env, f, pTranslator, projector.TermsChange{
		PutConcepts:    []termtypes.Concept{{ID: "quay", ProjectID: f.A, Terms: enTerm("mx quay")}},
		DeleteConcepts: []string{pier, jetty},
		PutRelations:   []termtypes.ConceptRelation{link("r-new", "quay", mole)},
	})
	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, "Add “mx quay” to the terms · Remove “mx pier” from the terms, and 1 more · Change links between terms: 1", entries[0].Line)
	assert.Equal(t, []any{"mx quay", "mx pier", 1, 1}, []any{entries[0].Term.Text, entries[0].Term.Removes, entries[0].Term.RemovesMore, entries[0].Term.Links})
	card, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Equal(t, 2, card.RemovedCount)
	assert.ElementsMatch(t, []contextDeckRemoval{
		{Text: "mx pier", Locale: "en", Applies: appliesInProject}, {Text: "mx jetty", Locale: "en", Applies: appliesInProject},
	}, card.Removed)
	assert.Equal(t, &contextDeckLinks{Added: 1, Removed: 1}, card.Links, "a link of a removed term goes with it")
	for id, stays := range map[string]bool{"quay": true, pier: false, jetty: false, mole: true} {
		_, _, ok := env.conceptRow(t, id)
		assert.Equal(t, stays, ok, id)
	}
	assert.True(t, env.relationHeld(t, "quay", "r-new"))

	suggestWrite(t, env, f, pTranslator, projector.TermsChange{DeleteConcepts: []string{mole}})
	entries = suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1, "a write that only removes is listed")
	assert.Equal(t, "Remove “mx mole” from the terms", entries[0].Line)
	answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	_, _, ok := env.conceptRow(t, mole)
	assert.False(t, ok)

	// What the project does not have, or no more, is not removed from it.
	gone := suggestedTerm{change: projector.TermsChange{DeleteConcepts: []string{"theirs", mole}}}
	theirs := termtypes.Concept{ID: "theirs", Terms: enTerm("mx berth")}
	termscope.Limit(&theirs, f.B)
	_, listed := gone.queued(map[string]termtypes.Concept{"theirs": theirs}, f.A, "en")
	assert.False(t, listed)
}

// A keep acts on what the card showed. It names the card's base revision, and
// is refused with the card as it reads now when somebody changed the term since.
// A reject needs the operation alone.
func TestSuggestedTerm_KeepIsRefusedOnceTheTermsMoved(t *testing.T) {
	env, f := writerEnv(t)
	id := addTerm(t, env, f, pAdmin, f.A, "mx quay", "a body of work")
	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	entry := suggestedIn(t, env, f, pManager, "")[0]
	card, _ := suggestedCard(t, env, f, pManager, entry)
	require.NotEmpty(t, card.BaseRevision)

	unnamed := answerTo(card, deckActionKeep)
	unnamed.BaseRevision = ""
	refusedDecision(t, env, f, pManager, unnamed, http.StatusPreconditionRequired, deckCodeUpdateApp)

	env.editConcept(t, pAdmin, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "a stone landing" })
	fresh := refusedDecision(t, env, f, pManager, answerTo(card, deckActionKeep), http.StatusConflict, deckCodeStale)
	require.Len(t, fresh.Writes, 1)
	assert.Equal(t, "a stone landing", fresh.Writes[0].Was.Definition, "the card says that a keep would undo the edit")
	assert.Equal(t, "where ships tie up", fresh.Writes[0].Definition)
	held, _, _ := env.conceptRow(t, id)
	assert.Equal(t, "a stone landing", held.Definition)

	// The entry of a suggestion older than the edit reads the same.
	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, "Change the term “mx quay”", entries[0].Line)
	now, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, fresh.BaseRevision, now.BaseRevision)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	held, _, _ = env.conceptRow(t, id)
	assert.Equal(t, "where ships tie up", held.Definition)

	// A new term is one that does not exist: one that somebody adds under its
	// id meanwhile makes the card stale too.
	suggestWrite(t, env, f, pTranslator, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "pier", ProjectID: f.A, Terms: enTerm("mx pier")}}})
	entry = suggestedIn(t, env, f, pManager, "")[0]
	card, _ = suggestedCard(t, env, f, pManager, entry)
	env.putConcept(t, pAdmin, f, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "pier", ProjectID: f.A, Terms: enTerm("mx landing stage")}}})
	refusedDecision(t, env, f, pManager, answerTo(card, deckActionKeep), http.StatusConflict, deckCodeStale)
	reject := answerTo(card, deckActionReject)
	reject.BaseRevision = ""
	env.ask(t, pManager, f, http.MethodPost, "/"+f.A+"/context/deck/decide", reject, nil)
	refusedDecision(t, env, f, pManager, answerTo(card, deckActionKeep), http.StatusConflict, deckCodeNotPending)
}

// A keep and an edit that meet run one after the other, on two connections. The
// edit waits for the workspace's lock first and the keep behind it, so the keep
// read its card before the edit was in force, and is refused after it.
func TestSuggestedTerm_KeepThatAnEditOvertakesIsRefused(t *testing.T) {
	env, f := writerEnv(t)
	id := addTerm(t, env, f, pAdmin, f.A, "mx quay", "a body of work")
	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	card, _ := suggestedCard(t, env, f, pManager, suggestedIn(t, env, f, pManager, "")[0])
	held, revision, _ := env.conceptRow(t, id)
	require.Equal(t, "a body of work", held.Definition)
	require.NotEmpty(t, revision)

	db := env.cs.DB()
	gate, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = gate.Rollback() }()
	require.NoError(t, bstore.LockContextWorkspace(t.Context(), gate, "test-ws"))
	waiting := func(n int) {
		t.Helper()
		require.Eventually(t, func() bool {
			var got int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_database d ON d.oid = l.database
				WHERE d.datname = current_database() AND l.locktype = 'advisory' AND NOT l.granted`).Scan(&got)
			return err == nil && got >= n
		}, 30*time.Second, 5*time.Millisecond)
	}
	begin := func(p principalKind, method, path string, body any) (answer chan *httptest.ResponseRecorder) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", env.authorization(p, f))
		answer = make(chan *httptest.ResponseRecorder, 1)
		go func() {
			rec := httptest.NewRecorder()
			env.s.GetEcho().ServeHTTP(rec, req)
			answer <- rec
		}()
		return answer
	}
	edited := begin(pAdmin, http.MethodPut, "/api/v1/test/concepts/"+id, UpdateConceptRequest{
		Definition: "a stone landing", Terms: approvedTerms(map[string]string{"en": "mx quay"}), BaseRevision: revision,
	})
	waiting(1)
	kept := begin(pManager, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", answerTo(card, deckActionKeep))
	waiting(2)
	require.NoError(t, gate.Rollback())
	edit, keep := <-edited, <-kept
	require.Equal(t, http.StatusNoContent, edit.Code, edit.Body.String())
	assert.Equal(t, http.StatusConflict, keep.Code)
	assert.Contains(t, keep.Body.String(), `"code":"stale"`)
	held, _, _ = env.conceptRow(t, id)
	assert.Equal(t, "a stone landing", held.Definition, "nobody's edit is lost")
}

// A write is recorded in the log of each project its term applies in. Once one
// of them is kept the others say what the terms say already: they are not
// listed, and their card offers no keep.
func TestSuggestedTerm_ThatChangesNothingIsNotListed(t *testing.T) {
	env, f := writerEnv(t)
	addTerm(t, env, f, pAdmin, "", "mx quay", "a body of work")
	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	entries := suggestedIn(t, env, f, pAdmin, "")
	require.Len(t, entries, 1)
	card, _ := suggestedCard(t, env, f, pAdmin, entries[0])
	assert.Equal(t, appliesInWorkspace, card.Writes[0].Applies)
	assert.Equal(t, string(contextop.LevelWorkspace), card.Where.Level)
	env.editConcept(t, pAdmin, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	assert.Empty(t, suggestedIn(t, env, f, pAdmin, ""))
	card, _ = suggestedCard(t, env, f, pAdmin, entries[0])
	assert.Equal(t, keepRefusedNoChange, card.KeepRefused)
	assert.Empty(t, card.Writes)
}

// A keep that admission leaves as a suggestion, since the term applies where
// its author manages nothing, is not a second entry.
func TestSuggestedTerm_AnAnswerThatWaitsIsNotAnotherEntry(t *testing.T) {
	env, f := writerEnv(t)
	addTerm(t, env, f, pAdmin, "", "mx quay", "a body of work")
	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) { r.Definition = "where ships tie up" })
	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	_, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	require.Equal(t, deckOutcomeWaiting, out.Outcome)
	again := suggestedIn(t, env, f, pAdmin, "")
	require.Len(t, again, 1)
	assert.Equal(t, entries[0].ID, again[0].ID)
}

// The languages a suggested write adds to a concept are those it had no term to
// use in, while the reviewer may keep the write.
func TestSuggestedTerm_NamesTheLanguagesItAdds(t *testing.T) {
	env, f := writerEnv(t)
	quay, pier := addTerm(t, env, f, pAdmin, f.A, "mx quay", ""), addTerm(t, env, f, pAdmin, f.A, "mx pier", "")
	env.editConcept(t, pTranslator, f, "mx quay", func(r *UpdateConceptRequest) {
		r.Terms = append(r.Terms, approvedTerms(map[string]string{"nb": "kai"})...)
	})
	env.editConcept(t, pTranslator, f, "mx pier", func(r *UpdateConceptRequest) { r.Definition = "over water" })
	entry := suggestedIn(t, env, f, pManager, "&locale=nb")
	require.NotEmpty(t, entry)

	proj, err := env.s.ContentStore.GetProject(t.Context(), f.A)
	require.NoError(t, err)
	src, err := env.s.contextDeckSource(t.Context(), "test-ws", "test", proj, matrixAdmin)
	require.NoError(t, err)
	manages := deckReviewer{userID: matrixAdmin, perms: platauth.PermAll, person: true}
	for name, tc := range map[string]struct {
		rv       deckReviewer
		concepts []string
		want     map[suggestedLanguage]string
	}{
		"a manager":              {manages, []string{quay, pier}, map[suggestedLanguage]string{{concept: quay, locale: "nb"}: entry[0].ID}},
		"another concept":        {manages, []string{pier}, map[suggestedLanguage]string{}},
		"nobody who may keep it": {deckReviewer{userID: matrixTranslator, perms: platauth.PermTranslate, person: true}, []string{quay}, map[suggestedLanguage]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := env.s.suggestedLanguages(t.Context(), src, tc.rv, tc.concepts)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// Whatever a write changes of a concept or a term is listed on the card, or
// the card says that something more changes. The test sets every field there is,
// so one added later is covered as it is added.
func TestContextDeckWrite_AccountsForEveryField(t *testing.T) {
	// The log decides where a concept applies, whatever the write says, and
	// the time of a write is on the card.
	decided := map[string]bool{"ID": true, "ProjectID": true, "CreatedAt": true, "UpdatedAt": true, "Terms": true}
	set := func(t *testing.T, field reflect.Value) {
		t.Helper()
		switch field.Kind() {
		case reflect.String:
			field.SetString("changed")
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Map:
			field.Set(reflect.ValueOf(map[string]string{"changed": "yes"}))
		case reflect.Slice:
			field.Set(reflect.ValueOf([]string{"changed"}))
		case reflect.Pointer:
			until := time.Now()
			field.Set(reflect.ValueOf(&graph.Validity{ValidTo: &until}))
		default:
			t.Fatalf("a field of kind %s: set it here", field.Kind())
		}
	}
	base := func() termtypes.Concept {
		return termtypes.Concept{ID: "c", Definition: "a body of work", Terms: []termtypes.Term{
			{Text: "mx quay", Locale: "en", Status: model.TermApproved}, {Text: "kai", Locale: "nb", Status: model.TermApproved},
		}}
	}
	accounted := func(t *testing.T, name string, was, now termtypes.Concept) {
		t.Helper()
		listed := !reflect.DeepEqual(deckWrite(was, "en"), deckWrite(now, "en"))
		assert.True(t, listed || unlisted(was, now), "a change of %s shows nowhere", name)
		// The queue calls it a translation only when nothing else changes.
		now.Terms = append(slices.Clone(now.Terms), termtypes.Term{Text: "Kai", Locale: "de", Status: model.TermApproved})
		_, translation := addedTranslation(was, now, "en")
		assert.False(t, translation, "a change of %s beside a translation reads as a translation", name)
	}
	_, translation := addedTranslation(base(), func() termtypes.Concept {
		cp := base()
		cp.Terms = append(cp.Terms, termtypes.Term{Text: "Kai", Locale: "de", Status: model.TermApproved})
		return cp
	}(), "en")
	require.True(t, translation)
	assert.False(t, unlisted(base(), base()))

	concept := reflect.TypeFor[termtypes.Concept]()
	for i := range concept.NumField() {
		if name := concept.Field(i).Name; !decided[name] {
			cp := base()
			set(t, reflect.ValueOf(&cp).Elem().Field(i))
			accounted(t, "Concept."+name, base(), cp)
		}
	}
	term := reflect.TypeFor[termtypes.Term]()
	for i := range term.NumField() {
		cp := base()
		set(t, reflect.ValueOf(&cp.Terms[1]).Elem().Field(i))
		accounted(t, "Term."+term.Field(i).Name, base(), cp)
		// On a term the write adds, what is not listed is said too.
		added := base()
		was := base()
		was.Terms = was.Terms[:1]
		set(t, reflect.ValueOf(&added.Terms[1]).Elem().Field(i))
		plain, whole := deckWrite(base(), "en"), deckWrite(added, "en")
		assert.True(t, !reflect.DeepEqual(plain, whole) || unlisted(was, added), "Term.%s of an added term shows nowhere", term.Field(i).Name)
	}
	reordered := base()
	slices.Reverse(reordered.Terms)
	assert.True(t, unlisted(base(), reordered), "the order decides which term a language is headed by")
}

// A term added in a way nobody would call a translation is a change.
func TestAddedTranslation_IsATermToUse(t *testing.T) {
	was := termtypes.Concept{ID: "c", Terms: enTerm("mx quay")}
	for name, added := range map[string]termtypes.Term{
		"a term to avoid":        {Text: "kai", Locale: "nb", Status: model.TermForbidden},
		"a rival's name":         {Text: "kai", Locale: "nb", Status: model.TermApproved, CompetitorTerm: true},
		"in the source language": {Text: "wharf", Locale: "en-GB", Status: model.TermApproved},
	} {
		t.Run(name, func(t *testing.T) {
			now := was
			now.Terms = append(slices.Clone(was.Terms), added)
			_, ok := addedTranslation(was, now, "en")
			assert.False(t, ok)
		})
	}
}
