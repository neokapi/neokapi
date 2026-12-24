package admission_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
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
