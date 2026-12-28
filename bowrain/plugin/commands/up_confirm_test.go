package commands

import (
	"strings"
	"testing"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/stretchr/testify/assert"
)

// The estimate shows the balance of a workspace that buys credits. A workspace
// without a limit has neither a price nor a balance.
func TestPrintEstimate_Credits(t *testing.T) {
	line := func(credits apiclient.ConvergenceEstimateCredits) string {
		var out strings.Builder
		printEstimate(&out, &apiclient.ConvergenceEstimate{
			Totals:  apiclient.ConvergenceEstimateTotals{Pending: 4, ViaAI: 4, TokenEstimate: 20},
			Credits: &credits,
		})
		_, after, found := strings.Cut(out.String(), "  Credits: ")
		assert.True(t, found, out.String())
		return after
	}

	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack); balance 1200, covering all AI work.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 1200, CoversAllAI: true}))
	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack); balance 10, covering ~2 of 4 AI translations. Add credits to translate the rest.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 10, CoversAIUnits: 2}))
	for _, balance := range []int64{0, -5000} {
		assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack). The credits of this workspace are used up. Add credits to translate with AI.\n",
			line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: balance}))
	}
	assert.Equal(t, "~20 credits for the AI work. This workspace has no credit limit.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 1<<62 - 1, Unlimited: true, CoversAllAI: true}))
}

// TestRunNeedsConfirm covers the `kapi up` server-run confirmation gate (epic
// 019, theme B3): a run is gated only when it does paid AI work AND that work
// either exceeds the balance or crosses the size threshold.
func TestRunNeedsConfirm(t *testing.T) {
	tests := []struct {
		name string
		est  *apiclient.ConvergenceEstimate
		want bool
	}{
		{
			name: "no AI work never prompts",
			est: &apiclient.ConvergenceEstimate{
				Totals: apiclient.ConvergenceEstimateTotals{Pending: 100, ViaMemory: 100, ViaAI: 0, TokenEstimate: 0},
			},
			want: false,
		},
		{
			name: "small AI work covered by balance does not prompt",
			est: &apiclient.ConvergenceEstimate{
				Totals:  apiclient.ConvergenceEstimateTotals{ViaAI: 10, TokenEstimate: 400},
				Credits: &apiclient.ConvergenceEstimateCredits{CoversAllAI: true},
			},
			want: false,
		},
		{
			name: "AI work exceeding balance prompts",
			est: &apiclient.ConvergenceEstimate{
				Totals:  apiclient.ConvergenceEstimateTotals{ViaAI: 10, TokenEstimate: 400},
				Credits: &apiclient.ConvergenceEstimateCredits{CoversAllAI: false, CoversAIUnits: 3},
			},
			want: true,
		},
		{
			name: "large AI work prompts even when covered",
			est: &apiclient.ConvergenceEstimate{
				Totals:  apiclient.ConvergenceEstimateTotals{ViaAI: 5000, TokenEstimate: confirmAITokenThreshold + 1},
				Credits: &apiclient.ConvergenceEstimateCredits{CoversAllAI: true},
			},
			want: true,
		},
		{
			name: "large AI work with no billing (self-hosted) still prompts on size",
			est: &apiclient.ConvergenceEstimate{
				Totals: apiclient.ConvergenceEstimateTotals{ViaAI: 5000, TokenEstimate: confirmAITokenThreshold + 1},
			},
			want: true,
		},
		{
			name: "nil estimate never prompts",
			est:  nil,
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, runNeedsConfirm(tc.est))
		})
	}
}
