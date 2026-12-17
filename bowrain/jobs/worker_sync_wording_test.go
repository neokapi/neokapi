package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPushReviewGovernance_NewWordingIsANewApproval covers a push that sends
// other wording, or another source, at the status an approved translation
// holds. The approval is of the earlier pairing, so the push asks for a new
// one.
func TestPushReviewGovernance_NewWordingIsANewApproval(t *testing.T) {
	const item, locale = "en.json", "fr"
	for name, tc := range map[string]struct {
		source, target string
		allowed        bool
		want           model.TargetStatus
	}{
		"other wording without review permission":  {"Hello", "Salut", false, model.TargetStatusTranslated},
		"another source without review permission": {"Hello there", "Bonjour", false, model.TargetStatusTranslated},
		"other wording with review permission":     {"Hello", "Salut", true, model.TargetStatusEstablished},
		"the same pairing without permission":      {"Hello", "Bonjour", false, model.TargetStatusEstablished},
	} {
		t.Run(name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}}
			pid := "wording-" + t.Name()
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
			require.NoError(t, governedPush{
				projectID: pid, actor: "u-reviewer", item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale,
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"), Updated: "2026-09-03T10:00:00Z",
				}},
			}.run(t, deps, "job-approved"))
			require.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))

			deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: tc.allowed}}
			require.NoError(t, governedPush{
				projectID: pid, actor: "u-other", item: item,
				blocks: []*model.Block{reviewedBlock("b1", tc.source, locale, tc.target, model.TargetStatusEstablished)},
			}.run(t, deps, "job-other"))
			assert.Equal(t, tc.want, storedTarget(t, deps, pid, item, locale))
			t.Logf("refusals: %+v", jobGovernance(t, deps, "push-job-other").Refusals)
		})
	}
}
