package admission_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsOnly manages terms and holds no review permission.
const termsOnly = platauth.PermViewContent | platauth.PermManageTerms

// memberOf is the member userID of a project, with perms.
func memberOf(projectID, userID string, perms platauth.Permission) principal.Principal {
	p := person(projectID, perms)
	p.UserID = userID
	return p
}

// ledgerOp is one context operation the member by records.
func ledgerOp(t *testing.T, by string, kind contextop.Kind, body map[string]any) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	if body["actor"] == nil {
		body["actor"] = optypes.Actor{Kind: optypes.ActorPerson, Name: by}
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: contextop.OpKindPrefix + string(kind), At: at, Payload: raw}
}

func decision(t *testing.T, by string, kind contextop.Kind, target string) workspace.Op {
	t.Helper()
	return ledgerOp(t, by, kind, map[string]any{"target": target})
}

// proposal pushes a suggestion of the term rule word as p, and p's keep of
// it, which waits for review. It returns both ids.
func proposal(t *testing.T, s store, proj admission.Project, p principal.Principal, word string) (rule, keep string) {
	t.Helper()
	seen := ledgerOp(t, p.UserID, contextop.KindObserve, map[string]any{"subject": map[string]any{
		"kind": "term", "term": profile.TermRule{Term: word, Replacement: "vessel"},
	}})
	kept := decision(t, p.UserID, contextop.KindKeep, seen.ID)
	judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{seen, kept}, Pushed: true})
	require.NoError(t, err)
	require.Equal(t, []string{kept.ID}, judged.IDs(contextop.Suggested), "the keep waits for review")
	return seen.ID, kept.ID
}

func withdraw(t *testing.T, s store, p principal.Principal, proj admission.Project, ids ...string) error {
	t.Helper()
	return s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		return admission.Withdraw(ctx, tx, p, proj, ids)
	})
}

// waitingNow are the operations of the project that wait for review.
func waitingNow(t *testing.T, s store, proj admission.Project) []string {
	t.Helper()
	entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
	require.NoError(t, err)
	waiting := admission.WaitingIn(entries)
	out := []string{}
	for _, e := range entries {
		if _, ok := waiting[e.Op.ID]; ok {
			out = append(out, e.Op.ID)
		}
	}
	return out
}

// What waits leaves review when a reviewer withdraws it, or the member who
// sent all of it, and all of it leaves or none. On both stores.
func TestWithdraw_AReviewerOrTheSenderOfAll(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			_, adas := proposal(t, s, proj, ada, "boat")
			_, bens := proposal(t, s, proj, ben, "ship")
			_, more := proposal(t, s, proj, ben, "craft")

			require.ErrorIs(t, withdraw(t, s, ben, proj, adas), admission.ErrMayNotWithdraw)
			require.ErrorIs(t, withdraw(t, s, ben, proj, bens, adas), admission.ErrMayNotWithdraw, "one of them is somebody else's")
			assert.Equal(t, []string{adas, bens, more}, waitingNow(t, s, proj), "a refusal withdraws none")

			require.NoError(t, withdraw(t, s, ben, proj, bens))
			assert.Equal(t, []string{adas, more}, waitingNow(t, s, proj))
			require.NoError(t, withdraw(t, s, ben, proj, bens), "what no longer waits is left as it is")

			require.NoError(t, withdraw(t, s, memberOf(proj.ID, "cat", manage), proj, adas, more), "a reviewer withdraws anybody's")
			assert.Empty(t, waitingNow(t, s, proj))
		})
	}
}

// A pushed answer takes what it settles out of review with it, and one that
// stands as a suggestion leaves it. On both stores.
func TestAdmitPush_AnAnswerSettlesWhatWaits(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			boat, adas := proposal(t, s, proj, memberOf(proj.ID, "ada", termsOnly), "boat")
			_, more := proposal(t, s, proj, memberOf(proj.ID, "ada", termsOnly), "craft")
			push := func(p principal.Principal, ops ...workspace.Op) (contextop.Judged, []string) {
				t.Helper()
				var judged contextop.Judged
				var settled []string
				require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
					judged, settled, err = admission.AdmitPush(ctx, tx, p, proj, admission.Batch{Ops: ops, Pushed: true})
					return err
				}))
				return judged, settled
			}

			held := decision(t, "ben", contextop.KindDrop, boat)
			judged, settled := push(memberOf(proj.ID, "ben", termsOnly), held)
			assert.Equal(t, []string{held.ID}, judged.IDs(contextop.Suggested))
			assert.Empty(t, settled)
			assert.Equal(t, []string{adas, more}, waitingNow(t, s, proj))

			drop := decision(t, "cat", contextop.KindDrop, boat)
			judged, settled = push(memberOf(proj.ID, "cat", manage), drop)
			assert.Equal(t, []string{drop.ID}, judged.IDs(contextop.Admitted))
			assert.Equal(t, []string{adas}, settled)
			assert.Equal(t, []string{more}, waitingNow(t, s, proj))
		})
	}
}

// A keep of a rule settles what waits to say the same, and leaves another wording
// of the rule to a reviewer. A drop ends the rule, so it settles both. The owner
// answers, who reviews alone, since a pushed keep of anybody else waits itself. On
// both stores.
func TestAdmitPush_AKeepLeavesAnotherWordingInReview(t *testing.T) {
	for name, open := range backends(t) {
		for kind, left := range map[contextop.Kind]bool{contextop.KindKeep: true, contextop.KindDrop: false} {
			t.Run(name+" "+string(kind), func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				rule, same := proposal(t, s, proj, memberOf(proj.ID, "ben", termsOnly), "boat")
				other := ledgerOp(t, "cat", contextop.KindKeep, map[string]any{"target": rule, "subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: "boat", Replacement: "ferry"},
				}})
				_, err := admit(t, s, memberOf(proj.ID, "cat", termsOnly), proj, admission.Batch{Ops: []workspace.Op{other}, Pushed: true})
				require.NoError(t, err)
				require.Equal(t, []string{same, other.ID}, waitingNow(t, s, proj))

				answer := decision(t, "ada", kind, rule)
				sent := []workspace.Op{answer}
				if kind == contextop.KindKeep {
					write, err := projector.TermsWrite(proj.Key, at, projector.Origin{By: projector.OriginKeep, Cause: rule}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-boat", Terms: []termtypes.Term{
						{Text: "boat", Locale: "en", Status: model.TermForbidden, Note: "use: vessel"}, {Text: "vessel", Locale: "en", Status: model.TermPreferred},
					}}}})
					require.NoError(t, err)
					write, err = projector.Attribute(write, aPerson)
					sent = append(sent, later(t, write, err))
				}
				var judged contextop.Judged
				var answered []string
				require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
					judged, answered, err = admission.AdmitPush(ctx, tx, ownerIn(proj), proj, admission.Batch{Ops: sent, Pushed: true, People: accounts("ada"), Others: besides()})
					return err
				}))
				require.Empty(t, judged.IDs(contextop.Suggested), "the answer takes effect")
				assert.Equal(t, []string{same, other.ID}, answered)
				if !left {
					assert.Empty(t, waitingNow(t, s, proj))
					return
				}
				assert.Equal(t, []string{other.ID}, waitingNow(t, s, proj))
				shown := changes(t, s, proj, other.ID)
				require.NotEmpty(t, shown)
				require.NoError(t, release(t, s, proj, []string{other.ID}, shown), "a reviewer can still approve it")
			})
		}
	}
}

// A drop of a rule settles the terms that the same member wrote to say the same,
// which name no cause (kapi apply). A write that changes another term too stays in
// review, and so does another member's. On both stores.
func TestAdmitPush_ADropSettlesTheTermsOfItsRule(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ben, cat := memberOf(proj.ID, "ben", termsOnly), memberOf(proj.ID, "cat", termsOnly)
			writes := func(p principal.Principal, more ...termtypes.Concept) string {
				t.Helper()
				op, err := projector.TermsWrite(proj.Key, at, projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: append(more, termtypes.Concept{
					ID: "c-boat", Terms: []termtypes.Term{
						{Text: "boat", Locale: "en", Status: model.TermForbidden, Note: "use: vessel"}, {Text: "vessel", Locale: "en", Status: model.TermPreferred},
					},
				})})
				op = later(t, op, err)
				_, err = admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				return op.ID
			}
			rule, keep := proposal(t, s, proj, ben, "boat")
			same := writes(ben)
			more := writes(ben, termtypes.Concept{ID: "c-oar", Terms: []termtypes.Term{{Text: "oar", Locale: "en", Status: model.TermForbidden}}})
			theirs := writes(cat)
			require.Equal(t, []string{keep, same, more, theirs}, waitingNow(t, s, proj))

			require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				judged, _, err := admission.AdmitPush(ctx, tx, memberOf(proj.ID, "dan", manage), proj, admission.Batch{
					Ops: []workspace.Op{decision(t, "dan", contextop.KindDrop, rule)}, Pushed: true,
				})
				assert.Empty(t, judged.IDs(contextop.Suggested), "the drop takes effect")
				return err
			}))
			assert.Equal(t, []string{more, theirs}, waitingNow(t, s, proj))
		})
	}
}

// A reviewer withdraws what they may approve: a change in the region they
// manage, and none outside it. On both stores.
func TestWithdraw_AReviewerLimitedToARegion(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			waits := func(brand string) string {
				t.Helper()
				c := atBrand("c-"+brand, brand)
				c.Terms = []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermForbidden}}
				ban := changeOp(t, puts(c))
				judged, err := admit(t, s, memberOf(proj.ID, "ada", termsOnly), proj, admission.Batch{Ops: []workspace.Op{ban}, Pushed: true})
				require.NoError(t, err)
				require.Equal(t, []string{ban.ID}, judged.IDs(contextop.Suggested))
				return ban.ID
			}
			acme, globex := waits("acme"), waits("globex")
			limited := limitedTo(acmeOnly, proj.ID)

			require.ErrorIs(t, withdraw(t, s, limited, proj, globex), admission.ErrMayNotWithdraw)
			require.ErrorIs(t, withdraw(t, s, limited, proj, acme, globex), admission.ErrMayNotWithdraw, "one of them is outside the region")
			assert.Equal(t, []string{acme, globex}, waitingNow(t, s, proj), "a refusal withdraws none")
			require.NoError(t, withdraw(t, s, limited, proj, acme))
			assert.Equal(t, []string{globex}, waitingNow(t, s, proj))
		})
	}
}

// A decision ends somebody else's change only when its author may approve that
// change. A rule of one brand that a member keeps for another is left to who
// reviews it there. On both stores.
func TestAdmit_ADecisionOnWhatGovernsElsewhere(t *testing.T) {
	at := func(brand string) contextop.Scope {
		return contextop.Scope{Coordinates: map[string]string{"brand": brand}}
	}
	for name, open := range backends(t) {
		for kept, want := range map[string]contextop.Outcome{"acme": contextop.Admitted, "globex": contextop.Suggested} {
			t.Run(name+", kept for "+kept, func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				seen := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"scope": at("acme"), "subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: "boat", Replacement: "vessel"},
				}})
				keep := ledgerOp(t, "ada", contextop.KindKeep, map[string]any{"target": seen.ID, "scope": at(kept)})
				_, err := admit(t, s, memberOf(proj.ID, "ada", termsOnly), proj, admission.Batch{Ops: []workspace.Op{seen, keep}, Pushed: true})
				require.NoError(t, err)
				require.Equal(t, []string{keep.ID}, waitingNow(t, s, proj))

				judged, err := admit(t, s, limitedTo(acmeOnly, proj.ID), proj,
					admission.Batch{Ops: []workspace.Op{decision(t, "grace", contextop.KindDrop, seen.ID)}, Pushed: true})
				require.NoError(t, err)
				assert.Equal(t, want, judged.Ops[0].Outcome)
				if want == contextop.Suggested {
					assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
				}
			})
		}
	}
}

// A decision on a suggestion somebody else's change waits to settle stands
// as a suggestion, pushed or recorded by the server, unless its author may
// withdraw that change. The change stays with its reviewer, who can still
// approve it. On both stores.
func TestAdmit_ADecisionOnWhatWaitsIsLeftToItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		for how, batch := range map[string]admission.Batch{"pushed": {Pushed: true}, "recorded": {Answer: true}} {
			t.Run(name+" "+how, func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				answer := func(p principal.Principal, kind contextop.Kind, rule string) (contextop.Judgement, contextop.Outcome) {
					op := decision(t, p.UserID, kind, rule)
					b := batch
					b.Ops = []workspace.Op{op}
					judged, err := admit(t, s, p, proj, b)
					require.NoError(t, err)
					require.Len(t, judged.Ops, 1)
					return judged.Ops[0], judged.Ops[0].Outcome
				}
				ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
				rule, keep := proposal(t, s, proj, ada, "boat")
				shown := changes(t, s, proj, keep)
				require.NotEmpty(t, shown)

				dropped, outcome := answer(ben, contextop.KindDrop, rule)
				assert.Equal(t, contextop.Suggested, outcome)
				assert.Equal(t, admission.HeldWhy, dropped.Why)
				kept, outcome := answer(ben, contextop.KindKeep, rule)
				assert.Equal(t, contextop.Suggested, outcome)
				waits := []string{keep}
				if batch.Pushed {
					// A pushed keep changes a governed rule, so it waits for
					// review itself, beside the colleague's.
					waits = append(waits, kept.Op.ID)
				} else {
					assert.Equal(t, admission.HeldWhy, kept.Why)
				}
				assert.Equal(t, waits, waitingNow(t, s, proj), "the colleague's change still waits")
				require.NoError(t, release(t, s, proj, []string{keep}, shown), "and a reviewer approves it as it was shown")

				own, _ := proposal(t, s, proj, ben, "ship")
				_, outcome = answer(ben, contextop.KindDrop, own)
				assert.Equal(t, contextop.Admitted, outcome, "a member decides what they proposed themselves")

				theirs, _ := proposal(t, s, proj, ada, "craft")
				_, outcome = answer(memberOf(proj.ID, "cat", manage), contextop.KindDrop, theirs)
				assert.Equal(t, contextop.Admitted, outcome, "a reviewer decides anybody's")

				free := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: "yacht", Replacement: "vessel"},
				}})
				_, err := admit(t, s, ada, proj, admission.Batch{Ops: []workspace.Op{free}, Pushed: true})
				require.NoError(t, err)
				_, outcome = answer(ben, contextop.KindDrop, free.ID)
				assert.Equal(t, contextop.Admitted, outcome, "nothing waits on it")
			})
		}
	}
}

// Every operation that ends a suggestion is judged by the one rule: a drop of
// the rule, a drop that names the waiting keep, a withdrawal, a reset of the
// context to before it, and the drop of a suggestion in the terms store.
// Pushed by a member who may not review, none of them takes a colleague's
// change out of review. On both stores.
func TestAdmit_NothingThatEndsASuggestionSkipsItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		for how, ending := range map[string]func(t *testing.T, by, rule, keep string) workspace.Op{
			"drops the rule": func(t *testing.T, by, rule, _ string) workspace.Op {
				return decision(t, by, contextop.KindDrop, rule)
			},
			"drops the keep": func(t *testing.T, by, _, keep string) workspace.Op {
				return decision(t, by, contextop.KindDrop, keep)
			},
			"withdraws the rule": func(t *testing.T, by, rule, _ string) workspace.Op {
				return decision(t, by, contextop.KindWithdraw, rule)
			},
			"resets the context": func(t *testing.T, by, rule, _ string) workspace.Op {
				return ledgerOp(t, by, contextop.KindReset, map[string]any{"before": rule})
			},
		} {
			t.Run(name+" "+how, func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				rule, keep := proposal(t, s, proj, memberOf(proj.ID, "ada", termsOnly), "boat")
				shown := changes(t, s, proj, keep)
				require.NotEmpty(t, shown)

				judged, err := admit(t, s, memberOf(proj.ID, "ben", termsOnly), proj,
					admission.Batch{Ops: []workspace.Op{ending(t, "ben", rule, keep)}, Pushed: true})
				require.NoError(t, err)
				require.Len(t, judged.Ops, 1)
				assert.Equal(t, contextop.Suggested, judged.Ops[0].Outcome)
				assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
				assert.Equal(t, shown, changes(t, s, proj, keep), "the change still does what its reviewer was shown")
				require.NoError(t, release(t, s, proj, []string{keep}, shown))
			})
		}
		t.Run(name+" drops the suggestion in the terms store", func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ban := scaleOp(t, proj.Key, "c-ban", model.TermForbidden, "")
			judged, err := admit(t, s, memberOf(proj.ID, "ada", termsOnly), proj, admission.Batch{Ops: []workspace.Op{ban}, Pushed: true})
			require.NoError(t, err)
			require.Equal(t, []string{ban.ID}, judged.IDs(contextop.Suggested))
			shown := changes(t, s, proj, ban.ID)

			at = at.Add(time.Second)
			drop, err := projector.DropSuggestion(ban, at)
			require.NoError(t, err)
			drop.ID = workspace.NewOpID(at, "")
			judged, err = admit(t, s, memberOf(proj.ID, "ben", termsOnly), proj, admission.Batch{Ops: []workspace.Op{drop}, Pushed: true})
			require.NoError(t, err)
			assert.Equal(t, []string{drop.ID}, judged.IDs(contextop.Suggested))
			require.NoError(t, release(t, s, proj, []string{ban.ID}, shown))
		})
	}
}

// heldLog is a project's stored log for the ledger's own fold. It records
// nothing.
type heldLog []workspace.Op

func (heldLog) Record(context.Context, ...workspace.Op) ([]workspace.Op, error) {
	return nil, errors.New("this log is read only")
}

func (l heldLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	var out []workspace.Op
	for _, op := range l {
		if strings.HasPrefix(op.Kind, q.KindPrefix) {
			out = append(out, op)
		}
	}
	return out, nil
}

// statusOf is the status the ledger folds the operation id to, over the log
// the store holds with the server's verdicts.
func statusOf(t *testing.T, s store, proj admission.Project, id string) optypes.Status {
	t.Helper()
	entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
	require.NoError(t, err)
	var log heldLog
	for _, e := range entries {
		log = append(log, e.Op)
	}
	workspace.SortOps(log)
	r, err := contextop.NewLedger(log, nil).Get(t.Context(), id)
	require.NoError(t, err)
	return r.Status
}

// termsDrop is the drop, in the terms store, of the suggestion cause.
func termsDrop(t *testing.T, proj admission.Project, cause string) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	op, err := projector.DropSuggestion(workspace.Op{ID: cause, Project: proj.Key, Kind: projector.KindTerms}, at)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

// actingChains are the operations that reach a suggestion through another
// operation, each built on the rule: the chain in the order it was recorded.
// The last operation of each acts on the rule through the ones before it.
func actingChains(proj admission.Project) map[string]func(t *testing.T, by, rule string) []workspace.Op {
	return map[string]func(t *testing.T, by, rule string) []workspace.Op{
		"a drop of a drop": func(t *testing.T, by, rule string) []workspace.Op {
			drop := decision(t, by, contextop.KindDrop, rule)
			return []workspace.Op{drop, decision(t, by, contextop.KindDrop, drop.ID)}
		},
		"a drop of a signal": func(t *testing.T, by, rule string) []workspace.Op {
			signal := decision(t, by, contextop.KindSignal, rule)
			return []workspace.Op{signal, decision(t, by, contextop.KindDrop, signal.ID)}
		},
		"a chain of three": func(t *testing.T, by, rule string) []workspace.Op {
			drop := decision(t, by, contextop.KindDrop, rule)
			withdrawn := decision(t, by, contextop.KindWithdraw, drop.ID)
			return []workspace.Op{drop, withdrawn, decision(t, by, contextop.KindDrop, withdrawn.ID)}
		},
		"a terms drop of a drop": func(t *testing.T, by, rule string) []workspace.Op {
			drop := decision(t, by, contextop.KindDrop, rule)
			return []workspace.Op{drop, termsDrop(t, proj, drop.ID)}
		},
	}
}

// A decision that reaches a suggestion through another operation is judged
// as one on the suggestion itself, whether that operation is in the same
// push, in either order, or in the log already. The ledger resolves what an
// operation acts on over the whole log, so admission does too. On both
// stores.
func TestAdmit_AChainIsJudgedByTheSuggestionItReaches(t *testing.T) {
	ways := map[string]func(ops []workspace.Op) [][]workspace.Op{
		"in one push": func(ops []workspace.Op) [][]workspace.Op { return [][]workspace.Op{ops} },
		"in one push, listed last to first": func(ops []workspace.Op) [][]workspace.Op {
			back := slices.Clone(ops)
			slices.Reverse(back)
			return [][]workspace.Op{back}
		},
		"in a push each": func(ops []workspace.Op) (out [][]workspace.Op) {
			for _, op := range ops {
				out = append(out, []workspace.Op{op})
			}
			return out
		},
	}
	for name, open := range backends(t) {
		s := open(t)
		proj := project(t, s)
		ada, ben, cat := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly), memberOf(proj.ID, "cat", manage)
		words := 0
		for how, chain := range actingChains(proj) {
			for way, pushes := range ways {
				t.Run(name+" "+how+" "+way, func(t *testing.T) {
					send := func(p principal.Principal, rule string) (ops []workspace.Op, outcomes []contextop.Judgement) {
						ops = chain(t, p.UserID, rule)
						for _, batch := range pushes(ops) {
							judged, err := admit(t, s, p, proj, admission.Batch{Ops: batch, Pushed: true})
							require.NoError(t, err)
							outcomes = append(outcomes, judged.Ops...)
						}
						return ops, outcomes
					}
					word := func() string { words++; return fmt.Sprintf("boat%d", words) }

					rule, keep := proposal(t, s, proj, ada, word())
					shown := changes(t, s, proj, keep)
					require.NotEmpty(t, shown)
					ops, outcomes := send(ben, rule)
					last := ops[len(ops)-1].ID
					i := slices.IndexFunc(outcomes, func(j contextop.Judgement) bool { return j.Op.ID == last })
					require.GreaterOrEqual(t, i, 0)
					assert.Equal(t, contextop.Suggested, outcomes[i].Outcome, "the last of the chain acts on the rule")
					assert.Equal(t, admission.HeldWhy, outcomes[i].Why)
					assert.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, rule), "the rule waits for its reviewer")
					assert.Equal(t, shown, changes(t, s, proj, keep), "the change still does what its reviewer was shown")
					require.NoError(t, release(t, s, proj, []string{keep}, shown))

					for _, p := range []principal.Principal{ben, cat} {
						own, _ := proposal(t, s, proj, p, word())
						_, outcomes = send(p, own)
						for _, j := range outcomes {
							assert.Equal(t, contextop.Admitted, j.Outcome, "%s decides what they proposed themselves", p.UserID)
						}
					}
					theirs, _ := proposal(t, s, proj, ada, word())
					_, outcomes = send(cat, theirs)
					for _, j := range outcomes {
						assert.Equal(t, contextop.Admitted, j.Outcome, "a reviewer decides anybody's")
					}
				})
			}
		}
	}
}

// A waiting decision that reaches the suggestion through another operation
// waits on the suggestion, so an answer to it is left to its reviewer too.
func TestAdmit_AWaitingChainIsLeftToItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			seen := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"subject": map[string]any{
				"kind": "term", "term": profile.TermRule{Term: "boat", Replacement: "vessel"},
			}})
			signal := decision(t, "ada", contextop.KindSignal, seen.ID)
			keep := decision(t, "ada", contextop.KindKeep, signal.ID)
			judged, err := admit(t, s, ada, proj, admission.Batch{Ops: []workspace.Op{seen, signal, keep}, Pushed: true})
			require.NoError(t, err)
			require.Equal(t, []string{keep.ID}, judged.IDs(contextop.Suggested), "the keep waits for review")
			shown := changes(t, s, proj, keep.ID)
			require.NotEmpty(t, shown)

			drop := decision(t, "ben", contextop.KindDrop, seen.ID)
			judged, err = admit(t, s, ben, proj, admission.Batch{Ops: []workspace.Op{drop}, Pushed: true})
			require.NoError(t, err)
			require.Len(t, judged.Ops, 1)
			assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
			require.NoError(t, release(t, s, proj, []string{keep.ID}, shown))
		})
	}
}

// A reset is judged by what the log sets aside once the whole push is in
// it, with the push's other resets. On both stores.
func TestAdmit_AResetIsJudgedWithTheRestOfItsPush(t *testing.T) {
	for name, open := range backends(t) {
		for how, together := range map[string]bool{"in one push": true, "in a push each": false} {
			t.Run(name+" "+how, func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
				reset := func(before string) workspace.Op {
					return ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": before})
				}
				push := func(ops ...workspace.Op) contextop.Judged {
					judged, err := admit(t, s, ben, proj, admission.Batch{Ops: ops, Pushed: true})
					require.NoError(t, err)
					return judged
				}
				rule, keep := proposal(t, s, proj, ada, "boat")
				shown := changes(t, s, proj, keep)
				require.NotEmpty(t, shown)

				// The first reset is recorded, and not sent, before the
				// second one, which covers it.
				own := ledgerOp(t, "ben", contextop.KindObserve, map[string]any{"subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: "ship", Replacement: "vessel"},
				}})
				first, second := reset(rule), reset(own.ID)
				require.Empty(t, push(own, second).IDs(contextop.Suggested), "a member resets what they recorded")

				third := reset(second.ID)
				if together {
					push(first, third)
				} else {
					push(first)
					push(third)
				}
				assert.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, rule), "the rule waits for its reviewer")
				assert.Equal(t, shown, changes(t, s, proj, keep))
				require.NoError(t, release(t, s, proj, []string{keep}, shown))
			})
		}
	}
}

// A reset that covers a suggestion and not the later answer to it leaves the
// answer nothing to settle, so it is left to the reviewer as well.
func TestAdmit_AResetOfTheSuggestionAloneIsLeftToItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			rule := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"subject": map[string]any{
				"kind": "term", "term": profile.TermRule{Term: "boat", Replacement: "vessel"},
			}})
			// Recorded between the suggestion and its answer, and sent later.
			between := ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": rule.ID})
			keep := decision(t, "ada", contextop.KindKeep, rule.ID)
			judged, err := admit(t, s, ada, proj, admission.Batch{Ops: []workspace.Op{rule, keep}, Pushed: true})
			require.NoError(t, err)
			require.Equal(t, []string{keep.ID}, judged.IDs(contextop.Suggested), "the keep waits for review")
			shown := changes(t, s, proj, keep.ID)
			require.NotEmpty(t, shown)

			judged, err = admit(t, s, ben, proj, admission.Batch{Ops: []workspace.Op{between}, Pushed: true})
			require.NoError(t, err)
			require.Len(t, judged.Ops, 1)
			assert.Equal(t, contextop.Suggested, judged.Ops[0].Outcome)
			assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
			assert.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, rule.ID))
			assert.Equal(t, shown, changes(t, s, proj, keep.ID))
			entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
			require.NoError(t, err)
			left, err := admission.SettledBy(t.Context(), entries, []workspace.Op{between})
			require.NoError(t, err)
			assert.Equal(t, []string{keep.ID}, left)
			require.NoError(t, release(t, s, proj, []string{keep.ID}, shown))
		})
	}
}

// A reset that sets aside an earlier one brings back what that one had set
// aside. When a drop of the rule is among it, the rule would be decided
// again, so the reset is left to the reviewer. On both stores.
func TestAdmit_AResetThatBringsADecisionBackIsLeftToItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			push := func(p principal.Principal, ops ...workspace.Op) contextop.Judged {
				judged, err := admit(t, s, p, proj, admission.Batch{Ops: ops, Pushed: true})
				require.NoError(t, err)
				return judged
			}
			reset := func(before string) workspace.Op {
				return ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": before})
			}
			rule := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"subject": map[string]any{
				"kind": "term", "term": profile.TermRule{Term: "boat", Replacement: "vessel"},
			}})
			drop := decision(t, "ben", contextop.KindDrop, rule.ID)
			undone := reset(drop.ID)
			back := reset(undone.ID)
			keep := decision(t, "ada", contextop.KindKeep, rule.ID)

			push(ada, rule)
			require.Empty(t, push(ben, drop, undone).IDs(contextop.Suggested), "nothing waits on the rule yet")
			require.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, rule.ID))
			require.Equal(t, []string{keep.ID}, push(ada, keep).IDs(contextop.Suggested), "the keep waits for review")
			shown := changes(t, s, proj, keep.ID)
			require.NotEmpty(t, shown)

			judged := push(ben, back)
			require.Len(t, judged.Ops, 1)
			assert.Equal(t, contextop.Suggested, judged.Ops[0].Outcome)
			assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
			assert.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, rule.ID), "the rule still waits for its reviewer")
			assert.Equal(t, shown, changes(t, s, proj, keep.ID))
			require.NoError(t, release(t, s, proj, []string{keep.ID}, shown))
		})
	}
}

// A reset covers what a colleague wrote to the terms store too, so one that
// would set aside a waiting write is left to the reviewer. On both stores.
func TestAdmit_AResetOfAWaitingWriteIsLeftToItsReviewer(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			own := ledgerOp(t, "ben", contextop.KindObserve, map[string]any{"subject": map[string]any{
				"kind": "term", "term": profile.TermRule{Term: "ship", Replacement: "vessel"},
			}})
			_, err := admit(t, s, ben, proj, admission.Batch{Ops: []workspace.Op{own}, Pushed: true})
			require.NoError(t, err)
			at = at.Add(time.Second)
			ban := scaleOp(t, proj.Key, "c-ban", model.TermForbidden, "")
			judged, err := admit(t, s, ada, proj, admission.Batch{Ops: []workspace.Op{ban}, Pushed: true})
			require.NoError(t, err)
			require.Equal(t, []string{ban.ID}, judged.IDs(contextop.Suggested))
			shown := changes(t, s, proj, ban.ID)
			require.NotEmpty(t, shown)

			reset := ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": min(own.ID, ban.ID)})
			require.Greater(t, reset.ID, ban.ID)
			judged, err = admit(t, s, ben, proj, admission.Batch{Ops: []workspace.Op{reset}, Pushed: true})
			require.NoError(t, err)
			require.Len(t, judged.Ops, 1)
			assert.Equal(t, admission.HeldWhy, judged.Ops[0].Why)
			assert.Equal(t, shown, changes(t, s, proj, ban.ID))
			require.NoError(t, release(t, s, proj, []string{ban.ID}, shown))
		})
	}
}

// Of a push that answers many rules, only the answers that end something of
// a colleague's are held. The rest of it takes effect, whatever the order.
func TestAdmit_OnlyWhatEndsAColleaguesChangeIsHeld(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada, ben := memberOf(proj.ID, "ada", termsOnly), memberOf(proj.ID, "ben", termsOnly)
			observe := func(by, word string) workspace.Op {
				return ledgerOp(t, by, contextop.KindObserve, map[string]any{"subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: word, Replacement: word + " two"},
				}})
			}
			var batch, free []workspace.Op
			var held []string
			for i := range 6 {
				rule, _ := proposal(t, s, proj, ada, fmt.Sprintf("boat%d", i))
				drop := decision(t, "ben", contextop.KindDrop, rule)
				own := observe("ben", fmt.Sprintf("ship%d", i))
				mine := decision(t, "ben", contextop.KindDrop, own.ID)
				batch = append(batch, own, mine, drop)
				free, held = append(free, own, mine), append(held, drop.ID)
			}
			last, _ := proposal(t, s, proj, ada, "raft")
			covers := ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": last})
			note := observe("ben", "canoe")
			only := ledgerOp(t, "ben", contextop.KindReset, map[string]any{"before": note.ID})
			batch = append(batch, covers, note, only)
			free, held = append(free, note, only), append(held, covers.ID)

			judged, err := admit(t, s, ben, proj, admission.Batch{Ops: batch, Pushed: true})
			require.NoError(t, err)
			assert.ElementsMatch(t, held, judged.IDs(contextop.Suggested))
			var freeIDs []string
			for _, op := range free {
				freeIDs = append(freeIDs, op.ID)
			}
			assert.ElementsMatch(t, freeIDs, judged.IDs(contextop.Admitted))
			for _, keep := range waitingNow(t, s, proj) {
				assert.NotEmpty(t, changes(t, s, proj, keep))
			}
			assert.Equal(t, optypes.StatusSuggested, statusOf(t, s, proj, last))
		})
	}
}

// What waits to settle a suggestion is the keep of it and the terms written
// to carry out either. A waiting write of another cause, or of none, is not
// part of it.
func TestWaitingOn_AKeepsWritesWaitWithIt(t *testing.T) {
	write := func(id, cause string) admission.Entry {
		op, err := projector.TermsWrite(key, at, projector.Origin{By: "keep", Cause: cause},
			projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-" + id}}})
		require.NoError(t, err)
		op.ID = id
		return admission.Entry{Op: op}
	}
	keep := decision(t, "ada", contextop.KindKeep, "rule-1")
	keep.ID = "op-keep"
	entries := []admission.Entry{
		{Op: keep}, write("op-write", "op-keep"), write("op-landed", "rule-1"),
		write("op-other", "op-elsewhere"), write("op-plain", ""),
	}
	waiting := map[string]string{
		"op-keep": "ada", "op-write": "ada", "op-landed": "ada", "op-other": "ada", "op-plain": "ada",
	}

	ids, senders := admission.WaitingOn(entries, waiting)("rule-1")
	assert.Equal(t, []string{"op-keep", "op-write", "op-landed"}, ids)
	assert.Equal(t, []string{"ada"}, senders)
}
