package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsQueued is the terms the review queue lists for who, by the term and
// the translation it asks about.
func (env *matrixEnv) termsQueued(t *testing.T, f *matrixFixture, who principalKind) []string {
	t.Helper()
	var q queueResponse
	env.ask(t, who, f, http.MethodGet, "/review/queue", nil, &q)
	out := []string{}
	for _, e := range q.Entries {
		if e.Term != nil {
			out = append(out, e.Term.Text+" "+e.Term.Translation)
		}
	}
	return out
}

// changedConcepts are the events collected that say a concept changed.
func changedConcepts(events []platev.Event) []platev.Event {
	return slices.DeleteFunc(events, func(ev platev.Event) bool {
		return ev.Type != knowledge.EventConceptUpdated && ev.Type != knowledge.EventConceptDeleted
	})
}

// A target term of a concept the whole workspace holds is written in every
// project. Somebody who manages terms in one of two projects suggests a
// wording for it, once, and turns nothing down. Somebody who manages terms in
// both sees what was suggested and decides, and the suggestion goes with the
// proposal.
func TestTermDecision_ATranslationInTwoProjects(t *testing.T) {
	for _, tc := range []struct {
		name, action, text string
		want               string
	}{
		{"kept as proposed", deckActionKeep, "", "varsel"},
		{"kept as suggested", deckActionKeep, "melding", "melding"},
		{"turned down", deckActionReject, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			logged := p.loggedOps(t, p.f)
			snapshot, stop := collectEvents(t, p.s)
			defer stop()

			card := p.card(t)
			assert.Equal(t, []string{deckActionKeep, deckActionEdit, deckActionLater}, card.Actions)
			assert.True(t, card.Suggests)
			assert.Equal(t, []string{"alert varsel"}, p.termsQueued(t, p.f, pManager))
			status, raw := p.decide(t, card, deckActionReject, "", nil)
			assert.Equal(t, http.StatusForbidden, status, raw)
			assert.Contains(t, raw, "projects where you do not manage terms")

			status, raw = p.decide(t, card, deckActionKeep, "melding", &[]string{"meldinger"})
			require.Equal(t, http.StatusOK, status, raw)
			assert.JSONEq(t, `{"outcome":"suggested"}`, raw)
			card = p.card(t)
			assert.Equal(t, []string{deckActionLater}, card.Actions)
			assert.Equal(t, keepRefusedSuggested, card.KeepRefused)
			require.Len(t, card.Translation.Suggested, 1)
			assert.True(t, card.Translation.Suggested[0].Mine)
			assert.Empty(t, p.termsQueued(t, p.f, pManager), "it asks them nothing more")
			for _, again := range []string{"", "beskjed"} {
				status, raw = p.decide(t, card, deckActionKeep, again, nil)
				assert.Equal(t, http.StatusForbidden, status, raw)
				assert.Contains(t, raw, "you already suggested a wording")
			}

			assert.Equal(t, logged, p.loggedOps(t, p.f), "no terms are written")
			assert.Empty(t, changedConcepts(snapshot()))
			_, ok := p.target(t)
			assert.False(t, ok)

			card = deckCardWhere(t, deckAs(t, p.matrixEnv, p.f, pAdmin), translationCard(p.cid, "nb"))
			assert.Equal(t, []string{deckActionKeep, deckActionEdit, deckActionReject, deckActionLater}, card.Actions)
			assert.False(t, card.Suggests)
			assert.Equal(t, "varsel", card.Translation.Proposed)
			require.Len(t, card.Translation.Suggested, 1)
			held := card.Translation.Suggested[0]
			assert.False(t, held.Mine)
			assert.Equal(t, "melding", held.Text)
			assert.Equal(t, []string{"meldinger"}, held.Forms)
			assert.WithinDuration(t, time.Now(), held.At, time.Minute)
			assert.Equal(t, []string{"alert varsel"}, p.termsQueued(t, p.f, pAdmin))

			status, raw = p.decideAs(t, pAdmin, card, tc.action, tc.text, nil)
			require.Equal(t, http.StatusOK, status, raw)
			term, _ := p.target(t)
			assert.Equal(t, tc.want, term.Text)
			rows, err := p.s.TermProposals.In(t.Context(), "test-ws")
			require.NoError(t, err)
			assert.Empty(t, rows[p.cid]["nb"].Suggested)
			for _, who := range []principalKind{pManager, pAdmin} {
				assert.Empty(t, p.termsQueued(t, p.f, who))
			}
			var list TermsSuggestionsResponse
			p.ask(t, pAdmin, p.f, http.MethodGet, "/"+p.f.A+"/terms/suggestions", nil, &list)
			assert.Empty(t, list.Suggestions)
		})
	}
}

// What a member suggests is theirs and the deciders' to read: another member
// who may only suggest is asked as if nobody had.
func TestTermDecision_ASuggestionIsShownToWhoDecides(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	revision := p.card(t).Revision
	waited, err := p.s.TermProposals.Suggest(t.Context(), "test-ws", termproposal.Pair{Concept: p.cid, Locale: "nb"}, "varsel",
		termproposal.Suggestion{User: matrixAdmin, Text: "melding", At: time.Now()})
	require.NoError(t, err)
	require.True(t, waited)
	card := p.card(t)
	assert.Empty(t, card.Translation.Suggested)
	assert.Equal(t, revision, card.Revision, "what they were asked still stands")
	assert.Contains(t, card.Actions, deckActionKeep)
	card = deckCardWhere(t, deckAs(t, p.matrixEnv, p.f, pOwner), translationCard(p.cid, "nb"))
	require.Len(t, card.Translation.Suggested, 1)
	assert.NotEqual(t, revision, card.Revision)
}

// Admission judges the write itself, whatever the card offered. A keep it
// would let stand as a suggestion only leaves nothing in the logs, and the
// proposal waits.
func TestTermDecision_AKeepAdmissionOnlySuggests(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	logged := p.loggedOps(t, p.f)
	manager, err := p.s.inboxPrincipal(t.Context(), matrixManager, &platauth.Workspace{ID: "test-ws", Role: platauth.RoleMember},
		&platstore.Project{ID: p.f.A}, inboxToken{})
	require.NoError(t, err)
	src := deckSource{project: &platstore.Project{ID: p.f.A, DefaultSourceLanguage: "en"}, wsID: "test-ws", wsSlug: "test"}
	ctx := principal.WithContext(platev.WithActor(t.Context(), matrixManager, matrixManager), manager)
	_, err = p.s.keepProposal(ctx, src, termproposal.Pair{Concept: p.cid, Locale: "nb"}, "varsel", p.card(t).BaseRevision, termWording{text: "varsel"})
	require.ErrorIs(t, err, errOnlySuggested)
	assert.Equal(t, logged, p.loggedOps(t, p.f))
	_, ok := p.target(t)
	assert.False(t, ok)
	assert.Equal(t, "varsel", p.card(t).Translation.Proposed)
}

// Whoever suggests is named in the log of events, as whoever decides is.
func TestTermDecision_ASuggestionIsRecorded(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	snapshot, stop := collectEvents(t, p.s)
	defer stop()
	status, raw := p.decide(t, p.card(t), deckActionKeep, "melding", nil)
	require.Equal(t, http.StatusOK, status, raw)
	var got []platev.Event
	require.Eventually(t, func() bool {
		got = slices.DeleteFunc(snapshot(), func(ev platev.Event) bool { return ev.Type != platev.EventContextRecorded })
		return len(got) > 0
	}, 2*time.Second, 20*time.Millisecond)
	require.Len(t, got, 1)
	assert.Equal(t, matrixManager, got[0].Actor)
	change := platev.ParseContextChange(got[0].Data)
	assert.Equal(t, platev.ContextOpPropose, change.Operation)
	assert.Equal(t, p.cid, change.ItemID)
	require.Len(t, change.Samples, 1)
	assert.Equal(t, "melding", change.Samples[0].Term)
}

// A candidate the whole workspace holds is every project's to decide.
// Somebody who manages terms in one of two projects is offered neither a keep
// nor a reject, and asking for one changes nothing.
func TestTermDecision_ACandidateInTwoProjects(t *testing.T) {
	for _, tc := range []struct {
		action string
		found  bool
	}{{deckActionKeep, true}, {deckActionReject, false}} {
		t.Run(tc.action, func(t *testing.T) {
			env, f := writerEnv(t)
			env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{
				Definition: "steps that run in order",
				Terms:      []TermInfoResponse{{Text: "Flowgraph", Locale: "en", Status: string(model.TermProposed)}},
			}, nil)
			cid := env.conceptIDWithTerm(t, "Flowgraph")
			logged := env.loggedOps(t, f)
			decide := func(who principalKind, card contextDeckCard, action string) (int, string) {
				status, raw := env.send(t, who, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", contextDeckDecideRequest{
					Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: action,
				})
				return status, string(raw)
			}

			card := conceptCard(t, deckAs(t, env, f, pManager), "Flowgraph")
			require.True(t, card.Proposed)
			assert.Equal(t, []string{deckActionLater}, card.Actions)
			assert.Equal(t, keepRefusedNoPermission, card.KeepRefused)
			assert.Empty(t, env.termsQueued(t, f, pManager))
			for _, action := range []string{deckActionKeep, deckActionReject} {
				status, raw := decide(pManager, card, action)
				assert.Equal(t, http.StatusForbidden, status, raw)
				assert.Contains(t, raw, "projects where you do not manage terms")
			}
			assert.Equal(t, logged, env.loggedOps(t, f), "nothing is recorded")
			project, err := env.s.ContentStore.GetProject(t.Context(), f.A)
			require.NoError(t, err)
			assert.Empty(t, termcandidate.Rejected(project.Properties))

			assert.Equal(t, []string{"Flowgraph "}, env.termsQueued(t, f, pOwner))
			card = conceptCard(t, deckAs(t, env, f, pOwner), "Flowgraph")
			assert.Contains(t, card.Actions, deckActionReject)
			status, raw := decide(pOwner, card, tc.action)
			require.Equal(t, http.StatusOK, status, raw)
			_, _, found := env.conceptRow(t, cid)
			assert.Equal(t, tc.found, found)
		})
	}
}

// Wording a member suggested is not the reader's own when they keep it, and
// what they add to it is. Under separation of duties that decides whether a
// second person has to look at the keep.
func TestDecideRequest_WordingAMemberSuggested(t *testing.T) {
	card := &contextDeckTranslation{Proposed: "varsel", Forms: []string{"varsler"}, Locale: "nb", Suggested: []contextDeckSuggestion{
		{Text: "melding", Forms: []string{"meldinger"}}, {Text: "beskjed", Mine: true},
	}}
	for _, tc := range []struct {
		name string
		req  contextDeckDecideRequest
		own  bool
	}{
		{"as proposed", contextDeckDecideRequest{}, false},
		{"as suggested", contextDeckDecideRequest{Text: "melding", Forms: &[]string{"meldinger"}}, false},
		{"as suggested, without its forms", contextDeckDecideRequest{Text: "melding"}, false},
		{"as suggested, with another form", contextDeckDecideRequest{Text: "melding", Forms: &[]string{"meldingene"}}, true},
		{"as the reader suggested", contextDeckDecideRequest{Text: "beskjed"}, true},
		{"in the reader's words", contextDeckDecideRequest{Text: "alarm"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.own, tc.req.wording(card).own) })
	}
}

// What the decider answers is what admission does with the write: it says
// "decides" exactly where the write takes effect.
func TestTermDecider_AgreesWithAdmission(t *testing.T) {
	env, f := writerEnv(t)
	opened, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	tb, ok := opened.(*sqlterms.PostgresStore)
	require.True(t, ok)
	at := func(user string, role platauth.Role) func(string) (principal.Principal, error) {
		return func(projectID string) (principal.Principal, error) {
			return env.s.inboxPrincipal(t.Context(), user, &platauth.Workspace{ID: "test-ws", Role: role}, &platstore.Project{ID: projectID}, inboxToken{})
		}
	}
	// everywhere is the user's principal on project A as a request carries it
	// to admission, with their standing in the other project.
	everywhere := func(at func(string) (principal.Principal, error)) context.Context {
		p, err := at(f.A)
		require.NoError(t, err)
		other, err := at(f.B)
		require.NoError(t, err)
		p.Elsewhere = map[string]platauth.Permission{f.A: p.Project, f.B: other.Project}
		return principal.WithContext(platev.WithActor(t.Context(), p.UserID, p.UserID), p)
	}
	owner := everywhere(at(matrixOwner, platauth.RoleOwner))
	errUndo := errors.New("undo")
	// both manages terms in every project there is, and not in the workspace.
	const both = "mx-both"
	memberToken(t, env.s, both, platauth.RoleMember)
	for _, id := range []string{f.A, f.B} {
		grantProjectRole(t, env.s, "test-ws", id, both, "project-admin", nil)
	}

	for who, reader := range map[string]func(string) (principal.Principal, error){
		"owner":      at(matrixOwner, platauth.RoleOwner),
		"admin":      at(matrixAdmin, platauth.RoleAdmin),
		"manager":    at(matrixManager, platauth.RoleMember),
		"both":       at(both, platauth.RoleMember),
		"translator": at(matrixTranslator, platauth.RoleMember),
	} {
		for where, limits := range map[string][]string{"one project": {f.A}, "both projects": {f.A, f.B}, "the workspace": nil} {
			for _, status := range []model.TermStatus{model.TermProposed, model.TermApproved} {
				t.Run(who+"/"+where+"/"+string(status), func(t *testing.T) {
					cp := termtypes.Concept{ID: id.New(), Terms: []termtypes.Term{{Text: "alert", Locale: "en", Status: status}}}
					if limits != nil {
						termscope.Limit(&cp, limits...)
					}
					require.NoError(t, tb.AddConcept(owner, cp))
					cp, rev, _, err := tb.GetConceptAt(t.Context(), cp.ID)
					require.NoError(t, err)
					may, err := env.s.newTermDecider(t.Context(), "test-ws", reader).may(t.Context(), f.A, "en", cp)
					require.NoError(t, err)

					candidate := termcandidate.IsCandidate(cp, "en")
					assert.Equal(t, status == model.TermProposed, candidate)
					if candidate {
						termcandidate.PromoteAvoiding(&cp, "en", "")
						if termscope.Workspace(cp) {
							termscope.Limit(&cp, f.A)
						}
					} else {
						termcandidate.KeepTranslation(&cp, "nb", "varsel", nil)
					}
					ctx, out := termslog.WithOutcome(everywhere(reader))
					err = tb.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
						if _, err := bound.UpdateConcept(ctx, cp, "", rev); err != nil {
							return err
						}
						return errUndo
					})
					takesEffect := errors.Is(err, errUndo) && !out.Suggested()
					assert.Equal(t, takesEffect, may == termDecides, "%v, suggested %v", err, out.Suggested())
					decides := map[string]bool{
						"owner": true, "admin": true, "manager": where == "one project", "both": where != "the workspace" || !candidate,
					}
					assert.Equal(t, decides[who], takesEffect)
				})
			}
		}
	}
}
