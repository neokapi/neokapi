package admission_test

import (
	"context"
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
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The effect of a suggestion is read as a keep of today would have it: beside
// what stands now, however old the suggestion is. Its revision moves with
// anything it would change and with nothing else.
func TestEffectOf_IsWhatAKeepWouldChangeNow(t *testing.T) {
	put := func(id, definition string) projector.TermsChange {
		return projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: id, Definition: definition}}}
	}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, otherID := sharedWorkspace(t, s)
			write := func(p principal.Principal, proj admission.Project, change projector.TermsChange, want contextop.Outcome) workspace.Op {
				t.Helper()
				at = at.Add(time.Second)
				op, err := projector.TermsWrite(proj.Key, at, projector.Origin{By: "test"}, change)
				require.NoError(t, err)
				op.ID = workspace.NewOpID(at, "")
				judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}})
				require.NoError(t, err)
				got, _ := judged.Outcome(op.ID)
				require.Equal(t, want, got)
				return op
			}
			effectOf := func(op workspace.Op) (admission.Effect, string, error) {
				t.Helper()
				var out admission.Effect
				err := s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
					var err error
					out, err = admission.EffectOf(ctx, tx, proj, op.ID)
					return err
				})
				if err != nil {
					return out, "", err
				}
				revision, err := out.Revision()
				require.NoError(t, err)
				return out, revision, nil
			}
			owner, member := person(proj.ID, manage), person(proj.ID, platauth.PermViewContent|platauth.PermTranslate)
			member.UserID = "grace"

			first := write(owner, proj, put("c-1", "as it was"), contextop.Admitted)
			suggested := write(member, proj, put("c-1", "as suggested"), contextop.Suggested)
			effect, before, err := effectOf(suggested)
			require.NoError(t, err)
			require.Len(t, effect.Concepts, 1)
			assert.Equal(t, "as it was", effect.Concepts[0].Before.Concept.Definition)
			assert.Equal(t, "as suggested", effect.Concepts[0].After.Concept.Definition)
			assert.False(t, effect.Elsewhere())

			write(owner, proj, put("c-2", "another concept"), contextop.Admitted)
			_, same, err := effectOf(suggested)
			require.NoError(t, err)
			assert.Equal(t, before, same, "another concept does not make it stale")

			write(owner, proj, put("c-1", "edited since"), contextop.Admitted)
			effect, moved, err := effectOf(suggested)
			require.NoError(t, err)
			require.Len(t, effect.Concepts, 1)
			assert.Equal(t, "edited since", effect.Concepts[0].Before.Concept.Definition, "a keep would undo the edit")
			assert.Equal(t, "as suggested", effect.Concepts[0].After.Concept.Definition)
			assert.NotEqual(t, before, moved)

			// An edit that reads the same is a version of its own.
			write(owner, proj, put("c-1", "edited since"), contextop.Admitted)
			_, again, err := effectOf(suggested)
			require.NoError(t, err)
			assert.NotEqual(t, moved, again)

			write(owner, proj, put("c-1", "as suggested"), contextop.Admitted)
			effect, _, err = effectOf(suggested)
			require.NoError(t, err)
			assert.False(t, effect.Changes(), "the concept says it already")

			// A concept of the other project alone.
			theirs := put("c-theirs", "theirs")
			other := admission.Project{ID: otherID, Key: otherKey}
			write(person(otherID, manage), other, theirs, contextop.Admitted)
			effect, _, err = effectOf(write(member, proj, put("c-theirs", "ours"), contextop.Suggested))
			require.NoError(t, err)
			assert.True(t, effect.Elsewhere())
			removal := write(member, proj, projector.TermsChange{DeleteConcepts: []string{"c-theirs", "c-2"}}, contextop.Suggested)
			effect, _, err = effectOf(removal)
			require.NoError(t, err)
			require.Len(t, effect.Concepts, 1, "a log removes what it holds")
			assert.Equal(t, "c-2", effect.Concepts[0].ID)
			assert.Nil(t, effect.Concepts[0].After)

			_, _, err = effectOf(first)
			assert.True(t, admission.IsNotWaiting(err), "a write in force is no suggestion")
			drop, err := projector.DropSuggestion(suggested, at)
			require.NoError(t, err)
			at = at.Add(time.Second)
			drop.ID = workspace.NewOpID(at, "")
			_, err = admit(t, s, owner, proj, admission.Batch{Ops: []workspace.Op{drop}})
			require.NoError(t, err)
			_, _, err = effectOf(suggested)
			assert.True(t, admission.IsNotWaiting(err), "a dropped one waits no more")
		})
	}
}

// A write the server records goes to the log of every project it reaches, and a
// keep goes to each log that holds the suggestion. The effect is that of the
// whole keep, whichever of the logs it is read from.
func TestEffectOf_OfASuggestionSeveralLogsHold(t *testing.T) {
	define := func(id, definition string) projector.TermsChange {
		return projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: id, Definition: definition}}}
	}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			a, otherID := sharedWorkspace(t, s)
			b := admission.Project{ID: otherID, Key: otherKey}
			third := &platstore.Project{Name: "Third", DefaultSourceLanguage: model.LocaleEnglish, WorkspaceID: "ws-shared"}
			require.NoError(t, s.CreateProject(t.Context(), third))
			c := admission.Project{ID: third.ID, Key: "third-key"}
			_, err := s.BindContextKey(t.Context(), c.ID, string(c.Key))
			require.NoError(t, err)

			record := func(want contextop.Outcome, op workspace.Op, in ...admission.Project) workspace.Op {
				t.Helper()
				perms := platauth.PermAll
				if want == contextop.Suggested {
					perms = platauth.PermViewContent | platauth.PermTranslate
				}
				for _, proj := range in {
					op.Project = proj.Key
					p := person(proj.ID, perms)
					p.Workspace = perms
					judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
					require.NoError(t, err)
					require.Equal(t, []string{op.ID}, judged.IDs(want))
				}
				return op
			}
			read := func(op workspace.Op, from admission.Project) (effect admission.Effect, revision string) {
				t.Helper()
				require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
					effect, err = admission.EffectOf(ctx, tx, from, op.ID)
					return err
				}))
				revision, err := effect.Revision()
				require.NoError(t, err)
				return effect, revision
			}
			both := []string{a.ID, b.ID}
			slices.Sort(both)

			added := record(contextop.Suggested, changeOp(t, define("c-new", "as suggested")), a, b)
			effect, fromA := read(added, a)
			require.Len(t, effect.Concepts, 1)
			assert.Nil(t, effect.Concepts[0].Before)
			assert.Equal(t, both, effect.Concepts[0].After.Projects)
			assert.False(t, effect.Elsewhere())
			_, fromB := read(added, b)
			assert.Equal(t, fromA, fromB, "each log reads the same keep")

			drop, err := projector.DropSuggestion(added, at)
			require.NoError(t, err)
			at = at.Add(time.Second)
			drop.ID, drop.Project = workspace.NewOpID(at, ""), b.Key
			_, err = admit(t, s, person(b.ID, platauth.PermAll), b, admission.Batch{Ops: []workspace.Op{drop}})
			require.NoError(t, err)
			effect, moved := read(added, a)
			assert.Equal(t, []string{a.ID}, effect.Concepts[0].After.Projects, "project B dropped its own")
			assert.NotEqual(t, fromA, moved)

			// A concept of A and B, which C does not have.
			record(contextop.Admitted, changeOp(t, define("c-two", "as it was")), a, b)
			changed := record(contextop.Suggested, changeOp(t, define("c-two", "as suggested")), a, b)
			effect, before := read(changed, b)
			require.Len(t, effect.Concepts, 1)
			assert.Equal(t, both, effect.Concepts[0].Before.Projects)
			assert.Equal(t, both, effect.Concepts[0].After.Projects)
			gone, err := projector.TermsChange{DeleteConcepts: []string{"c-two"}}.Over(map[string]termtypes.Concept{"c-two": define("c-two", "as it was").PutConcepts[0]})
			require.NoError(t, err)
			record(contextop.Admitted, changeOp(t, gone), b)
			effect, moved = read(changed, a)
			assert.Equal(t, []string{a.ID}, effect.Concepts[0].Before.Projects)
			assert.Equal(t, both, effect.Concepts[0].After.Projects, "the keep brings it back to project B")
			assert.NotEqual(t, before, moved)

			// What one of the two holds is theirs to keep, and what C alone
			// holds is not.
			record(contextop.Admitted, changeOp(t, define("c-b", "of project B")), b)
			effect, _ = read(record(contextop.Suggested, changeOp(t, define("c-b", "of both")), a, b), a)
			assert.False(t, effect.Elsewhere())
			assert.Equal(t, []string{b.ID}, effect.Concepts[0].Before.Projects)
			record(contextop.Admitted, changeOp(t, define("c-third", "of project C")), c)
			effect, _ = read(record(contextop.Suggested, changeOp(t, define("c-third", "of both")), a, b), a)
			assert.True(t, effect.Elsewhere())
		})
	}
}
