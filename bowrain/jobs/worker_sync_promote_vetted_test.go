package jobs

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// The content memory takes a push's approval only when the review gate
// accepted it, and records the authenticated pusher as the approver. An
// approval the gate refused, for a member without review permission or for a
// tool's token, moves no wording into the content memory.
func TestPushPromotesOnlyTheApprovalsTheGateAccepted(t *testing.T) {
	const item = "en.json"
	const locale = "fr"
	tests := []struct {
		name    string
		auth    review.Authority
		tool    string
		promote bool
	}{
		{"a reviewer's approval", pushAuthority{review: map[string]bool{locale: true}}, "", true},
		{"a member without review permission", pushAuthority{review: map[string]bool{}}, "", false},
		{"a tool's token", pushAuthority{review: map[string]bool{locale: true}}, "dogfood-sync", false},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = tt.auth
			tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), fmt.Sprintf("ws-vetted-%d", i))
			require.NoError(t, err)
			deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })
			pid := fmt.Sprintf("gov-vetted-%d", i)
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))

			push := governedPush{
				projectID: pid, actor: "u-pusher", tool: tt.tool, item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale, Revision: frRevision("Bonjour"),
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					DecidedBy: "claimed@example.com", Updated: "2026-12-21T10:00:00Z",
				}},
			}
			require.NoError(t, push.run(t, deps, fmt.Sprintf("job-vetted-%d", i)))

			entries, err := tm.Entries(t.Context())
			require.NoError(t, err)
			if !tt.promote {
				assert.Empty(t, entries, "a refused approval moves no wording into the content memory")
				return
			}
			require.Len(t, entries, 1, "an accepted approval promotes the pair")
			require.Len(t, entries[0].Origins, 1)
			assert.Equal(t, "u-pusher", entries[0].Origins[0].AddedBy,
				"the approver is the authenticated pusher, never the decider the payload claims")
		})
	}
}
