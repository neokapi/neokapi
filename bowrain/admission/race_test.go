package admission_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Two admissions racing on one concept from two projects of a workspace are
// judged one after the other. An administrator puts c-race in the other
// project and holds the transaction open; a member who manages terms in
// this project alone then puts c-race here. The member's admission waits on
// the workspace's lock, reads the landing once the first commits, finds the
// concept in the other project too, and stands as a suggestion. Without the
// lock it would read the landing before the first committed and be admitted.
func TestAdmit_RacingAdmissionsAreJudgedAgainstTheLandingTheyLandIn(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			ctx := t.Context()
			own, otherID := sharedWorkspace(t, s)
			other := admission.Project{ID: otherID, Key: otherKey}

			at = at.Add(time.Second)
			first, err := projector.TermsWrite(otherKey, at, projector.Origin{By: "test"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-race"}}})
			require.NoError(t, err)
			first.ID = workspace.NewOpID(at, "")
			second := changeOp(t, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-race"}}})

			entered := make(chan struct{})
			release := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- s.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
					if _, err := admission.Admit(ctx, tx, person(otherID, manage), other, admission.Batch{Ops: []workspace.Op{first}}); err != nil {
						return err
					}
					close(entered)
					<-release
					return nil
				})
			}()
			<-entered
			// The first admission holds its transaction open. It is released
			// a little after the second has begun, so a second that did not
			// wait would read the landing before the first commits. The
			// outcome does not depend on the delay.
			time.AfterFunc(200*time.Millisecond, func() { close(release) })

			member := person(own.ID, manage)
			member.Workspace = platauth.PermViewContent | platauth.PermTranslate
			judged, err := admit(t, s, member, own, admission.Batch{Ops: []workspace.Op{second}})
			require.NoError(t, err)
			require.NoError(t, <-done)
			got, _ := judged.Outcome(second.ID)
			assert.Equal(t, contextop.Suggested, got, "the second admission is judged against the landing the first committed")
		})
	}
}
