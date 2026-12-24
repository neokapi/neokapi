package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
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
	env.ask(t, p, f, http.MethodPost, "/"+f.A+"/context/deck/decide", contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, Action: action}, &out)
	return card, out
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
		contextDeckDecideRequest{Item: entries[0].Term.Item, Revision: entries[0].ID, Action: deckActionKeep})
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
		Definition: "a body of work", Terms: []contextDeckConceptTerm{{Text: "mx quay", Locale: "en", Status: "approved"}},
	}, card.Writes[0].Was)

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
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: put("quay", "pier", "jetty")}))
	require.Less(t, env.commitOps(t, pTranslator, f, f.A, "mxtranslator", op), 300)

	entries := suggestedIn(t, env, f, pManager, "")
	require.Len(t, entries, 1)
	assert.Equal(t, 2, entries[0].Term.More)
	card, out := answerSuggested(t, env, f, pManager, entries[0], deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Len(t, card.Writes, 3)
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
