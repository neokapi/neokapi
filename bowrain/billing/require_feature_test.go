package billing

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RequireFeature lets an entitled workspace, or one with no plan (billing not
// configured), through without writing anything. It refuses any other with
// the 403 and returns ErrFeatureNotInPlan, so the handler that called it stops.
func TestRequireFeature(t *testing.T) {
	cases := []struct {
		plan    string
		refused bool
	}{
		{"", false},
		{string(PlanNone), true},
		{string(PlanTeam), false},
	}
	for _, tc := range cases {
		t.Run("plan "+tc.plan, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
			if tc.plan != "" {
				c.Set(contextKeyWorkspacePlan, tc.plan)
			}
			blocked := 0
			err := RequireFeature(c, FeatureConnectorsGit, func(string, string, map[string]any) { blocked++ })
			if !tc.refused {
				require.NoError(t, err)
				assert.Zero(t, rec.Body.Len(), "nothing is written for an entitled request")
				assert.Zero(t, blocked)
				return
			}
			require.ErrorIs(t, err, ErrFeatureNotInPlan)
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Body.String(), `"upgrade_required"`)
			assert.Equal(t, 1, blocked)
		})
	}
}
