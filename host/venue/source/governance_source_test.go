package source

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// A venue that refuses a source approval counts the refusal under a reason of
// its own and names no unit. The project then keeps its approval record, for
// a later push to carry, and retires the refused approvals of a translation
// that the same report names.
func TestRetireRefusedVerdicts_KeepsARefusedSourceApproval(t *testing.T) {
	for _, reason := range []string{venue.RefusedSourceApproval, venue.RefusedSeparationOfDuties} {
		t.Run(reason, func(t *testing.T) {
			a := &host.App{}
			defer a.Shutdown()
			c, _ := committedProject(t, a, approvedUnit("greeting", "en"), approvedUnit("greeting", "fr"))

			retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
				Refusals: []venue.DecisionRefusal{
					{Locale: "en", Kind: venue.VerdictApproval, Reason: reason, Count: 1},
					{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedNoReviewPermission, Count: 1},
				},
				UnitsTruncated: true,
			})
			require.NoError(t, err)
			assert.Equal(t, 1, retired, "the refused approval of the translation is retired")

			after, err := c.projectDecisions(t.Context())
			require.NoError(t, err)
			var verdicts []string
			for _, d := range after {
				if d.CarriesVerdict() {
					verdicts = append(verdicts, d.Variant)
				}
			}
			assert.Equal(t, []string{"en"}, verdicts,
				"the source approval is still the project's to send, and the translation's is not")
		})
	}
}
