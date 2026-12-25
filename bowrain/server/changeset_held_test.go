package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// termsOnlyMember gives the member p stands for a role in project A that
// manages terms and may not review.
func termsOnlyMember(t *testing.T, env *matrixEnv, f *matrixFixture, member string) {
	t.Helper()
	require.NoError(t, env.s.AuthStore.CreateRoleTemplate(t.Context(), &platauth.RoleTemplate{
		ID: "role-terms-only", WorkspaceID: "test-ws", Name: "terms-only", DisplayName: "Terms only",
		Permissions: platauth.PermViewContent | platauth.PermManageTerms,
	}))
	grantProjectRole(t, env.s, "test-ws", f.A, member, "terms-only", nil)
}

// heldAnswer is what an answer that leaves something with its reviewer says.
type heldAnswer struct {
	status int
	body   string
	// proposedBy names whose change still waits.
	proposedBy []string
}

// The answers a member gives to rule id that would take it out of review.
var answersOnARule = map[string]func(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) heldAnswer{
	"dropped on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) heldAnswer {
		return decideAnswer(t, env, f, p, id, ruleAnswerDrop)
	},
	"kept on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) heldAnswer {
		return decideAnswer(t, env, f, p, id, ruleAnswerKeep)
	},
	"rejected on the deck": func(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) heldAnswer {
		t.Helper()
		// What the member sent themselves is dealt under Mine.
		deck := deckAs(t, env, f, p)
		deck.Cards = append(deck.Cards, mineAs(t, env, f, p).Cards...)
		card := deckCardWhere(t, deck, func(c contextDeckCard) bool { return c.Item.ID == id })
		status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
			contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionReject})
		var out contextDeckDecideResponse
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		if len(out.ProposedBy) > 0 {
			assert.Equal(t, deckOutcomeWaiting, out.Outcome)
		} else {
			assert.Equal(t, deckOutcomeDropped, out.Outcome)
		}
		return heldAnswer{status, string(raw), out.ProposedBy}
	},
}

func decideAnswer(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id, answer string) heldAnswer {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: answer})
	var out screentypes.RuleDecideResultDTO
	require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	got := heldAnswer{status: status, body: string(raw)}
	for _, by := range out.ProposedBy {
		got.proposedBy = append(got.proposedBy, by.Name)
	}
	return got
}

// A member who manages terms and may not review answers a rule whose keep a
// colleague has waiting for review. The answer stands as a suggestion and
// says whose change still waits, and the reviewer can still merge that
// change, one they had approved already included.
func TestReviewChangeSet_AnAnswerWithoutReviewLeavesAColleaguesChange(t *testing.T) {
	for how, answer := range answersOnARule {
		for _, approved := range []bool{false, true} {
			name := how + ", in review"
			if approved {
				name = how + ", approved"
			}
			t.Run(name, func(t *testing.T) {
				env, f, ks := changeSetEnv(t)
				termsOnlyMember(t, env, f, matrixTranslator)
				rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-held")
				base, want := "/api/v1/test/changesets/"+changeSetID, knowledge.ChangeSetInReview
				if approved {
					status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
					require.Equal(t, http.StatusOK, status, string(body))
					want = knowledge.ChangeSetApproved
				}

				got := answer(t, env, f, pTranslator, rules[0])
				require.Equal(t, http.StatusOK, got.status, got.body)
				assert.Equal(t, []string{env.s.personName(t.Context(), matrixManager)}, got.proposedBy, "the answer says whose change still waits")

				cs, _ := changeSet(t, ks, changeSetID)
				assert.Equal(t, want, cs.Status, "the change-set stays with its reviewer")
				assert.NotEqual(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rules[0]))
				assert.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
				question, asked := questionOn(t, env, f, pAdmin, rules[0])
				require.True(t, asked, "the question stays open")
				assert.Len(t, question.ProposedBy, 1)

				if approved {
					status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
					require.Equal(t, http.StatusOK, status, string(body))
				} else {
					approveAndMerge(t, env, f, pAdmin, changeSetID)
				}
				assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
			})
		}
	}
}

// pushKeepOf pushes, as p, a keep of the rule id, which waits for review.
func pushKeepOf(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"actor": optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(p)}, "target": id,
	})
	require.NoError(t, err)
	at := time.Now()
	accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), workspace.Op{
		ID: workspace.NewOpID(at, id), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(contextop.KindKeep), At: at, Payload: payload,
	})
	require.True(t, accepted, raw)
}

// The member whose keep of a rule waits takes it out of review by dropping
// the rule, without the review permission. Keeping it takes a reviewer.
func TestReviewChangeSet_ItsSenderAnswersWithoutReview(t *testing.T) {
	for how, answer := range answersOnARule {
		t.Run(how, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			termsOnlyMember(t, env, f, matrixTranslator)
			d, rule := recordRule(t, f.KeyA, payloadActor(pManager), "mx-rule-own")
			accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
			require.True(t, accepted, raw)
			pushKeepOf(t, env, f, pTranslator, rule.ID)
			open, err := ks.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
			require.NoError(t, err)
			require.Len(t, open, 1)

			got := answer(t, env, f, pTranslator, rule.ID)
			assert.Empty(t, got.proposedBy)
			cs, _ := changeSet(t, ks, open[0].ID)
			if how == "kept on Decide" {
				assert.Equal(t, http.StatusForbidden, got.status, got.body)
				assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
				assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))
				return
			}
			require.Equal(t, http.StatusOK, got.status, got.body)
			assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status, "nothing of it is left to review")
			assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rule.ID))
		})
	}
}

// Two members each have a keep of one rule waiting. An answer by one of
// them, who may not review, withdraws neither, and a reviewer's withdraws
// both.
func TestReviewChangeSet_AnAnswerOverSeveralSendersIsAllOrNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		by   principalKind
		want knowledge.ChangeSetStatus
		rule optypes.Status
	}{
		{"one of the senders", pTranslator, knowledge.ChangeSetInReview, optypes.StatusSuggested},
		{"a reviewer", pAdmin, knowledge.ChangeSetAbandoned, optypes.StatusDropped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			termsOnlyMember(t, env, f, matrixTranslator)
			rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-both")
			pushKeepOf(t, env, f, pTranslator, rules[0])
			open, err := ks.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
			require.NoError(t, err)
			require.Len(t, open, 2, "each sender's keep waits in a change-set of their own")

			got := decideAnswer(t, env, f, tc.by, rules[0], ruleAnswerDrop)
			require.Equal(t, http.StatusOK, got.status, got.body)
			for _, cs := range open {
				now, _ := changeSet(t, ks, cs.ID)
				assert.Equal(t, tc.want, now.Status)
			}
			assert.Equal(t, tc.rule, env.ruleStatus(t, f.A, rules[0]))
			if tc.by == pTranslator {
				assert.Equal(t, []string{env.s.personName(t.Context(), matrixManager)}, got.proposedBy, "the colleague's change still waits")
				approveAndMerge(t, env, f, pAdmin, changeSetID)
				assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
			}
		})
	}
}

// A member who may only suggest leaves nothing waiting, so a member who
// manages terms settles their suggestion alone. A change sent by a member
// who has since lost the permission still waits, and only a reviewer
// settles it: the answer and the question both say so.
func TestReviewChangeSet_AMemberWhoMayOnlySuggest(t *testing.T) {
	// The fixture gives the manager the project-admin role in project A.
	suggestOnly := func(t *testing.T, env *matrixEnv, f *matrixFixture) {
		t.Helper()
		require.NoError(t, env.s.AuthStore.CreateRoleTemplate(t.Context(), &platauth.RoleTemplate{
			ID: "role-suggests", WorkspaceID: "test-ws", Name: "suggests", DisplayName: "Suggests",
			Permissions: platauth.PermViewContent | platauth.PermTranslate,
		}))
		require.NoError(t, env.s.AuthStore.RemoveProjectMember(t.Context(), f.A, matrixManager, nil, nil))
		grantProjectRole(t, env.s, "test-ws", f.A, matrixManager, "suggests", nil)
	}

	t.Run("sends a keep", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		termsOnlyMember(t, env, f, matrixTranslator)
		suggestOnly(t, env, f)
		d, rule := recordRule(t, f.KeyA, payloadActor(pManager), "mx-rule-suggested")
		accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
		require.True(t, accepted, raw)
		pushKeepOf(t, env, f, pManager, rule.ID)
		open, err := ks.ListChangeSets(t.Context(), "test-ws", "")
		require.NoError(t, err)
		require.Empty(t, open, "nothing of theirs waits for review")

		got := decideAnswer(t, env, f, pTranslator, rule.ID, ruleAnswerDrop)
		require.Equal(t, http.StatusOK, got.status, got.body)
		assert.Empty(t, got.proposedBy)
		assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rule.ID))
	})

	t.Run("sent a keep before their role changed", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		termsOnlyMember(t, env, f, matrixTranslator)
		rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-former")
		suggestOnly(t, env, f)
		sender := env.s.personName(t.Context(), matrixManager)

		got := decideAnswer(t, env, f, pTranslator, rules[0], ruleAnswerDrop)
		require.Equal(t, http.StatusOK, got.status, got.body)
		assert.Equal(t, []string{sender}, got.proposedBy)
		assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rules[0]))
		question, asked := questionOn(t, env, f, pTranslator, rules[0])
		require.True(t, asked, "the question stays open")
		require.Len(t, question.ProposedBy, 1)
		assert.Equal(t, sender, question.ProposedBy[0].Name)

		got = decideAnswer(t, env, f, pAdmin, rules[0], ruleAnswerDrop)
		require.Equal(t, http.StatusOK, got.status, got.body)
		assert.Empty(t, got.proposedBy)
		cs, _ := changeSet(t, ks, changeSetID)
		assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
		assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rules[0]))
	})
}

// The answer to a pushed drop names the rule it left to a reviewer, by what
// the rule says, so the person at the command line learns it too.
func TestContextObjects_APushedDropWithoutReviewNamesTheRule(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	termsOnlyMember(t, env, f, matrixTranslator)
	rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-pushed")
	push := func(id string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"actor": optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(pTranslator)}, "target": id,
		})
		require.NoError(t, err)
		at := time.Now()
		accepted, raw := env.pushOps(t, pTranslator, f, f.A, pushedWriter(pTranslator), workspace.Op{
			ID: workspace.NewOpID(at, id), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(contextop.KindDrop), At: at, Payload: payload,
		})
		require.True(t, accepted, raw)
		return raw
	}

	status, body, _ := strings.Cut(push(rules[0]), " ")
	require.Equal(t, "200", status, body)
	var out ContextObjectsPushResponse
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	assert.Equal(t, []string{`"use", not "mx-rule-pushed"`}, out.LeftToReview)
	assert.Nil(t, out.Terms, "nothing of the pusher's waits")
	cs, _ := changeSet(t, ks, changeSetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)

	// A drop of a rule nothing waits on takes effect, and the answer has no
	// more to say.
	d, rule := recordRule(t, f.KeyA, payloadActor(pManager), "mx-rule-unclaimed")
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)
	assert.Equal(t, "204", strings.TrimSpace(push(rule.ID)))
	assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rule.ID))
}

// The drop of a term suggestion follows the same rule.
func TestReviewChangeSet_ADroppedSuggestionWithoutReviewLeavesIt(t *testing.T) {
	drop := func(t *testing.T, env *matrixEnv, f *matrixFixture, op string) (int, suggestedAnswer) {
		t.Helper()
		status, raw := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op+"/drop", nil)
		var out suggestedAnswer
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		}
		return status, out
	}
	for _, approved := range []bool{false, true} {
		t.Run(map[bool]string{false: "in review", true: "approved"}[approved], func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			termsOnlyMember(t, env, f, matrixTranslator)
			op, waits := pushWaiting(t, env, f, pManager, banned("c-cs-held", "heldword"))
			base := "/api/v1/test/changesets/" + waits.ChangesetID
			if approved {
				status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
				require.Equal(t, http.StatusOK, status, string(body))
			}

			status, out := drop(t, env, f, op)
			assert.Equal(t, http.StatusAccepted, status)
			assert.Equal(t, string(optypes.StatusSuggested), out.Status)
			assert.Equal(t, []string{env.s.personName(t.Context(), matrixManager)}, out.ProposedBy)

			cs, _ := changeSet(t, ks, waits.ChangesetID)
			if approved {
				assert.Equal(t, knowledge.ChangeSetApproved, cs.Status)
				status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
				require.Equal(t, http.StatusOK, status, string(body))
			} else {
				assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
				approveAndMerge(t, env, f, pAdmin, waits.ChangesetID)
			}
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-cs-held"))
		})
	}
	t.Run("their own", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		termsOnlyMember(t, env, f, matrixTranslator)
		op, waits := pushWaiting(t, env, f, pTranslator, banned("c-cs-own", "ownword"))
		status, _ := drop(t, env, f, op)
		assert.Equal(t, http.StatusNoContent, status)
		cs, _ := changeSet(t, ks, waits.ChangesetID)
		assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
	})
}

// A keep by a member who may not review is refused as not permitted when
// nothing waits on the rule: in force, it would change a governed rule.
func TestDecideRule_AKeepWithoutReviewIsForbidden(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	termsOnlyMember(t, env, f, matrixTranslator)
	d, rule := recordRule(t, f.KeyA, payloadActor(pManager), "mx-rule-free")
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)

	status, body := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide",
		ruleDecideRequest{ID: rule.ID, Answer: ruleAnswerKeep})
	assert.Equal(t, http.StatusForbidden, status, string(body))
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))
}

// Closing or rejecting a change-set takes what it holds out of review, which
// needs the review permission in the project it waits in. Both routes are of
// the workspace, and what a member may do there says nothing about a project
// they hold a role in. A refusal records nothing.
func TestReviewChangeSet_TheProjectSaysWhoClosesOrRejectsIt(t *testing.T) {
	const manages = platauth.PermViewContent | platauth.PermManageTerms | platauth.PermManageVoice
	for _, route := range []struct {
		name    string
		ended   knowledge.ChangeSetStatus
		refusal string
	}{
		{"abandon", knowledge.ChangeSetAbandoned, admission.ErrMayNotWithdraw.Error()},
		{"reject", knowledge.ChangeSetDraft, codeApprovesOther},
	} {
		send := func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) (int, string) {
			t.Helper()
			status, body := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/changesets/"+id+"/"+route.name, map[string]any{})
			return status, string(body)
		}
		t.Run(route.name+" by a reviewer of the workspace who may not review in the project", func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleMember, manages|platauth.PermReview))
			termsOnlyMember(t, env, f, matrixTranslator)
			op, out := pushWaiting(t, env, f, pManager, banned("c-cs-elsewhere", "elsewhereword"))

			status, body := send(t, env, f, out.ChangesetID)
			assert.Equal(t, http.StatusForbidden, status, body)
			assert.Contains(t, body, route.refusal)
			cs, _ := changeSet(t, ks, out.ChangesetID)
			assert.Equal(t, knowledge.ChangeSetInReview, cs.Status, "a refusal changes nothing")
			reviews, err := ks.ListReviews(t.Context(), "test-ws", out.ChangesetID)
			require.NoError(t, err)
			assert.Empty(t, reviews, "a refusal records no verdict")
			stillWaits(t, env, f, op)
			approveAndMerge(t, env, f, pAdmin, out.ChangesetID)
		})
		t.Run(route.name+" by a reviewer of the project alone", func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleMember, manages))
			grantProjectRole(t, env.s, "test-ws", f.A, matrixTranslator, "project-admin", nil)
			op, out := pushWaiting(t, env, f, pManager, banned("c-cs-here", "hereword"))

			status, body := send(t, env, f, out.ChangesetID)
			require.Equal(t, http.StatusOK, status, body)
			cs, _ := changeSet(t, ks, out.ChangesetID)
			assert.Equal(t, route.ended, cs.Status)
			_, _, waiting, err := env.s.projectWaiting(t.Context(), f.A)
			require.NoError(t, err)
			assert.NotContains(t, waiting, op, "it stops waiting")
		})
	}
}

// A change-set whose operations no longer wait holds nothing to take out of
// review, so its rejection asks for no more than the route does.
func TestReviewChangeSet_ARejectionThatWithdrawsNothingIsRecorded(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	const manages = platauth.PermViewContent | platauth.PermManageTerms | platauth.PermManageVoice
	require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleMember, manages))
	_, out := pushWaiting(t, env, f, pManager, banned("c-cs-orphan", "orphanword"))
	require.NoError(t, env.s.ContentStore.DeleteProject(t.Context(), f.A))

	status, body := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/changesets/"+out.ChangesetID+"/reject", map[string]any{})
	require.Equal(t, http.StatusOK, status, string(body))
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetDraft, cs.Status)
}
