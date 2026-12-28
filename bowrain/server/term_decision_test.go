package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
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
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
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
			assert.Contains(t, raw, "also applies where you do not manage terms")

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
	manager, err := principalsOf(t, p.s, matrixManager, platauth.RoleMember)(p.f.A)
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
				assert.Contains(t, raw, "also applies where you do not manage terms")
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

// acmeRegion is the region of one brand.
var acmeRegion = platauth.CoordinateFilter{"brand": "acme"}

// manages gives a user the project-admin role on a project, over the whole of
// it or in one region.
func (env *matrixEnv) manages(t *testing.T, user, projectID string, region platauth.CoordinateFilter) {
	t.Helper()
	setPlan(t, env.s, "test-ws", billing.PlanTeam) // which rights in one region need
	_ = env.s.AuthStore.RemoveProjectMember(t.Context(), projectID, user, nil, nil)
	require.NoError(t, env.s.AuthStore.AddProjectMember(t.Context(), &platauth.ProjectMembership{
		ProjectID: projectID, UserID: user, RoleID: roleIDNamed(t, env.s, "test-ws", "project-admin"), WorkspaceID: "test-ws", Coordinates: region,
	}))
}

// asOwner is the context of a write to the terms store by the owner.
func (p *proposedOn) asOwner(t *testing.T) context.Context {
	t.Helper()
	owner, err := principalsOf(t, p.s, matrixOwner, platauth.RoleOwner)(p.f.A)
	require.NoError(t, err)
	return principal.WithContext(platev.WithActor(t.Context(), owner.UserID, owner.UserID), owner)
}

// scopeTo puts the concept at a point.
func (p *proposedOn) scopeTo(t *testing.T, point platauth.CoordinateFilter) {
	t.Helper()
	cp, rev, _, err := p.tb.GetConceptAt(t.Context(), p.cid)
	require.NoError(t, err)
	cp.ScopeToPoint("", point)
	_, err = p.tb.UpdateConcept(p.asOwner(t), cp, "", rev)
	require.NoError(t, err)
}

// A member whose rights are limited to a region in one of the projects a term
// applies in suggests a wording for it, in the deck, the queue and the
// decision alike. Holding the region of the term in each of them decides.
func TestTermDecision_ALimitToARegion(t *testing.T) {
	for _, tc := range []struct {
		name string
		// a and b are the regions the manager holds in the two projects, and
		// point the coordinates of the concept.
		a, b, point platauth.CoordinateFilter
		decides     bool
	}{
		{"no limit in either", nil, nil, nil, true},
		{"limited in the other project", nil, acmeRegion, nil, false},
		{"limited in this project", acmeRegion, nil, nil, false},
		{"the same region in both, for a term of it", acmeRegion, acmeRegion, acmeRegion, true},
		{"the same region in both, for a term of another", acmeRegion, acmeRegion, platauth.CoordinateFilter{"brand": "globex"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, tc.point)
			p.manages(t, matrixManager, p.f.A, tc.a)
			p.manages(t, matrixManager, p.f.B, tc.b)

			card := p.card(t)
			assert.Equal(t, !tc.decides, card.Suggests)
			assert.Equal(t, tc.decides, slices.Contains(card.Actions, deckActionReject))
			assert.Equal(t, []string{"alert varsel"}, p.termsQueued(t, p.f, pManager))
			if !tc.decides {
				status, raw := p.decide(t, card, deckActionReject, "", nil)
				assert.Equal(t, http.StatusForbidden, status, raw)
			}
			status, raw := p.decide(t, card, deckActionKeep, "", nil)
			require.Equal(t, http.StatusOK, status, raw)
			_, written := p.target(t)
			assert.Equal(t, tc.decides, written)
			assert.Empty(t, p.termsQueued(t, p.f, pManager))
			rows, err := p.s.TermProposals.In(t.Context(), "test-ws")
			require.NoError(t, err)
			assert.Equal(t, !tc.decides, len(rows[p.cid]["nb"].Suggested) == 1)
		})
	}
}

// principalsOf is a member of the test workspace on each of its projects.
func principalsOf(t *testing.T, s *Server, user string, role platauth.Role) func(projectID string) (principal.Principal, error) {
	t.Helper()
	at, err := s.inboxPrincipals(t.Context(), user, &platauth.Workspace{ID: "test-ws", Role: role}, inboxToken{})
	require.NoError(t, err)
	return at
}

// projectReads counts what the permission reads of one project ask of the
// store.
type projectReads struct {
	auth.AuthStore
	n int
}

func (r *projectReads) ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error) {
	r.n++
	return r.AuthStore.ResolveProjectPermissions(ctx, projectID, userID)
}

// A term that applies everywhere asks for its reader's rights in every project
// of the workspace. They are read together, so the reads of a page do not grow
// with the projects.
func TestTermDecider_ReadsTheProjectsTogether(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	reads := &projectReads{AuthStore: p.s.AuthStore}
	p.s.AuthStore = reads
	count := func(path string) int {
		t.Helper()
		reads.n = 0
		status, raw := p.send(t, pManager, p.f, http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, status, "%s: %s", path, raw)
		return reads.n
	}
	pages := []string{
		"/api/v1/test/" + p.f.A + "/context/deck", "/api/v1/test/review/queue",
		"/api/v1/test/" + p.f.A + "/review/plan", "/api/v1/auth/me/review",
	}
	before := map[string]int{}
	for _, page := range pages {
		before[page] = count(page)
	}
	for i := range 6 {
		boundProject(t, p.cs, fmt.Sprintf("mx-more-%d", i), workspace.ProjectKey(project.NewID()))
	}
	for _, page := range pages {
		assert.Equal(t, before[page], count(page), page)
	}
}

// What the decider answers is what admission does with the write: it says
// "decides" exactly where the write takes effect. Both ask for the author's
// permission in each project the term applies in, and for the region it reaches
// there.
func TestTermDecider_AgreesWithAdmission(t *testing.T) {
	env, f := writerEnv(t)
	opened, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	tb, ok := opened.(*sqlterms.PostgresStore)
	require.True(t, ok)
	at := func(user string, role platauth.Role) func(string) (principal.Principal, error) {
		return principalsOf(t, env.s, user, role)
	}
	// everywhere is the user's principal on project A as a request carries it
	// to admission, with their standing in the other project.
	everywhere := func(at func(string) (principal.Principal, error)) context.Context {
		p, err := at(f.A)
		require.NoError(t, err)
		p, err = p.InProjects([]string{f.A, f.B}, at)
		require.NoError(t, err)
		return principal.WithContext(platev.WithActor(t.Context(), p.UserID, p.UserID), p)
	}
	owner := everywhere(at(matrixOwner, platauth.RoleOwner))
	errUndo := errors.New("undo")
	// These manage terms in every project there is, and not in the workspace.
	const both, limitedThere, limitedHere, sameRegion = "mx-both", "mx-limited-there", "mx-limited-here", "mx-same-region"
	for user, region := range map[string][2]platauth.CoordinateFilter{
		both: {}, limitedThere: {nil, acmeRegion}, limitedHere: {acmeRegion, nil}, sameRegion: {acmeRegion, acmeRegion},
	} {
		memberToken(t, env.s, user, platauth.RoleMember)
		env.manages(t, user, f.A, region[0])
		env.manages(t, user, f.B, region[1])
	}

	for who, reader := range map[string]func(string) (principal.Principal, error){
		"owner":      at(matrixOwner, platauth.RoleOwner),
		"admin":      at(matrixAdmin, platauth.RoleAdmin),
		"manager":    at(matrixManager, platauth.RoleMember),
		"translator": at(matrixTranslator, platauth.RoleMember),
		both:         at(both, platauth.RoleMember),
		limitedThere: at(limitedThere, platauth.RoleMember),
		limitedHere:  at(limitedHere, platauth.RoleMember),
		sameRegion:   at(sameRegion, platauth.RoleMember),
	} {
		for where, limits := range map[string][]string{"one project": {f.A}, "both projects": {f.A, f.B}, "the workspace": nil} {
			for _, point := range []platauth.CoordinateFilter{nil, acmeRegion} {
				for _, status := range []model.TermStatus{model.TermProposed, model.TermApproved} {
					t.Run(who+"/"+where+"/"+point.String()+"/"+string(status), func(t *testing.T) {
						cp := termtypes.Concept{ID: id.New(), Terms: []termtypes.Term{{Text: "alert", Locale: "en", Status: status}}}
						if limits != nil {
							termscope.Limit(&cp, limits...)
						}
						if point != nil {
							cp.ScopeToPoint("", point)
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
						inProjects := where != "the workspace" || !candidate
						permitted := map[string]bool{
							"owner": true, "admin": true, "manager": where == "one project",
							both: inProjects, limitedThere: inProjects, limitedHere: inProjects, sameRegion: inProjects,
						}
						beyond := point == nil && (who == limitedHere || who == sameRegion || who == limitedThere && where != "one project")
						assert.Equal(t, permitted[who] && !beyond, takesEffect, "%v, suggested %v", err, out.Suggested())
						assert.Equal(t, takesEffect, may == termDecides)
						if beyond {
							assert.Equal(t, termSuggests, may)
						}
					})
				}
			}
		}
	}
}
