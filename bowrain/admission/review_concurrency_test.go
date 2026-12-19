package admission_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
)

// Pushes to two projects of one workspace, at once, each putting the same
// concepts: one bans a term, the other only defines it. Every push reads the
// other project's log under the workspace's lock, so neither can land between
// another's reading and its commit, none deadlocks, and the ban waits however
// the two interleave.
func TestReview_ConcurrentPushesToTwoProjects(t *testing.T) {
	s, err := openPostgres(t)
	require.NoError(t, err)
	ps := scaled(t, s, 2, 0)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	waited := make(chan int, 40)
	for round := range 20 {
		for i, p := range ps {
			status, definition := model.TermApproved, fmt.Sprint("defined in ", i)
			if i == 0 {
				status, definition = model.TermForbidden, ""
			}
			op := scaleOp(t, p.Key, fmt.Sprint("shared-", round), status, definition)
			wg.Go(func() {
				who := managerOf(p.ID)
				errs <- s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
					j, err := admission.Admit(ctx, tx, who, p, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
					waited <- len(j.IDs(contextop.Suggested))
					return err
				})
			})
		}
	}
	wg.Wait()
	close(errs)
	close(waited)
	for err := range errs {
		require.NoError(t, err)
	}
	total := 0
	for n := range waited {
		total += n
	}
	assert.Equal(t, 20, total, "each ban waits, and each definition lands")
}
