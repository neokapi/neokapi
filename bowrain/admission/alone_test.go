package admission_test

import (
	"context"
	"errors"
	"slices"
	"testing"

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

const aloneWorkspace = "ws-alone"

// ownerIn is ada, who owns the workspace of a project and holds everything.
func ownerIn(proj admission.Project) principal.Principal {
	p := memberOf(proj.ID, "ada", manage)
	p.WorkspaceID = aloneWorkspace
	return p
}

// besides is a workspace that ada owns, with the other members who review in it.
func besides(members ...principal.Principal) admission.Others {
	return func(_ context.Context, _ platstore.ContextTx, workspaceID, owner string) ([]principal.Member, bool, error) {
		if workspaceID != aloneWorkspace || owner != "ada" {
			return nil, false, nil
		}
		var out []principal.Member
		for _, m := range members {
			out = append(out, principal.Member{UserID: m.UserID, At: func(string) (principal.Principal, error) { return m, nil }})
		}
		return out, true, nil
	}
}

// aPerson and anAgent are who a checkout records behind a write.
var (
	aPerson = optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada Lovelace"}
	anAgent = optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}
)

// ban writes, as actor, a concept whose word nobody may use.
func (w ruleWorld) ban(actor optypes.Actor, concept, brand string) workspace.Op {
	w.t.Helper()
	c := termtypes.Concept{ID: concept}
	if brand != "" {
		c = atBrand(concept, brand)
	}
	c.Terms = []termtypes.Term{{Text: "word " + concept, Locale: "en", Status: model.TermForbidden}}
	op, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: "test"}, projector.TermsChange{PutConcepts: []termtypes.Concept{c}})
	require.NoError(w.t, err)
	if actor != (optypes.Actor{}) {
		op, err = projector.Attribute(op, actor)
	}
	return later(w.t, op, err)
}

// sends pushes ops as p, who has others beside them.
func (w ruleWorld) sends(p principal.Principal, others admission.Others, ops ...workspace.Op) contextop.Judged {
	w.t.Helper()
	judged, err := admit(w.t, w.s, p, w.proj, admission.Batch{Ops: ops, Pushed: true, People: accounts("ada", "ben"), Others: others})
	require.NoError(w.t, err)
	return judged
}

// alone are the operations the log records as decided by ada alone.
func (w ruleWorld) alone() []string {
	w.t.Helper()
	out := []string{}
	for _, e := range w.entries() {
		if e.Op.Kind != workspace.OpGateVerdict {
			continue
		}
		ids, by := workspace.VerdictAlone(e.Op)
		if len(ids) > 0 {
			assert.Equal(w.t, "ada", by)
			assert.True(w.t, admission.SystemWrite(e), "the server records it")
			assert.Empty(w.t, workspace.VerdictReinstates(e.Op), "nobody approved it")
			assert.Empty(w.t, workspace.VerdictApprovedBy(e.Op))
		}
		out = append(out, ids...)
	}
	return out
}

// The owner of a workspace decides a rule with their push where no other member
// could approve it, and only then.
func TestAlone_TheOwnersOwnDecisionTakesEffect(t *testing.T) {
	limited := func(p principal.Principal, brand string) principal.Principal {
		p.Coordinates = platauth.CoordinateReach{{"brand": brand}}
		return p
	}
	for name, tc := range map[string]struct {
		by     func(principal.Principal) principal.Principal
		actor  optypes.Actor
		brand  string
		others func(proj string) admission.Others
		alone  bool
	}{
		"nobody else reviews": {alone: true},
		"another member may approve it": {others: func(proj string) admission.Others {
			return besides(memberOf(proj, "ben", manage))
		}},
		"another member reviews and manages no terms": {alone: true, others: func(proj string) admission.Others {
			return besides(memberOf(proj, "ben", platauth.PermViewContent|platauth.PermManageVoice))
		}},
		"another member manages terms and does not review": {alone: true, others: func(proj string) admission.Others {
			return besides(memberOf(proj, "ben", termsOnly))
		}},
		"another member reviews another brand": {alone: true, brand: "acme", others: func(proj string) admission.Others {
			return besides(limited(memberOf(proj, "ben", manage), "globex"))
		}},
		"another member reviews this brand": {brand: "acme", others: func(proj string) admission.Others {
			return besides(limited(memberOf(proj, "ben", manage), "acme"))
		}},
		"one of several may approve it": {others: func(proj string) admission.Others {
			return besides(memberOf(proj, "ben", platauth.PermManageVoice), memberOf(proj, "cleo", manage))
		}},
		"the rights of another member cannot be read": {others: func(string) admission.Others {
			return func(context.Context, platstore.ContextTx, string, string) ([]principal.Member, bool, error) {
				return []principal.Member{{UserID: "ben", At: func(string) (principal.Principal, error) {
					return principal.Principal{}, errors.New("connection reset")
				}}}, true, nil
			}
		}},
		"the members cannot be read": {others: func(string) admission.Others {
			return func(context.Context, platstore.ContextTx, string, string) ([]principal.Member, bool, error) {
				return nil, true, errors.New("connection reset")
			}
		}},
		"the members are not known": {others: func(string) admission.Others { return nil }},
		"a member who does not own the workspace": {by: func(p principal.Principal) principal.Principal {
			p.UserID = "ben"
			return p
		}},
		"a token that may not review": {by: func(p principal.Principal) principal.Principal {
			p.TokenID = "t1"
			return p.Without(platauth.PermManageVoice)
		}},
		"a tool of the owner": {by: func(p principal.Principal) principal.Principal {
			p.Kind, p.Tool = principal.Tool, "claude"
			return p
		}},
		"an agent wrote it":                      {actor: anAgent},
		"nobody is named":                        {actor: optypes.Actor{Session: "none"}},
		"a person who works in an agent's shell": {actor: optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada", AgentHost: "claude-code"}},
	} {
		t.Run(name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				by, others, actor := ownerIn(w.proj), besides(), tc.actor
				if tc.by != nil {
					by = tc.by(by)
				}
				if tc.others != nil {
					others = tc.others(w.proj.ID)
				}
				if actor == (optypes.Actor{}) {
					actor = aPerson
				}
				op := w.ban(actor, "c-ban", tc.brand)
				judged := w.sends(by, others, op)
				if !tc.alone {
					assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Suggested))
					assert.Empty(t, judged.Alone)
					assert.Empty(t, w.alone())
					assert.Empty(t, w.words())
					return
				}
				assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Admitted))
				assert.Equal(t, []string{op.ID}, judged.Alone)
				assert.Equal(t, []string{op.ID}, w.alone())
				assert.Empty(t, waitingNow(t, w.s, w.proj))
				assert.Len(t, w.words(), 1, "the word is a rule")
			})
		})
	}
}

// Each operation of a push is judged by itself. What an agent wrote waits, and
// so does what builds on it. It holds up nothing else, and nothing takes it
// along.
func TestAlone_OneThatWaitsHoldsUpNoOther(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		agents, mine := w.ban(anAgent, "c-agent", ""), w.ban(aPerson, "c-mine", "")
		over, again := w.ban(aPerson, "c-agent", ""), w.ban(aPerson, "c-again", "")
		judged := w.sends(ownerIn(w.proj), besides(), agents, mine, over, again)
		assert.Equal(t, []string{agents.ID, over.ID}, judged.IDs(contextop.Suggested))
		assert.Equal(t, []string{mine.ID, again.ID}, judged.IDs(contextop.Admitted))
		assert.Equal(t, []string{mine.ID, again.ID}, judged.Alone)
		assert.Equal(t, []string{"en word c-again forbidden", "en word c-mine forbidden"}, w.words())

		later := w.ban(aPerson, "c-agent", "")
		assert.Equal(t, []string{later.ID}, w.sends(ownerIn(w.proj), besides(), later).IDs(contextop.Suggested),
			"the concept is still only suggested")
	})
}

// A rule and the terms that carry it out are decided together.
func TestAlone_AnAnswerAndItsTermsStayTogether(t *testing.T) {
	for name, tc := range map[string]struct {
		writer optypes.Actor
		// without leaves the terms out of the push.
		without, alone bool
	}{
		"both are the owner's":     {writer: aPerson, alone: true},
		"an agent wrote the terms": {writer: anAgent},
		"the terms are missing":    {writer: aPerson, without: true},
	} {
		t.Run(name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, w ruleWorld) {
				rule := w.suggest(profile.TermRule{Term: "boat"}, contextop.Scope{})
				keep := later(t, ledgerOp(t, "ada", contextop.KindKeep, map[string]any{"target": rule}), nil)
				write, err := projector.TermsWrite(w.proj.Key, at, projector.Origin{By: projector.OriginKeep, Cause: rule}, projector.TermsChange{
					PutConcepts: []termtypes.Concept{{ID: "c-boat", Terms: []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermForbidden}}}},
				})
				require.NoError(t, err)
				write, err = projector.Attribute(write, tc.writer)
				write = later(t, write, err)

				if tc.without {
					judged := w.sends(ownerIn(w.proj), besides(), keep)
					assert.Equal(t, []string{keep.ID}, judged.IDs(contextop.Suggested))
					require.NoError(t, release(t, w.s, w.proj, []string{keep.ID}, changes(t, w.s, w.proj, keep.ID)))
					assert.NotEmpty(t, w.words(), "the approval writes them")
					return
				}
				judged := w.sends(ownerIn(w.proj), besides(), keep, write)
				if tc.alone {
					assert.Equal(t, []string{keep.ID, write.ID}, judged.IDs(contextop.Admitted))
					assert.NotEmpty(t, w.words())
					return
				}
				assert.Equal(t, []string{keep.ID, write.ID}, judged.IDs(contextop.Suggested))
				assert.Empty(t, w.words())
			})
		})
	}
}

// A decision that a colleague may approve waits with its terms, also where the
// terms reach a project in which that colleague approves nothing.
func TestAlone_TheTermsWaitForTheirAnswer(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		w.share("c-boat", "boat")
		in := ruleWorld{t: t, s: w.s, proj: w.a}
		rule := in.suggest(profile.TermRule{Term: "boat"}, contextop.Scope{})
		stood := in.words()
		keep := later(t, ledgerOp(t, "ada", contextop.KindKeep, map[string]any{"target": rule}), nil)
		change, err := (projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-boat", Terms: []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermForbidden}}}}}).
			Over(w.shared().Concepts(w.a.ID))
		require.NoError(t, err)
		write, err := projector.TermsWrite(w.a.Key, at, projector.Origin{By: projector.OriginKeep, Cause: rule}, change)
		require.NoError(t, err)
		write, err = projector.Attribute(write, aPerson)
		write = later(t, write, err)

		owner := ownerIn(w.a)
		owner.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: manage}}
		ben := func(projectID string) (principal.Principal, error) {
			if projectID == w.a.ID {
				return memberOf(projectID, "ben", manage), nil
			}
			return memberOf(projectID, "ben", 0), nil
		}
		others := func(context.Context, platstore.ContextTx, string, string) ([]principal.Member, bool, error) {
			return []principal.Member{{UserID: "ben", At: ben}}, true, nil
		}
		judged := in.sends(owner, others, keep, write)
		assert.Equal(t, []string{keep.ID, write.ID}, judged.IDs(contextop.Suggested))
		assert.Empty(t, in.alone())
		assert.Equal(t, stood, in.words())
	})
}

// Once a second member may approve, what the owner sends waits, and what they
// decided before stays in force.
func TestAlone_ASecondReviewerReopensNothing(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		first := w.ban(aPerson, "c-first", "")
		w.sends(ownerIn(w.proj), besides(), first)

		team := besides(memberOf(w.proj.ID, "ben", manage))
		second := w.ban(aPerson, "c-second", "")
		judged := w.sends(ownerIn(w.proj), team, first, second)
		assert.Equal(t, []string{second.ID}, judged.IDs(contextop.Suggested))
		assert.Equal(t, []string{first.ID}, judged.Held)
		assert.Equal(t, []string{"en word c-first forbidden"}, w.words())
		assert.Equal(t, []string{second.ID}, waitingNow(t, w.s, w.proj))

		require.NoError(t, release(t, w.s, w.proj, []string{second.ID}, changes(t, w.s, w.proj, second.ID)))
		assert.Len(t, w.words(), 2)
		assert.Equal(t, []string{first.ID}, w.alone(), "an approval is another member's")
	})
}

// A term that two projects hold is decided in both by the owner's push, and the
// log of each records that they decided it alone. Nothing in the log of the other
// project is the owner's alone when an agent wrote a part of the push. A term that
// it has in another version becomes the one that stands, which is no part of what
// the owner decided.
func TestAlone_ATermThatTwoProjectsHold(t *testing.T) {
	for name, tc := range map[string]struct{ also, differs bool }{
		"the owner's work":          {},
		"an agent's work beside it": {also: true},
		"another version of a term": {differs: true},
	} {
		t.Run(name, func(t *testing.T) {
			bothStores(t, func(t *testing.T, w *twoProjects) {
				w.share("c-boat", "boat")
				w.share("c-ship", "ship")
				in := func(p admission.Project) ruleWorld { return ruleWorld{t: t, s: w.s, proj: p} }
				edit := func(actor optypes.Actor, id string, edit func(*termtypes.Concept)) workspace.Op {
					op, err := projector.Attribute(w.concept(w.a, w.shared().Concepts(w.a.ID), id, edit), actor)
					return later(t, op, err)
				}
				forbid := func(c *termtypes.Concept) {
					c.Terms = slices.Clone(c.Terms)
					c.Terms[0].Status = model.TermForbidden
				}
				if tc.differs {
					op := w.concept(w.a, w.shared().Concepts(w.a.ID), "c-ship", func(c *termtypes.Concept) { c.Definition = "a large boat" })
					op.ID = w.shared().NextID(op.At)
					_, err := admit(t, w.s, person(w.a.ID, manage), w.a, admission.Batch{Ops: []workspace.Op{op}, Answer: true})
					require.NoError(t, err)
				}
				ops := []workspace.Op{edit(aPerson, "c-boat", forbid)}
				if tc.also {
					ops = append(ops, edit(anAgent, "c-ship", func(c *termtypes.Concept) { c.Definition = "a large boat" }))
				}
				if tc.differs {
					ops = append(ops, edit(aPerson, "c-ship", forbid))
				}
				owner := ownerIn(w.a)
				owner.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: manage}}
				judged := in(w.a).sends(owner, besides(), ops...)
				require.Len(t, judged.IDs(contextop.Admitted), len(ops))
				decided := in(w.a).alone()
				assert.Contains(t, decided, ops[0].ID)
				assert.Equal(t, tc.differs, slices.Contains(decided, ops[len(ops)-1].ID) && len(ops) > 1)
				assert.Equal(t, w.shared().Concepts(w.a.ID)["c-ship"].Definition, w.shared().Concepts(w.b.ID)["c-ship"].Definition)
				for _, p := range []admission.Project{w.a, w.b} {
					assert.Contains(t, in(p).words(), "en boat forbidden")
				}
				var marked []string
				for _, id := range in(w.b).alone() {
					for _, e := range in(w.b).entries() {
						if e.Op.ID == id {
							change, err := projector.InlineTermsChangeOf(e.Op)
							require.NoError(t, err)
							for _, c := range change.PutConcepts {
								marked = append(marked, c.ID)
							}
						}
					}
				}
				if tc.also {
					assert.Empty(t, marked)
				} else {
					assert.Equal(t, []string{"c-boat"}, marked)
				}
			})
		})
	}
}
