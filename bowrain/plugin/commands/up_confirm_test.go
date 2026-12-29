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

	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack); balance 1,200, covering all AI work.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 1200, CoversAllAI: true}))
	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack); balance 10, covering ~2 of 4 AI translations. To translate the rest, add an AI key of your own in the workspace settings.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 10, CoversAIUnits: 2}))
	for balance, missing := range map[int64]string{0: "~20", -5000: "~5,000"} {
		assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack). The credits of this workspace are used up, and "+missing+" are missing. To translate, add an AI key of your own in the workspace settings.\n",
			line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: balance}))
	}
	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack); balance 10, covering ~2 of 4 AI translations. To translate the rest, buy credits, or add an AI key of your own in the workspace settings.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 10, CoversAIUnits: 2, Purchasable: true}))
	assert.Equal(t, "~20 credits for the AI work (~$0.01 at the price of a credit pack). The credits of this workspace are used up, and ~20 are missing. To translate, buy credits, or add an AI key of your own in the workspace settings.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Purchasable: true}))
	assert.Equal(t, "~20 credits for the AI work. This workspace has no credit limit.\n",
		line(apiclient.ConvergenceEstimateCredits{EstimatedCredits: 20, EstimatedUSD: 0.01, Balance: 1<<62 - 1, Unlimited: true, CoversAllAI: true}))
}

// A run with no AI work needs no credits, so the estimate shows no balance.
func TestPrintEstimate_NoCreditsWithoutAIWork(t *testing.T) {
	var out strings.Builder
	printEstimate(&out, &apiclient.ConvergenceEstimate{
		Totals:  apiclient.ConvergenceEstimateTotals{Pending: 4, ViaMemory: 4},
		Credits: &apiclient.ConvergenceEstimateCredits{Balance: -5000, CoversAllAI: true},
	})
	assert.Contains(t, out.String(), "4 pending")
	assert.NotContains(t, out.String(), "Credits")
}

// A workspace on an AI provider of its own needs no credits for the AI work.
func TestPrintEstimate_OwnAI(t *testing.T) {
	var out strings.Builder
	printEstimate(&out, &apiclient.ConvergenceEstimate{
		Totals: apiclient.ConvergenceEstimateTotals{Pending: 196, ViaAI: 196, TokenEstimate: 5145},
		OwnAI:  true,
	})
	assert.Contains(t, out.String(), "196 pending · content memory 0 (free) · AI 196 · ~5,100 tokens.\n")
	assert.Contains(t, out.String(), "  Credits: none needed. The workspace uses its own AI.\n")

	out.Reset()
	printEstimate(&out, &apiclient.ConvergenceEstimate{Totals: apiclient.ConvergenceEstimateTotals{Pending: 4, ViaMemory: 4}, OwnAI: true})
	assert.NotContains(t, out.String(), "Credits")
}

// A text that a run leaves to a person is shown, also when the run has nothing
// else to do.
func TestPrintEstimate_LeftForAPerson(t *testing.T) {
	print := func(totals apiclient.ConvergenceEstimateTotals) string {
		var out strings.Builder
		printEstimate(&out, &apiclient.ConvergenceEstimate{Totals: totals})
		return out.String()
	}
	assert.Contains(t, print(apiclient.ConvergenceEstimateTotals{NeedsPerson: 1200}),
		"  Translate: nothing pending over the ready source.\n  Left for a person: 1,200 blocks that AI could not draft. Translate them yourself, or change the originals.\n")
	assert.Contains(t, print(apiclient.ConvergenceEstimateTotals{Pending: 2, ViaAI: 2, NeedsPerson: 1}),
		"  Left for a person: 1 block that AI could not draft. Translate it yourself, or change the original.\n")
	assert.NotContains(t, print(apiclient.ConvergenceEstimateTotals{Pending: 2}), "Left for a person")
}

func TestGrouped(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", -999: "-999", -1000: "-1,000", 1359815: "1,359,815", -51802: "-51,802"} {
		assert.Equal(t, want, grouped(n))
	}
}

func TestRounded(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 7: "7", 99: "99", 104: "100", 105: "110", 995: "1,000", 22_466: "22,000", 1_359_815: "1,400,000"} {
		assert.Equal(t, want, rounded(n))
	}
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
