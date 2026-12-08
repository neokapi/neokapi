package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// A push's ledger is judged by the principal its commit recorded. A claim is
// the claim principal of the project it claims, whatever permissions the
// manifest recorded beside it, and only for that project. A recorded
// principal with no member that is not a claim, the system's included, is
// never taken.
func TestPushPrincipal_TakesOnlyAMemberOrTheClaimOfThisProject(t *testing.T) {
	member := principal.Principal{Kind: principal.Person, UserID: "ann", ProjectID: "p-1", Project: platauth.PermAll}
	inflated := principal.Principal{Kind: principal.Claim, ProjectID: "p-1", Project: platauth.PermAll}
	for _, tc := range []struct {
		name    string
		carried *principal.Principal
		claim   string
		actor   string
		want    *principal.Principal
	}{
		{name: "the member who committed it", carried: &member, actor: "ann", want: &member},
		{name: "another member than the actor", carried: &member, actor: "bo"},
		{name: "a claim recorded with every permission", carried: &inflated, want: new(principal.ClaimOf("p-1"))},
		{name: "a claim of another project", carried: &principal.Principal{Kind: principal.Claim, ProjectID: "p-2"}},
		{name: "the system", carried: &principal.Principal{Kind: principal.System, ProjectID: "p-1", Project: platauth.PermAll}},
		{name: "a claim the context names", claim: "p-1", want: new(principal.ClaimOf("p-1"))},
		{name: "a claim of another project the context names", claim: "p-2"},
		{name: "nobody"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withClaim(t.Context(), tc.claim)
			if tc.carried != nil {
				ctx = principal.WithContext(ctx, *tc.carried)
			}
			got, err := pushPrincipal(ctx, "p-1", tc.actor)
			if tc.want == nil {
				require.ErrorIs(t, err, errNoPushPrincipal)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, *tc.want, got)
		})
	}
}
