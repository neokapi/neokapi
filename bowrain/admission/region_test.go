package admission_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

var acmeOnly = platauth.CoordinateReach{{"brand": "acme"}}

// limitedTo is a member who may do everything, in each of projects, on the
// content region reaches. A nil region is everywhere.
func limitedTo(region platauth.CoordinateReach, project string, others ...string) principal.Principal {
	p := person(project, platauth.PermAll)
	p.UserID, p.Coordinates = "grace", region
	p.Elsewhere = map[string]principal.Standing{}
	for _, id := range others {
		p.Elsewhere[id] = principal.Standing{Permissions: platauth.PermAll, Coordinates: region}
	}
	return p
}

func puts(c ...termtypes.Concept) projector.TermsChange {
	return projector.TermsChange{PutConcepts: c}
}

// and is a change that also makes what other removes.
func and(change, other projector.TermsChange) projector.TermsChange {
	change.DeleteConcepts, change.DeleteRelations = other.DeleteConcepts, other.DeleteRelations
	return change
}

// named is a concept of the brand with a term, which names it.
func named(id, brand string) termtypes.Concept {
	c := atBrand(id, brand)
	c.Terms = []termtypes.Term{{Text: "the word of " + id, Locale: "en"}}
	return c
}

func joins(id, source, target string) projector.TermsChange {
	return projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: id, SourceID: source, TargetID: target}}}
}

// later is an operation made of op, under an id of its own.
func later(t *testing.T, op workspace.Op, err error) workspace.Op {
	t.Helper()
	require.NoError(t, err)
	at = at.Add(time.Second)
	op.ID, op.At = workspace.NewOpID(at, ""), at
	return op
}

// answerOp is a keep or a drop (by) of the suggestion op.
func answerOp(t *testing.T, by string, suggestion workspace.Op) workspace.Op {
	t.Helper()
	answer, err := projector.DropSuggestion(suggestion, suggestion.At)
	if by == projector.OriginKeep {
		answer, err = projector.KeepSuggestion(t.Context(), nil, suggestion, suggestion.At)
	}
	return later(t, answer, err)
}

// regionWorld is a workspace whose terms sit in two regions and in none, as a
// member without a limit wrote them.
type regionWorld struct {
	s     store
	own   admission.Project
	other string
}

func newRegionWorld(t *testing.T, s store) regionWorld {
	t.Helper()
	own, other := sharedWorkspace(t, s)
	w := regionWorld{s: s, own: own, other: other}
	change := puts(named("c-acme", "acme"), named("c-acme-2", "acme"), named("c-globex", "globex"), termtypes.Concept{ID: "c-plain"})
	change.PutRelations = slices.Concat(joins("r-acme", "c-acme", "c-acme-2").PutRelations, joins("r-mixed", "c-acme", "c-globex").PutRelations)
	w.push(t, limitedTo(nil, own.ID, other), contextop.Admitted, changeOp(t, change))
	return w
}

// push sends ops as p, and wants the last of them decided as want.
func (w regionWorld) push(t *testing.T, p principal.Principal, want contextop.Outcome, ops ...workspace.Op) contextop.Judged {
	t.Helper()
	judged, err := admit(t, w.s, p, w.own, admission.Batch{Ops: ops, Pushed: true})
	require.NoError(t, err)
	last, _ := judged.Outcome(ops[len(ops)-1].ID)
	require.Equal(t, want, last)
	return judged
}

// said is ops as a checkout records them: each write says what it changes in the
// terms the log has in force, with the writes before it. One that would change
// nothing defines the term.
func (w regionWorld) said(t *testing.T, ops ...workspace.Op) []workspace.Op {
	t.Helper()
	log := gated(t, w.s, w.own).Reader
	fold, err := projector.FoldTerms(t.Context(), log, w.own.Key, time.Time{}, nil)
	require.NoError(t, err)
	held := map[string]termtypes.Concept{}
	for _, c := range fold.Concepts {
		held[c.ID] = c
	}
	out := slices.Clone(ops)
	for i, op := range ops {
		origin, err := projector.OriginOf(op)
		require.NoError(t, err)
		if op.Kind != projector.KindTerms || origin.By != "test" {
			continue
		}
		change, err := projector.TermsChangeOf(t.Context(), log, op)
		require.NoError(t, err)
		for n, put := range change.PutConcepts {
			if at, ok := held[put.ID]; ok && maps.Equal(at.Coordinates(), put.Coordinates()) {
				change.PutConcepts[n].Definition = "Defined by the test."
			}
		}
		change, err = change.Over(held)
		require.NoError(t, err)
		written, err := projector.TermsWrite(op.Project, op.At, origin, change)
		require.NoError(t, err)
		out[i].Payload = written.Payload
		for _, put := range change.PutConcepts {
			held[put.ID] = put
		}
	}
	return out
}

// A member whose rights reach one region writes the terms of that region, and
// suggests every other change: to a term elsewhere or in no region, to one that
// enters or leaves theirs, and to a link that ends outside it. Where a term is
// and where it goes both count, whatever the write says of itself. A member
// without a limit makes each of them.
func TestAdmit_AWriteOfTermsIsJudgedAtItsPoints(t *testing.T) {
	widen := func(t *testing.T, id string) workspace.Op {
		op, err := projector.WidenConcept(key, at, projector.Origin{By: "test"}, id)
		return later(t, op, err)
	}
	narrow := func(t *testing.T, id string) workspace.Op {
		op, err := projector.NarrowConcept(key, at, projector.Origin{By: "test"}, id)
		return later(t, op, err)
	}
	unsaid := func(t *testing.T, change projector.TermsChange, origin projector.Origin) workspace.Op {
		op, err := projector.TermsWrite(key, at, origin, change)
		return later(t, op, err)
	}
	const inside, beyond = contextop.Admitted, contextop.Suggested
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				ops  func(t *testing.T) []workspace.Op
				want contextop.Outcome
				// outside is what the report names of the last operation.
				outside []string
			}{
				{"a new term of the region", func(t *testing.T) []workspace.Op { return []workspace.Op{changeOp(t, puts(named("c-new", "acme")))} }, inside, nil},
				{"a new term of another region", func(t *testing.T) []workspace.Op { return []workspace.Op{changeOp(t, puts(named("c-new", "globex")))} }, beyond, []string{"the word of c-new"}},
				{"a new term of no region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, puts(termtypes.Concept{ID: "c-new", Terms: []termtypes.Term{{Text: "everywhere", Locale: "en"}}}))}
				}, beyond, []string{"everywhere"}},
				{"a term that stays in the region", func(t *testing.T) []workspace.Op { return []workspace.Op{changeOp(t, puts(named("c-acme", "acme")))} }, inside, nil},
				{"a term that leaves the region", func(t *testing.T) []workspace.Op { return []workspace.Op{changeOp(t, puts(named("c-acme", "globex")))} }, beyond, []string{"the word of c-acme"}},
				{"a term that enters the region", func(t *testing.T) []workspace.Op { return []workspace.Op{changeOp(t, puts(named("c-globex", "acme")))} }, beyond, []string{"the word of c-globex"}},
				{"one term of the region and one of another", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, puts(named("c-acme", "acme"), named("c-new", "globex")))}
				}, beyond, []string{"the word of c-new"}},
				{"a removal in the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-acme"}})}
				}, inside, nil},
				{"a removal in another region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-globex"}})}
				}, beyond, []string{"the word of c-globex"}},
				{"a removal of a term of no region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-plain"}})}
				}, beyond, nil},
				{"a link in the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, joins("r-new", "c-acme", "c-acme-2"))}
				}, inside, nil},
				{"a link out of the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, joins("r-new", "c-acme", "c-globex"))}
				}, beyond, []string{"the word of c-globex"}},
				{"a link moved into the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, joins("r-mixed", "c-acme", "c-acme-2"))}
				}, beyond, []string{"the word of c-globex"}},
				{"a removed link in the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, projector.TermsChange{DeleteRelations: []string{"r-acme"}})}
				}, inside, nil},
				{"a removed link out of the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, projector.TermsChange{DeleteRelations: []string{"r-mixed"}})}
				}, beyond, []string{"the word of c-globex"}},
				{"a term of the region that the push made and removes", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, puts(named("c-new", "acme"))), changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-new"}})}
				}, inside, nil},
				{"a term the same push took out of the region", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, puts(named("c-acme", "globex"))), changeOp(t, puts(named("c-acme", "acme")))}
				}, beyond, []string{"the word of c-acme"}},
				{"a new term of the region, for the whole workspace", func(t *testing.T) []workspace.Op {
					return []workspace.Op{changeOp(t, puts(named("c-new", "acme"))), widen(t, "c-new")}
				}, inside, nil},
				{"a term of the region, for the whole workspace", func(t *testing.T) []workspace.Op { return []workspace.Op{widen(t, "c-acme")} }, inside, nil},
				{"a term of another region, for the whole workspace", func(t *testing.T) []workspace.Op { return []workspace.Op{widen(t, "c-globex")} }, beyond, []string{"the word of c-globex"}},
				{"a term of another region, for its projects alone", func(t *testing.T) []workspace.Op { return []workspace.Op{narrow(t, "c-globex")} }, beyond, []string{"the word of c-globex"}},
				{"a term nobody holds, for the whole workspace", func(t *testing.T) []workspace.Op { return []workspace.Op{widen(t, "c-unknown")} }, beyond, nil},
				{"a write that says nothing of itself", func(t *testing.T) []workspace.Op {
					return []workspace.Op{unsaid(t, puts(named("c-globex", "globex")), projector.Origin{})}
				}, beyond, []string{"the word of c-globex"}},
				{"a write that says it keeps a suggestion nobody made", func(t *testing.T) []workspace.Op {
					return []workspace.Op{unsaid(t, puts(named("c-globex", "globex")), projector.Origin{By: projector.OriginKeep, Cause: "0vcj2j78dj0x3bp05048z1k5"})}
				}, beyond, []string{"the word of c-globex"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					w := newRegionWorld(t, open(t))
					ops := w.said(t, tc.ops(t)...)
					judged := w.push(t, limitedTo(acmeOnly, w.own.ID, w.other), tc.want, ops...)
					assert.Equal(t, tc.outside, judged.Ops[len(ops)-1].Outside)
					if tc.want == beyond {
						judged, err := admit(t, w.s, limitedTo(nil, w.own.ID, w.other), w.own, admission.Batch{Ops: ops, Pushed: true})
						require.NoError(t, err)
						assert.Contains(t, judged.Reinstated, ops[len(ops)-1].ID, "a member without a limit makes it")
					}
				})
			}
		})
	}
}

// An answer to a suggested term is judged where the suggestion lands, as the
// terms stand when the answer is recorded: a member whose rights reach one
// region keeps and drops the suggestions of that region. A keep or a drop of
// any other stands as a suggestion, and the suggestion waits.
func TestAdmit_AnAnswerIsJudgedWhereTheSuggestionLands(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				suggest projector.TermsChange
				// since is what somebody writes between the suggestion and its
				// answer, and beside what the answer's own push writes first.
				since, beside *projector.TermsChange
				want          contextop.Outcome
				// gone marks a suggestion that names a term or a link nobody
				// holds any more, which can only be dropped.
				gone bool
			}{
				{name: "a term of the region", suggest: puts(named("c-acme", "acme")), want: contextop.Admitted},
				{name: "a term of another region", suggest: puts(named("c-new", "globex")), want: contextop.Suggested},
				{name: "a term of no region", suggest: puts(termtypes.Concept{ID: "c-new"}), want: contextop.Suggested},
				{name: "a term that would leave the region", suggest: puts(named("c-acme", "globex")), want: contextop.Suggested},
				{name: "a term that would enter the region", suggest: puts(named("c-globex", "acme")), want: contextop.Suggested},
				{name: "a removal in the region", suggest: projector.TermsChange{DeleteConcepts: []string{"c-acme"}}, want: contextop.Admitted},
				{name: "a removal elsewhere", suggest: projector.TermsChange{DeleteConcepts: []string{"c-globex"}}, want: contextop.Suggested},
				{name: "a term that has left the region since", suggest: puts(named("c-acme", "acme")), since: new(puts(named("c-acme", "globex"))), want: contextop.Suggested},
				{name: "a removal of a term that is gone, beside a term of the region", suggest: and(puts(named("c-acme", "acme")), projector.TermsChange{DeleteConcepts: []string{"c-acme-2"}}),
					since: &projector.TermsChange{DeleteConcepts: []string{"c-acme-2"}, DeleteRelations: []string{"r-acme"}}, want: contextop.Suggested, gone: true},
				{name: "a removal of a link that is gone, beside a term of the region", suggest: and(puts(named("c-acme", "acme")), projector.TermsChange{DeleteRelations: []string{"r-acme"}}),
					since: &projector.TermsChange{DeleteRelations: []string{"r-acme"}}, want: contextop.Suggested, gone: true},
				{name: "a term the same push takes out of the region", suggest: puts(named("c-acme", "acme")), beside: new(puts(named("c-acme", "globex"))), want: contextop.Suggested},
			} {
				for _, by := range []string{projector.OriginKeep, projector.OriginDrop} {
					if tc.gone && by == projector.OriginKeep {
						continue
					}
					t.Run(tc.name+"/"+by, func(t *testing.T) {
						w := newRegionWorld(t, open(t))
						anybody := limitedTo(nil, w.own.ID, w.other)
						suggestion := w.said(t, changeOp(t, tc.suggest))[0]
						waits := func() bool {
							return slices.ContainsFunc(gated(t, w.s, w.own).Suggestions, func(op workspace.Op) bool { return op.ID == suggestion.ID })
						}
						w.push(t, person(w.own.ID, platauth.PermViewContent|platauth.PermTranslate), contextop.Suggested, suggestion)
						if tc.since != nil {
							w.push(t, anybody, contextop.Admitted, w.said(t, changeOp(t, *tc.since))...)
						}
						var push []workspace.Op
						if tc.beside != nil {
							push = w.said(t, changeOp(t, *tc.beside))
						}
						w.push(t, limitedTo(acmeOnly, w.own.ID, w.other), tc.want, append(push, answerOp(t, by, suggestion))...)
						require.Equal(t, tc.want == contextop.Suggested, waits(), "the suggestion waits until an answer takes effect")
						if waits() {
							w.push(t, anybody, contextop.Admitted, answerOp(t, by, suggestion))
							assert.False(t, waits(), "a member without a limit answers it")
						}
					})
				}
			}
			t.Run("one nobody made", func(t *testing.T) {
				w := newRegionWorld(t, open(t))
				w.push(t, limitedTo(acmeOnly, w.own.ID, w.other), contextop.Suggested, answerOp(t, projector.OriginDrop, changeOp(t, puts(named("c-acme", "acme")))))
			})
		})
	}
}

// A write the log holds is not judged down. What a suggestion says takes effect
// when a member sends it again who may write it where it lands, and nobody
// else's copy changes it. What is in effect stays so, whoever sends it again.
func TestAdmit_AWriteSentAgainIsJudgedAtItsPoints(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				brand string
				who   platauth.CoordinateReach
				takes bool
			}{
				{"acme", acmeOnly, true},
				{"globex", acmeOnly, false},
				{"globex", nil, true},
			} {
				t.Run(tc.brand, func(t *testing.T) {
					w := newRegionWorld(t, open(t))
					suggested, standing := changeOp(t, puts(named("c-new", tc.brand))), changeOp(t, puts(named("c-old", tc.brand)))
					w.push(t, person(w.own.ID, platauth.PermViewContent|platauth.PermTranslate), contextop.Suggested, suggested)
					w.push(t, limitedTo(nil, w.own.ID, w.other), contextop.Admitted, standing)

					judged, err := admit(t, w.s, limitedTo(tc.who, w.own.ID, w.other), w.own, admission.Batch{Ops: []workspace.Op{suggested, standing}, Pushed: true})
					require.NoError(t, err)
					assert.Empty(t, judged.Ops)
					assert.Equal(t, tc.takes, slices.Contains(judged.Reinstated, suggested.ID))
					demoted := demotedIn(t, w.s, w.own)
					assert.Equal(t, !tc.takes, demoted[suggested.ID])
					assert.False(t, demoted[standing.ID], "it was in effect")
				})
			}
		})
	}
}

// A change that waits for review is approved by a member who may make it: they
// review in every project the change lands in, and hold the terms there at every
// point it changes. Anyone else puts nothing in force, and it waits.
func TestRelease_AsksWhereTheChangeLands(t *testing.T) {
	const manages = platauth.PermViewContent | platauth.PermManageTerms
	all := principal.Standing{Permissions: platauth.PermAll}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name, concept, brand string
				// here and there are what the approver holds in the project, and
				// in the other one of the workspace, where c-shared applies too.
				here, there principal.Standing
				approves    bool
			}{
				{"no limit", "c-new", "globex", all, all, true},
				{"their region", "c-new", "acme", principal.Standing{Permissions: platauth.PermAll, Coordinates: acmeOnly}, principal.Standing{}, true},
				{"another region", "c-new", "globex", principal.Standing{Permissions: platauth.PermAll, Coordinates: acmeOnly}, principal.Standing{}, false},
				{"no review", "c-new", "acme", principal.Standing{Permissions: manages}, all, false},
				{"reviewed in both projects", "c-shared", "acme", all, principal.Standing{Permissions: manages | admission.ReviewPermission}, true},
				{"managed in both projects, and reviewed in one", "c-shared", "acme", all, principal.Standing{Permissions: manages}, false},
				{"managed in one of them", "c-shared", "acme", all, principal.Standing{Permissions: platauth.PermViewContent}, false},
				{"limited in one of them", "c-shared", "globex", all, principal.Standing{Permissions: manages | admission.ReviewPermission, Coordinates: acmeOnly}, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					w := newRegionWorld(t, open(t))
					ban := named(tc.concept, tc.brand)
					ban.Terms[0].Status = model.TermForbidden
					op := changeOp(t, puts(ban))
					w.push(t, limitedTo(nil, w.own.ID, w.other), contextop.Suggested, op)
					waits := func() bool {
						return slices.ContainsFunc(gated(t, w.s, w.own).Suggestions, func(s workspace.Op) bool { return s.ID == op.ID })
					}
					require.True(t, waits())
					approver := principal.Principal{Kind: principal.Person, UserID: "ben", ProjectID: w.own.ID,
						Project: tc.here.Permissions, Workspace: platauth.PermAll, Coordinates: tc.here.Coordinates,
						Elsewhere: map[string]principal.Standing{w.other: tc.there}}
					digest := admission.ChangeDigest(changes(t, w.s, w.own, op.ID))
					err := w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
						_, err := admission.Release(ctx, tx, w.own, approver, []string{op.ID}, digest)
						return err
					})
					if tc.approves {
						require.NoError(t, err)
					} else {
						require.ErrorIs(t, err, admission.ErrMayNotApprove)
					}
					assert.Equal(t, !tc.approves, waits())
				})
			}
		})
	}
}

// A write that lands in several projects is judged by the region the member
// holds in each. One limit is enough for all of it to wait.
func TestAdmitAnswer_ALimitInOneProjectHoldsTheWrite(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for brand, want := range map[string]contextop.Outcome{"acme": contextop.Admitted, "globex": contextop.Suggested} {
				w := newRegionWorld(t, open(t))
				p := limitedTo(nil, w.own.ID)
				p.Elsewhere[w.other] = principal.Standing{Permissions: platauth.PermAll, Coordinates: acmeOnly}
				mine := changeOp(t, puts(named("c-new", brand)))
				theirs := mine
				theirs.Project = otherKey
				var judged []contextop.Judged
				require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
					judged, err = admission.AdmitAnswer(ctx, tx, p, []admission.Part{
						{Project: w.own, Batch: admission.Batch{Ops: []workspace.Op{mine}, Answer: true}},
						{Project: admission.Project{ID: w.other, Key: otherKey}, Batch: admission.Batch{Ops: []workspace.Op{theirs}, Answer: true}},
					})
					return err
				}))
				for _, j := range judged {
					assert.Equal(t, []string{mine.ID}, j.IDs(want), brand)
				}
			}
		})
	}
}

// voiceOp is a write that puts a voice.
func voiceOp(t *testing.T, id string) workspace.Op {
	t.Helper()
	op, err := projector.VoiceWrite(key, at, projector.Origin{By: "test"}, []*coreprofile.VoiceProfile{{ID: id, Name: id}}, nil)
	return later(t, op, err)
}

// A voice belongs to the workspace and holds wherever a project binds it, so a
// member with a limit in any of its projects suggests a change to one, which
// changes no project's log, and an answer to a suggested one is theirs no more
// than the change is.
func TestAdmit_AWriteOfAVoiceGovernsEveryPlace(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for who, tc := range map[string]struct {
				reach, there platauth.CoordinateReach
				want         contextop.Outcome
			}{
				"without a limit":          {nil, nil, contextop.Admitted},
				"with a limit":             {acmeOnly, acmeOnly, contextop.Suggested},
				"with a limit in this one": {acmeOnly, nil, contextop.Suggested},
				"with a limit in another":  {nil, acmeOnly, contextop.Suggested},
			} {
				t.Run(who, func(t *testing.T) {
					w := newRegionWorld(t, open(t))
					p := limitedTo(tc.reach, w.own.ID)
					p.Elsewhere[w.other] = principal.Standing{Permissions: platauth.PermAll, Coordinates: tc.there}
					w.push(t, p, tc.want, voiceOp(t, "house"))
					// What stands as a suggestion reaches no other project's log.
					var logs *admission.Shared
					require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
						logs, err = admission.ReadShared(ctx, tx, w.own.ID)
						return err
					}))
					for _, project := range []string{w.own.ID, w.other} {
						assert.Equal(t, tc.want == contextop.Admitted, logs.Voices(project)["house"] != nil, project)
					}

					waits := voiceOp(t, "docs")
					w.push(t, person(w.own.ID, platauth.PermAll&^platauth.PermManageVoice), contextop.Suggested, waits)
					w.push(t, p, tc.want, answerOp(t, projector.OriginKeep, waits))
				})
			}
		})
	}
}

// A write whose content neither the push nor the log holds, or that does not
// decode, is refused with its id, whoever sends it.
func TestAdmit_AWriteWithoutItsContentIsRefused(t *testing.T) {
	contents := map[string]string{
		projector.KindTerms: `[{"put_concepts":[{"id":"c1","terms":[{"text":"utilize","locale":"en","status":"deprecated"}]}]}]`,
		projector.KindVoice: `[{"create_profiles":[{"id":"house","name":"House"}]}]`,
		projector.KindRules: `[]`,
	}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for kind, text := range contents {
				content := []byte(text)
				digest := workspace.BlobAddress(content)
				for why, tc := range map[string]struct {
					payload string
					blob    []byte
					held    bool
				}{
					"held nowhere":     {payload: `{"by":"test","blob":"` + digest + `"}`},
					"not an op":        {payload: `{"by":"test","steps":"none"}`},
					"with its content": {payload: `{"by":"test","blob":"` + digest + `"}`, blob: content, held: true},
				} {
					t.Run(kind+"/"+why, func(t *testing.T) {
						w := newRegionWorld(t, open(t))
						at = at.Add(time.Second)
						op := workspace.Op{ID: workspace.NewOpID(at, ""), At: at, Project: key, Kind: kind, Payload: []byte(tc.payload)}
						batch := admission.Batch{Ops: []workspace.Op{op}, Pushed: true}
						if tc.blob != nil {
							seg, err := workspace.EncodeSegment(batch.Ops)
							require.NoError(t, err)
							batch.Objects = []platstore.ContextObject{
								{Name: workspace.SegmentName("laptop", op.ID), Data: seg},
								{Name: workspace.BlobObjectName(digest), Data: tc.blob},
							}
						}
						_, err := admit(t, w.s, person(w.own.ID, platauth.PermAll&^platauth.PermManageVoice), w.own, batch)
						if tc.held {
							require.NoError(t, err)
							return
						}
						refused, ok := errors.AsType[*contextop.AdmitError](err)
						require.True(t, ok, "%v", err)
						assert.Equal(t, contextop.RefusedUnreadable, refused.Reason)
						assert.Equal(t, op.ID, refused.Op)
					})
				}
			}
		})
	}
}
