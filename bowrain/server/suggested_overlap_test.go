package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// asked is what every surface asks who about the terms: the entries of the
// review queue, each as the term, its translation and whether a member
// suggested it, the languages of the proposals in the deck of project A, and
// how many of the project's items the inbox and the plan count.
type asked struct {
	queue       []string
	deck        []string
	inbox, plan int
}

func (p *proposedOn) asks(t *testing.T, who principalKind) asked {
	t.Helper()
	var out asked
	var q queueResponse
	p.ask(t, who, p.f, http.MethodGet, "/review/queue?limit=200", nil, &q)
	for _, e := range q.Entries {
		if e.Term == nil {
			continue
		}
		by := "the server"
		if e.Term.Item.Kind == contextop.ItemOp {
			by = "a member"
		}
		out.queue = append(out.queue, fmt.Sprintf("%s: %s, by %s", e.Term.Text, e.Term.Translation, by))
	}
	slices.Sort(out.queue)
	for _, card := range deckAs(t, p.matrixEnv, p.f, who).Cards {
		if card.Kind == deckKindTermTranslation {
			out.deck = append(out.deck, card.Language)
		}
	}
	slices.Sort(out.deck)
	var inbox reviewInboxResponse
	status, raw := p.send(t, who, p.f, http.MethodGet, "/api/v1/auth/me/review", nil)
	require.Equal(t, http.StatusOK, status, "%s", raw)
	require.NoError(t, json.Unmarshal(raw, &inbox))
	for _, e := range inbox.Context {
		if e.Project == p.f.A {
			out.inbox = e.ByKind[deckKindTermTranslation]
		}
	}
	var plan reviewPlanResponse
	p.ask(t, who, p.f, http.MethodGet, "/"+p.f.A+"/review/plan", nil, &plan)
	out.plan = plan.Context.ByKind[deckKindTermTranslation]
	return out
}

// suggestTranslation has who, whose writes of terms stand as suggestions, write
// a term of the concept in Norwegian.
func (p *proposedOn) suggestTranslation(t *testing.T, who principalKind, text string) {
	t.Helper()
	p.editConcept(t, who, p.f, "alert", func(c *termtypes.Concept) {
		c.Terms = append(c.Terms, termtypes.Term{Text: text, Locale: "nb", Status: model.TermApproved})
	})
}

// A language that a member's suggestion adds to a term is asked about once:
// the server's proposal for it is on no surface while the suggestion waits,
// whichever came first. Its proposals in other languages stay, and it comes
// back when the suggestion is dropped.
func TestProposedTerm_OneCardForALanguage(t *testing.T) {
	proposals := asked{queue: []string{"alert: Warnung, by the server", "alert: varsel, by the server"}, deck: []string{"de", "nb"}, inbox: 2, plan: 2}
	suggestion := asked{queue: []string{"alert: Warnung, by the server", "alert: alarm, by a member"}, deck: []string{"de"}, inbox: 1, plan: 1}
	for _, first := range []string{"the proposal", "the suggestion"} {
		for _, action := range []string{deckActionReject, deckActionKeep} {
			t.Run(first+" first/"+action, func(t *testing.T) {
				p := proposedTermOn(t, platauth.SoDOff)
				proposeTranslation(t, p.s, "test-ws", p.cid, "de", "Warnung")
				require.Equal(t, proposals, p.asks(t, pManager))
				card := p.card(t)
				if first == "the suggestion" {
					taken, err := termproposal.Take(t.Context(), p.cs.DB(), "test-ws", termproposal.Pair{Concept: p.cid, Locale: "nb"}, "varsel")
					require.NoError(t, err)
					require.True(t, taken)
				}
				p.suggestTranslation(t, pTranslator, "alarm")
				if first == "the suggestion" {
					proposeTranslation(t, p.s, "test-ws", p.cid, "nb", "varsel", "varsler", "varselet")
				}
				assert.Equal(t, suggestion, p.asks(t, pManager))
				status, raw := p.decide(t, card, deckActionKeep, "", nil)
				assert.Equal(t, http.StatusConflict, status, raw)
				assert.Contains(t, raw, deckCodeNotPending)

				entries := suggestedIn(t, p.matrixEnv, p.f, pManager, "")
				require.Len(t, entries, 1)
				answerSuggested(t, p.matrixEnv, p.f, pManager, entries[0], action)
				term, _ := p.target(t)
				if action == deckActionReject {
					assert.Empty(t, term.Text)
					assert.Equal(t, proposals, p.asks(t, pManager))
					return
				}
				assert.Equal(t, "alarm", term.Text)
				assert.Equal(t, asked{queue: []string{"alert: Warnung, by the server"}, deck: []string{"de"}, inbox: 1, plan: 1}, p.asks(t, pManager))
			})
		}
	}
}

// A suggestion the reader cannot keep hides nothing: the server's proposal is
// then the one way to decide the term.
func TestProposedTerm_StaysWhileTheSuggestionCannotBeKept(t *testing.T) {
	proposal := "alert: varsel, by the server"
	t.Run("it changes a term of another project", func(t *testing.T) {
		p := proposedTermOn(t, platauth.SoDOff)
		other := addTerm(t, p.matrixEnv, p.f, pAdmin, p.f.B, "mx pier", "")
		cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
		require.NoError(t, err)
		cp.Terms = append(cp.Terms, termtypes.Term{Text: "alarm", Locale: "nb", Status: model.TermApproved})
		suggestWrite(t, p.matrixEnv, p.f, pTranslator, projector.TermsChange{PutConcepts: []termtypes.Concept{cp, {ID: other, Terms: enTerm("mx jetty")}}})
		entries := suggestedIn(t, p.matrixEnv, p.f, pAdmin, "")
		require.Len(t, entries, 1)
		card, _ := suggestedCard(t, p.matrixEnv, p.f, pAdmin, entries[0])
		require.Equal(t, keepRefusedOtherProject, card.KeepRefused)
		got := p.asks(t, pAdmin)
		assert.Contains(t, got.queue, proposal)
		assert.Equal(t, []string{"nb"}, got.deck)
	})
	t.Run("the term applies where the reader manages none", func(t *testing.T) {
		p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
		p.suggestTranslation(t, pTranslator, "alarm")
		assert.Equal(t, asked{queue: []string{proposal}, deck: []string{"nb"}}, p.asks(t, pManager), "they suggest a wording for the proposal")
		got := p.asks(t, pAdmin)
		assert.NotContains(t, got.queue, proposal)
		assert.Contains(t, got.queue, "alert: alarm, by a member")
		assert.Empty(t, got.deck)
	})
	t.Run("the reader checked it, and a peer decides", func(t *testing.T) {
		p := proposedTermOn(t, platauth.SoDBlock)
		p.suggestTranslation(t, pTool, "alarm")
		entries := suggestedIn(t, p.matrixEnv, p.f, pOwner, "")
		require.Len(t, entries, 1)
		assert.NotContains(t, p.asks(t, pOwner).queue, proposal)
		_, out := answerSuggested(t, p.matrixEnv, p.f, pOwner, entries[0], deckActionKeep)
		require.Equal(t, deckOutcomeSelfReviewed, out.Outcome)
		assert.Contains(t, p.asks(t, pOwner).queue, proposal)
		assert.NotContains(t, p.asks(t, pAdmin).queue, proposal, "the peer decides the suggestion")
	})
}

// A term says how a word of the source language is translated. In a project
// written in a language the concept has no term in, it says nothing, and the
// server's proposal gives way to the suggestion in the other project.
func TestProposedTerm_OneCardWhereASourceLanguageDiffers(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("the first project %v", first), func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			french := min(p.f.A, p.f.B)
			if !first {
				french = max(p.f.A, p.f.B)
			}
			proj, err := p.s.ContentStore.GetProject(t.Context(), french)
			require.NoError(t, err)
			proj.DefaultSourceLanguage = "fr"
			require.NoError(t, p.s.ContentStore.UpdateProject(t.Context(), proj))
			require.Equal(t, []string{"varsel"}, p.proposedNow(t, pAdmin))
			p.suggestTranslation(t, pTranslator, "alarm")
			assert.Empty(t, p.proposedNow(t, pAdmin))
			assert.Len(t, p.suggestedAcross(t, pAdmin, ""), 1)
		})
	}
}

// A keep of a suggested term is offered where it takes effect: to whoever
// manages terms in each project the term applies in, and in the region it sits
// in. A drop is offered to whoever manages the term in each project whose log
// holds the suggestion: a push brings it to one log alone. To anybody else the
// card offers no answer, and the queue does not list it.
func TestSuggestedTerm_IsDecidedByWhoeverDecidesTheTerm(t *testing.T) {
	globex := platauth.CoordinateFilter{"brand": "globex"}
	for _, tc := range []struct {
		name string
		// a and b are the regions the manager holds in the two projects. They
		// manage nothing in the second where none is given.
		a       platauth.CoordinateFilter
		b       *platauth.CoordinateFilter
		point   platauth.CoordinateFilter
		pushed  bool
		offered []string
		refused string
	}{
		{"terms of one of the projects", nil, nil, nil, false, []string{deckActionLater}, keepRefusedElsewhere},
		{"terms of one of the projects, pushed to its log", nil, nil, nil, true, []string{deckActionReject, deckActionLater}, keepRefusedElsewhere},
		{"terms of both", nil, &platauth.CoordinateFilter{}, nil, false, []string{deckActionKeep, deckActionReject, deckActionLater}, ""},
		{"the region of the term in both", acmeRegion, &acmeRegion, acmeRegion, false, []string{deckActionKeep, deckActionReject, deckActionLater}, ""},
		{"the region of the term in one of them", acmeRegion, &globex, acmeRegion, false, []string{deckActionLater}, keepRefusedElsewhere},
		{"the region of the term in one of them, pushed to its log", acmeRegion, &globex, acmeRegion, true, []string{deckActionReject, deckActionLater}, keepRefusedElsewhere},
		{"another region", globex, &globex, acmeRegion, false, []string{deckActionLater}, keepRefusedNoPermission},
		{"a region, and the term in none", acmeRegion, &acmeRegion, nil, false, []string{deckActionLater}, keepRefusedNoPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, tc.point)
			p.manages(t, matrixManager, p.f.A, tc.a)
			if tc.b != nil {
				p.manages(t, matrixManager, p.f.B, *tc.b)
			}
			if tc.pushed {
				p.warnsEarly(t, pTranslator)
			} else {
				p.editConcept(t, pTranslator, p.f, "alert", func(c *termtypes.Concept) { c.Definition = "a sentence that warns early" })
			}
			entry := suggestedIn(t, p.matrixEnv, p.f, pAdmin, "")
			require.Len(t, entry, 1)

			card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entry[0])
			assert.Equal(t, tc.offered, card.Actions)
			assert.Equal(t, tc.refused, card.KeepRefused)
			listed := suggestedIn(t, p.matrixEnv, p.f, pManager, "")
			assert.Equal(t, len(tc.offered) > 1, len(listed) == 1)
			if tc.refused != "" {
				refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, deckActionKeep), http.StatusForbidden, deckCodeNotOffered)
				return
			}
			_, out := answerSuggested(t, p.matrixEnv, p.f, pManager, entry[0], deckActionKeep)
			assert.Equal(t, deckOutcomeKept, out.Outcome)
			cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
			require.NoError(t, err)
			assert.Equal(t, "a sentence that warns early", cp.Definition)
		})
	}
}

// A suggestion can outlast a term it names, which then has no place left to
// ask about. It counts as the whole project, beside a term whose region is
// known and on its own: whoever manages the project's terms without a limit
// decides it, and a member limited to a region neither finds it in the queue
// nor decides it.
func TestSuggestedTerm_ATermThatIsGoneCountsAsTheWholeProject(t *testing.T) {
	for _, limited := range []bool{false, true} {
		for name, beside := range map[string]bool{"beside one of the region": true, "on its own": false} {
			t.Run(fmt.Sprintf("%s/limited %v", name, limited), func(t *testing.T) {
				p := proposedTermOn(t, platauth.SoDOff)
				p.scopeTo(t, acmeRegion)
				idea := termtypes.Concept{ID: "mx-idea", ProjectID: p.f.A, Terms: enTerm("mx jetty")}
				idea.ScopeToPoint("", acmeRegion)
				suggestWrite(t, p.matrixEnv, p.f, pTranslator, projector.TermsChange{PutConcepts: []termtypes.Concept{idea}})
				var region platauth.CoordinateFilter
				if limited {
					region = acmeRegion
				}
				p.manages(t, matrixManager, p.f.A, region)
				require.Len(t, suggestedIn(t, p.matrixEnv, p.f, pManager, ""), 1, "the term is suggested in the region")

				change := projector.TermsChange{DeleteConcepts: []string{idea.ID}}
				if beside {
					cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
					require.NoError(t, err)
					cp.Definition = "a sentence that warns early"
					change.PutConcepts = []termtypes.Concept{cp}
				}
				op := suggestWrite(t, p.matrixEnv, p.f, pTranslator, change)
				entry := queueEntry{ID: op, Term: &queueTerm{Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: op}}}
				listed := slices.ContainsFunc(suggestedIn(t, p.matrixEnv, p.f, pManager, ""), func(e queueEntry) bool { return e.ID == op })
				assert.Equal(t, beside && !limited, listed, "one that changes nothing is in nobody's queue")
				card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entry)
				if limited {
					assert.Equal(t, []string{deckActionLater}, card.Actions)
					for _, action := range []string{deckActionKeep, deckActionReject} {
						refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, action), http.StatusForbidden, deckCodeNotOffered)
					}
					return
				}
				assert.Equal(t, beside, slices.Contains(card.Actions, deckActionKeep), "a keep of nothing is not offered")
				_, out := answerSuggested(t, p.matrixEnv, p.f, pManager, entry, deckActionReject)
				assert.Equal(t, deckOutcomeDropped, out.Outcome)
			})
		}
	}
}

// suggestedAcross is the entries of the queue for terms somebody suggested, by
// the project each stands under. project narrows the queue to one.
func (p *proposedOn) suggestedAcross(t *testing.T, who principalKind, project string) []string {
	t.Helper()
	var q queueResponse
	p.ask(t, who, p.f, http.MethodGet, "/review/queue?limit=200&project="+project, nil, &q)
	var out []string
	for _, e := range ofKind(q, queueSuggestion) {
		if e.Term != nil && e.Term.Item.Kind == contextop.ItemOp {
			out = append(out, e.Project)
		}
	}
	return out
}

// openIn is the suggestions that wait for an answer in a project's log.
func (p *proposedOn) openIn(t *testing.T, project string) []string {
	t.Helper()
	ops, _, err := p.s.projectSuggestions(t.Context(), project)
	require.NoError(t, err)
	var out []string
	for _, op := range ops {
		out = append(out, op.ID)
	}
	return out
}

// proposedNow is the wordings the server proposes in the queue who reads.
func (p *proposedOn) proposedNow(t *testing.T, who principalKind) []string {
	t.Helper()
	var q queueResponse
	p.ask(t, who, p.f, http.MethodGet, "/review/queue?limit=200", nil, &q)
	var out []string
	for _, e := range ofKind(q, queueSuggestion) {
		if e.Term != nil && e.Term.Item.Kind == itemTermProposal {
			out = append(out, e.Term.Translation)
		}
	}
	return out
}

// A term of the whole workspace is suggested in the log of every project, and
// is one entry of the queue all the same. One answer settles it in each log.
func TestSuggestedTerm_ThatSeveralLogsHoldIsOneEntry(t *testing.T) {
	for _, tc := range []struct {
		action, outcome string
		proposed        []string
		terms           []string
	}{
		{deckActionReject, deckOutcomeDropped, []string{"varsel"}, []string{"alert"}},
		{deckActionKeep, deckOutcomeKept, nil, []string{"alert", "alarm"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.editConcept(t, pTranslator, p.f, "alert", func(c *termtypes.Concept) {
				c.Terms = append(c.Terms, termtypes.Term{Text: "alarm", Locale: "nb", Status: model.TermApproved})
			})
			for _, project := range []string{p.f.A, p.f.B} {
				require.Len(t, p.openIn(t, project), 1)
				assert.Equal(t, []string{project}, p.suggestedAcross(t, pAdmin, project), "the queue of one project holds it")
			}
			assert.Len(t, p.suggestedAcross(t, pAdmin, ""), 1)
			assert.Empty(t, p.proposedNow(t, pAdmin))

			assert.Empty(t, p.suggestedAcross(t, pManager, ""), "who manages terms in one project does not answer for the other")
			assert.Equal(t, []string{"varsel"}, p.proposedNow(t, pManager))

			entry := suggestedIn(t, p.matrixEnv, p.f, pAdmin, "")[0]
			_, out := answerSuggested(t, p.matrixEnv, p.f, pAdmin, entry, tc.action)
			assert.Equal(t, tc.outcome, out.Outcome)
			for _, project := range []string{p.f.A, p.f.B} {
				assert.Empty(t, p.openIn(t, project), "it is settled in the log of each project")
			}
			assert.Empty(t, p.suggestedAcross(t, pAdmin, ""))
			assert.Equal(t, tc.proposed, p.proposedNow(t, pAdmin))
			cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
			require.NoError(t, err)
			var texts []string
			for _, term := range cp.Terms {
				texts = append(texts, term.Text)
			}
			assert.ElementsMatch(t, tc.terms, texts)
		})
	}
}

// Both routes that answer a suggestion ask the same: whoever manages the terms
// of each project whose log holds it decides it. Nobody else's answer does, on
// either. The card offers them none, and the keep and drop routes record theirs
// as a suggestion.
func TestSuggestedTerm_BothRoutesAskTheSame(t *testing.T) {
	for _, older := range []bool{false, true} {
		for _, action := range []string{deckActionKeep, deckActionReject} {
			t.Run(fmt.Sprintf("%s/older route %v", action, older), func(t *testing.T) {
				p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
				op := p.suggestedEverywhere(t, pTool)
				answer := func(who principalKind) (int, string) {
					if older {
						route := map[string]string{deckActionKeep: "keep", deckActionReject: "drop"}[action]
						status, raw := p.send(t, who, p.f, http.MethodPost, "/api/v1/test/"+p.f.A+"/terms/suggestions/"+op+"/"+route, nil)
						return status, string(raw)
					}
					card, _ := suggestedCard(t, p.matrixEnv, p.f, who, entryOf(op))
					status, raw := p.send(t, who, p.f, http.MethodPost, "/api/v1/test/"+p.f.A+"/context/deck/decide", answerTo(card, action))
					return status, string(raw)
				}
				for who, why := range map[principalKind]string{pManager: keepRefusedElsewhere, pTranslator: keepRefusedNoPermission} {
					status, raw := answer(who)
					if older {
						assert.Equal(t, http.StatusAccepted, status, raw)
					} else {
						assert.Equal(t, http.StatusForbidden, status, raw)
						assert.Contains(t, raw, deckCodeNotOffered)
					}
					for _, project := range []string{p.f.A, p.f.B} {
						assert.Contains(t, p.openIn(t, project), op, "it is not decided")
						assert.Len(t, p.suggestedAcross(t, pAdmin, project), 1)
					}
					card, _ := suggestedCard(t, p.matrixEnv, p.f, who, entryOf(op))
					assert.Equal(t, why, card.KeepRefused)
				}
				status, raw := answer(pAdmin)
				assert.Less(t, status, 300, raw)
				for _, project := range []string{p.f.A, p.f.B} {
					assert.Empty(t, p.openIn(t, project))
				}
			})
		}
	}
}

// suggestedEverywhere suggests a translation of the term alert, which applies in
// the whole workspace, and returns the suggestion's id. The logs of projects A
// and B hold it.
func (p *proposedOn) suggestedEverywhere(t *testing.T, by principalKind) string {
	t.Helper()
	p.editConcept(t, by, p.f, "alert", func(c *termtypes.Concept) {
		c.Terms = append(c.Terms, termtypes.Term{Text: "alarm", Locale: "nb", Status: model.TermApproved})
	})
	open := p.openIn(t, p.f.A)
	require.Len(t, open, 1)
	require.Equal(t, open, p.openIn(t, p.f.B))
	return open[0]
}

// A checkout of one project answers for every project whose log holds the
// suggestion.
func TestSuggestedTerm_APushedAnswerSettlesEveryLog(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	op := p.suggestedEverywhere(t, pTranslator)
	require.Less(t, p.commitOps(t, pAdmin, p.f, p.f.A, "mxanswers", p.dropOf(t, op)), 300)
	for _, project := range []string{p.f.A, p.f.B, ""} {
		assert.Empty(t, p.suggestedAcross(t, pAdmin, project), project)
	}
	assert.Empty(t, p.openIn(t, p.f.A))
	assert.Empty(t, p.openIn(t, p.f.B))
}

// The log of one project can hold an answer alone: a server that recorded one
// per suggestion wrote it so. It settles the suggestion in that log. The others
// stay open, for whoever may answer in all of theirs.
func TestSuggestedTerm_AnAnswerInOneLogLeavesTheOthersOpen(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  func(t *testing.T, p *proposedOn, drop workspace.Op)
		settles bool
	}{
		"recorded there alone": {func(t *testing.T, p *proposedOn, drop workspace.Op) {
			p.logWrite(t, p.f, platstore.Pusher{UserID: matrixAdmin}, drop)
		}, true},
		// The answer of a member who may not give it waits beside it.
		"pushed by who manages that one": {func(t *testing.T, p *proposedOn, drop workspace.Op) {
			require.Less(t, p.commitOps(t, pManager, p.f, p.f.A, "mxanswers", drop), 300)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			op := p.suggestedEverywhere(t, pTranslator)
			tc.answer(t, p, p.dropOf(t, op))

			inA := []string{op}
			if tc.settles {
				inA = nil
			}
			assert.Len(t, p.suggestedAcross(t, pAdmin, p.f.A), len(inA))
			assert.Equal(t, len(inA) > 0, slices.Contains(p.openIn(t, p.f.A), op))
			assert.Equal(t, []string{op}, p.openIn(t, p.f.B))
			assert.Len(t, p.suggestedAcross(t, pAdmin, p.f.B), 1)
			assert.Len(t, p.suggestedAcross(t, pAdmin, ""), 1, "one entry in the workspace")
			assert.Empty(t, p.suggestedAcross(t, pManager, ""), "they do not manage terms in project B")

			there := p.f.B
			if !tc.settles {
				there = p.f.A
			}
			status, raw := p.send(t, pAdmin, p.f, http.MethodPost, "/api/v1/test/"+there+"/terms/suggestions/"+op+"/drop", nil)
			require.Equal(t, http.StatusNoContent, status, "%s", raw)
			assert.Empty(t, p.openIn(t, p.f.A))
			assert.Empty(t, p.openIn(t, p.f.B))
		})
	}
}

// dropOf is an operation that drops the suggestion op, as project A's log holds
// it.
func (p *proposedOn) dropOf(t *testing.T, op string) workspace.Op {
	t.Helper()
	ops, _, err := p.s.projectSuggestions(t.Context(), p.f.A)
	require.NoError(t, err)
	i := slices.IndexFunc(ops, func(o workspace.Op) bool { return o.ID == op })
	require.GreaterOrEqual(t, i, 0)
	return newOp(t)(projector.DropSuggestion(ops[i], time.Now()))
}

// A suggestion is answered by a write of its own kind. A write of another store
// that names it, from a member who may write that store, is refused.
func TestSuggestedTerm_IsAnsweredByAWriteOfTerms(t *testing.T) {
	for _, kind := range []string{projector.KindSettings, projector.KindGovernance, projector.KindVoice, projector.KindRules, projector.KindMemory} {
		t.Run(kind, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			op := p.suggestedEverywhere(t, pTranslator)
			other := p.dropOf(t, op)
			other.Kind = kind
			status := p.commitOps(t, pAdmin, p.f, p.f.A, "mxanswers", other)
			assert.Equal(t, http.StatusForbidden, status)
			for _, project := range []string{p.f.A, p.f.B} {
				assert.Equal(t, []string{op}, p.openIn(t, project))
			}
			require.Less(t, p.commitOps(t, pAdmin, p.f, p.f.A, "mxanswers", p.dropOf(t, op)), 300, "a write of terms answers it")
			assert.Empty(t, p.openIn(t, p.f.A))
		})
	}
}

// What the reader may answer is asked again when the answer is recorded: a
// right taken away and a project added since the card was read both count.
func TestSuggestedTerm_WhatChangedSinceTheCardWasRead(t *testing.T) {
	t.Run("a right taken away", func(t *testing.T) {
		p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
		p.manages(t, matrixManager, p.f.A, nil)
		p.manages(t, matrixManager, p.f.B, nil)
		op := p.suggestedEverywhere(t, pTranslator)
		card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entryOf(op))
		require.Equal(t, []string{deckActionKeep, deckActionReject, deckActionLater}, card.Actions)

		require.NoError(t, p.s.AuthStore.RemoveProjectMember(t.Context(), p.f.B, matrixManager, nil, nil))
		for _, action := range []string{deckActionKeep, deckActionReject} {
			refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, action), http.StatusForbidden, deckCodeNotOffered)
		}
		for _, project := range []string{p.f.A, p.f.B} {
			assert.Equal(t, []string{op}, p.openIn(t, project))
		}
	})
	t.Run("a project added", func(t *testing.T) {
		p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
		p.manages(t, matrixManager, p.f.A, nil)
		p.manages(t, matrixManager, p.f.B, nil)
		op := p.suggestedEverywhere(t, pTranslator)
		card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entryOf(op))

		// The log of the new project comes to hold the term and the
		// suggestion, as a checkout bound to it brings them.
		cs, ok := postgresContentStore(p.s.ContentStore)
		require.True(t, ok)
		key := workspace.ProjectKey("prj_mxadded")
		boundProject(t, cs, "mx-added", key)
		ops, _, err := p.s.projectSuggestions(t.Context(), p.f.A)
		require.NoError(t, err)
		there := ops[0]
		there.Project = key
		require.Less(t, p.commitOps(t, pTranslator, p.f, "mx-added", "mxadded", there), 300)

		for _, action := range []string{deckActionKeep, deckActionReject} {
			refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, action), http.StatusForbidden, deckCodeNotOffered)
		}
		_, out := answerSuggested(t, p.matrixEnv, p.f, pAdmin, entryOf(op), deckActionReject)
		assert.Equal(t, deckOutcomeDropped, out.Outcome)
		for _, project := range []string{p.f.A, p.f.B, "mx-added"} {
			assert.Empty(t, p.openIn(t, project), project)
		}
	})
}

// A self-review of a tool's term is on record in every project whose log holds
// the term, so no queue asks its author again and a peer sees it in each.
func TestSuggestedTerm_ASelfReviewCountsInEveryProject(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDWarn, func(*matrixFixture) string { return "" })
	p.editConcept(t, pTool, p.f, "alert", func(c *termtypes.Concept) { c.Definition = "a sentence that warns early" })
	issuer := pOwner
	require.Len(t, p.suggestedAcross(t, issuer, ""), 1)
	entry := suggestedIn(t, p.matrixEnv, p.f, issuer, "")[0]
	_, out := answerSuggested(t, p.matrixEnv, p.f, issuer, entry, deckActionKeep)
	assert.Equal(t, deckOutcomeSelfReviewed, out.Outcome)
	for _, project := range []string{"", p.f.A, p.f.B} {
		assert.Empty(t, p.suggestedAcross(t, issuer, project), project)
		assert.Len(t, p.suggestedAcross(t, pAdmin, project), 1, project)
	}
	var card contextDeckCard
	p.ask(t, pAdmin, p.f, http.MethodGet, "/"+p.f.B+"/context/deck/card?kind=op&item="+entry.ID, nil, &card)
	assert.NotNil(t, card.SelfReview)
}

// The decider asks about every point of a write, and about the whole project
// for a write that names none.
func TestTermDecider_AWriteWithNoKnownPoint(t *testing.T) {
	manager := principal.Principal{Kind: principal.Person, UserID: "ada", ProjectID: "p1", Project: platauth.PermManageTerms}
	limited := manager
	limited.Coordinates = platauth.CoordinateReach{acmeRegion}
	for name, tc := range map[string]struct {
		points  []map[string]string
		decides bool
	}{
		"in the region":                   {[]map[string]string{acmeRegion}, true},
		"one unknown among known":         {[]map[string]string{acmeRegion, nil}, false},
		"every one unknown":               {[]map[string]string{nil}, false},
		"none, for want of a term at all": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, reader := range []principal.Principal{manager, limited} {
				d := &termDecider{at: func(string) (principal.Principal, error) { return reader, nil }}
				may, err := d.answers("p1", suggestedTerm{heldBy: []admission.Project{{ID: "p1"}}, lands: []string{"p1"}, points: tc.points})
				require.NoError(t, err)
				want := tc.decides || reader.Coordinates == nil
				assert.Equal(t, termAnswers{here: want, drops: want, keeps: want}, may, reader.Coordinates)
			}
		})
	}
}

// logReads counts the readings of the workspace's logs.
type logReads struct {
	platstore.ContentStore
	n int
}

func (r *logReads) Unwrap() platstore.ContentStore { return r.ContentStore }

func (r *logReads) InContextTx(ctx context.Context, fn func(context.Context, platstore.ContextTx) error) error {
	txs, ok := platstore.ContextTxs(r.ContentStore)
	if !ok {
		return errNoContextTx
	}
	return txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		return fn(ctx, countedTx{ContextTx: tx, n: &r.n})
	})
}

type countedTx struct {
	platstore.ContextTx
	n *int
}

func (t countedTx) VersionsIn(ctx context.Context, projectIDs, dirs []string) (map[string]map[string]platstore.ObjectVersion, error) {
	*t.n++
	return t.ContextTx.VersionsIn(ctx, projectIDs, dirs)
}

// A page reads the workspace's logs once, however many suggestions wait in
// them.
func TestSuggestedTerm_APageReadsTheLogsOnce(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.manages(t, matrixManager, p.f.B, nil)
	for i := range 3 {
		term := fmt.Sprintf("mx quay %d", i)
		proposeTranslation(t, p.s, "test-ws", addTerm(t, p.matrixEnv, p.f, pAdmin, "", term, ""), "nb", "kai")
		p.editConcept(t, pTranslator, p.f, term, func(c *termtypes.Concept) {
			c.Terms = append(c.Terms, termtypes.Term{Text: "brygge", Locale: "nb", Status: model.TermApproved})
		})
	}
	reads := &logReads{ContentStore: p.s.ContentStore}
	p.s.ContentStore = reads
	for _, page := range []string{"/api/v1/test/review/queue", "/api/v1/test/" + p.f.A + "/context/deck", "/api/v1/auth/me/review"} {
		reads.n = 0
		status, raw := p.send(t, pManager, p.f, http.MethodGet, page, nil)
		require.Equal(t, http.StatusOK, status, "%s", raw)
		assert.Equal(t, 1, reads.n, page)
		assert.NotContains(t, string(raw), "kai")
	}
}

// The card of a proposed term says what a keep leaves of the concept beside
// what it is now, in the two languages it is about. A keep as proposed leaves
// just that.
func TestContextDeck_AProposedTermShowsWhatItWrites(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	p.editConcept(t, pAdmin, p.f, "alert", func(c *termtypes.Concept) {
		c.Terms = append(c.Terms,
			termtypes.Term{Text: "Alarm", Locale: "de", Status: model.TermApproved},
			termtypes.Term{Text: "varsku", Locale: "nb", Status: model.TermDeprecated})
	})
	card := p.card(t)
	require.Len(t, card.Writes, 1)
	write := card.Writes[0]
	require.NotNil(t, write.Was)
	assert.Equal(t, 1, card.WriteCount)
	assert.Equal(t, "a sentence that warns", write.Definition)
	assert.Equal(t, appliesInProject, write.Applies)
	alert := contextDeckConceptTerm{Text: "alert", Locale: "en", Status: string(model.TermApproved)}
	varsku := contextDeckConceptTerm{Text: "varsku", Locale: "nb", Status: string(model.TermDeprecated)}
	assert.Equal(t, []contextDeckConceptTerm{alert, varsku}, write.Was.Terms)
	assert.Equal(t, []contextDeckConceptTerm{alert, varsku,
		{Text: "varsel", Locale: "nb", Status: string(model.TermPreferred), Forms: []string{"varsler", "varselet"}}}, write.Terms)

	status, raw := p.decide(t, card, deckActionKeep, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	assert.ElementsMatch(t, write.Terms, deckWrite(termcandidate.InLanguages(cp, "en", "nb"), "en").Terms)
}

// A proposal in words the concept has already adds no term: the card shows the
// one there as the term to use, and the one that was to use as still allowed.
func TestProposedWrite_OfATermThatExists(t *testing.T) {
	cp := termtypes.Concept{ID: "c1", Terms: []termtypes.Term{
		{Text: "alert", Locale: "en", Status: model.TermApproved},
		{Text: "alarm", Locale: "nb", Status: model.TermPreferred},
		{Text: "varsel", Locale: "nb", Status: model.TermDeprecated},
		{Text: "Alarm", Locale: "de", Status: model.TermApproved},
	}}
	write := proposedWrite(cp, "en", termproposal.Proposal{Concept: "c1", Locale: "nb", Text: "Varsel", Forms: []string{"varsler"}})
	line := func(text, locale string, status model.TermStatus, forms ...string) contextDeckConceptTerm {
		return contextDeckConceptTerm{Text: text, Locale: locale, Status: string(status), Forms: forms}
	}
	require.NotNil(t, write.Was)
	assert.Equal(t, []contextDeckConceptTerm{
		line("alert", "en", model.TermApproved), line("alarm", "nb", model.TermPreferred), line("varsel", "nb", model.TermDeprecated),
	}, write.Was.Terms)
	assert.Equal(t, []contextDeckConceptTerm{
		line("alert", "en", model.TermApproved), line("alarm", "nb", model.TermAdmitted), line("varsel", "nb", model.TermPreferred, "varsler"),
	}, write.Terms)
	assert.Equal(t, appliesInWorkspace, write.Applies)
}

// suggestsInBoth suggests a new term for projects A and B, in the log of each,
// and returns the suggestion's id.
func suggestsInBoth(t *testing.T, env *matrixEnv, f *matrixFixture, cp termtypes.Concept) string {
	t.Helper()
	termscope.Limit(&cp, f.A, f.B)
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}}))
	require.Less(t, env.commitOps(t, pTranslator, f, f.A, "mxsuggests", op), 300)
	op.Project = f.KeyB
	require.Less(t, env.commitOps(t, pTranslator, f, f.B, "mxsuggests", op), 300)
	return op.ID
}

// The card of a suggestion that the logs of two projects hold shows the keep of
// both. It names the projects to a member who decides in each. An answer to a
// card from before one of them settled it is refused.
func TestSuggestedTerm_TheCardShowsWhatAKeepDoesInEveryProject(t *testing.T) {
	env, f := writerEnv(t)
	op := suggestsInBoth(t, env, f, termtypes.Concept{ID: "c-mx-quay", Terms: enTerm("mx quay")})
	named := func(p principalKind) ([]string, contextDeckCard) {
		card, _ := suggestedCard(t, env, f, p, entryOf(op))
		require.Len(t, card.Writes, 1)
		return []string{card.Writes[0].Applies, strings.Join(card.Writes[0].Projects, ", ")}, card
	}
	name := func(id string) string {
		proj, err := env.s.ContentStore.GetProject(t.Context(), id)
		require.NoError(t, err)
		return proj.Name
	}
	both := []string{name(f.A), name(f.B)}
	slices.Sort(both)

	where, card := named(pAdmin)
	assert.Equal(t, []string{appliesInProjects, strings.Join(both, ", ")}, where)
	where, theirs := named(pManager)
	assert.Equal(t, []string{appliesInProjects, ""}, where, "they manage no terms in project B")
	assert.Equal(t, keepRefusedElsewhere, theirs.KeepRefused)

	ops, _, err := env.s.projectSuggestions(t.Context(), f.B)
	require.NoError(t, err)
	require.Len(t, ops, 1)
	env.logWriteIn(t, f.B, platstore.Member(matrixAdmin), newOp(t)(projector.DropSuggestion(ops[0], time.Now())))
	fresh := refusedDecision(t, env, f, pAdmin, answerTo(card, deckActionKeep), http.StatusConflict, deckCodeStale)
	require.Len(t, fresh.Writes, 1)
	assert.Equal(t, appliesInProject, fresh.Writes[0].Applies)

	_, out := answerSuggested(t, env, f, pAdmin, entryOf(op), deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	cp, _, ok := env.conceptRow(t, "c-mx-quay")
	require.True(t, ok)
	assert.Equal(t, []string{f.A}, termscope.Projects(cp))
}

// A keep brings the term to every project whose log holds the suggestion, as
// the card says.
func TestSuggestedTerm_AKeepReachesEveryProjectOnTheCard(t *testing.T) {
	env, f := writerEnv(t)
	op := suggestsInBoth(t, env, f, termtypes.Concept{ID: "c-mx-quay", Terms: enTerm("mx quay")})
	require.Len(t, suggestedIn(t, env, f, pAdmin, ""), 1)
	card, out := answerSuggested(t, env, f, pAdmin, entryOf(op), deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Equal(t, appliesInProjects, card.Writes[0].Applies)
	cp, _, ok := env.conceptRow(t, "c-mx-quay")
	require.True(t, ok)
	assert.ElementsMatch(t, []string{f.A, f.B}, termscope.Projects(cp))
}
