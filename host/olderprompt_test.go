package host

import (
	"testing"

	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOlderPromptFlag(t *testing.T) {
	parse := func(args ...string) (tool.OlderPrompt, bool, error) {
		cmd := NewEnvCommand(t.Context(), "up")
		AddUpFlags(cmd)
		require.NoError(t, cmd.Flags().Parse(args))
		return olderPromptFlag(cmd)
	}
	p, set, err := parse()
	require.NoError(t, err)
	assert.False(t, set, "unset leaves the decision open")
	assert.Empty(t, p)

	p, set, err = parse("--redraft=keep")
	require.NoError(t, err)
	assert.True(t, set)
	assert.Equal(t, tool.OlderPromptKeep, p)

	p, _, err = parse("--redraft", "redraft")
	require.NoError(t, err)
	assert.Equal(t, tool.OlderPromptRedraft, p)

	_, _, err = parse("--redraft=always")
	assert.ErrorContains(t, err, "--redraft takes keep or redraft")
}

func TestApplyOlderPrompt_HandsOnlyARedraftToATranslateStep(t *testing.T) {
	a := &App{}
	cfg := map[string]any{"provider": "anthropic"}
	assert.NotContains(t, a.applyOlderPrompt("translate", cfg), tool.OlderPromptKey, "keeping is the default")

	a.olderPrompt = tool.OlderPromptRedraft
	assert.Equal(t, tool.OlderPromptRedraft, a.applyOlderPrompt("translate", cfg)[tool.OlderPromptKey])
	assert.NotContains(t, cfg, tool.OlderPromptKey, "the step's own config is not written to")
	assert.NotContains(t, a.applyOlderPrompt("recycle", cfg), tool.OlderPromptKey)
}

func TestPlanLine_ReportsAIOlderPromptTranslations(t *testing.T) {
	plan := UpPlanOutput{FlowCallsProvider: true, Totals: UpPlanScope{
		MissingTarget: 4, Drafts: 4, OlderPrompt: 3, OlderPromptTokens: 1200,
	}}
	kept := formatPlanLine(planUnder(plan, ""))
	assert.Contains(t, kept, "4 stored · 0 AI · ≈0 tokens")
	assert.Contains(t, kept, "3 AI translation(s) made with an older prompt, kept (≈1.2k tokens to translate again with --redraft=redraft)")
	assert.NotContains(t, kept, "draft ")

	again := formatPlanLine(planUnder(plan, tool.OlderPromptRedraft))
	assert.Contains(t, again, "1 stored · 3 AI · ≈1.2k tokens")
	assert.Contains(t, again, "3 AI translation(s) made with an older prompt, translated again")

	// A plan computed under --redraft=redraft already counts them as AI work.
	plan.Redraft = string(tool.OlderPromptRedraft)
	assert.Equal(t, plan.Totals, planUnder(plan, tool.OlderPromptRedraft).Totals)

	assert.NotContains(t, formatPlanLine(UpPlanOutput{Totals: UpPlanScope{MissingTarget: 1, AIRemaining: 1}}), "older prompt")
}

// A connected project's policy decides when --redraft does not: never keeps
// without asking, always translates again, and ask leaves the question open.
func TestProjectRedraftPolicy(t *testing.T) {
	a := &App{}
	_, decided := a.projectRedraft()
	assert.False(t, decided, "no policy leaves the question open")

	for policy, want := range map[venue.RedraftPolicy]tool.OlderPrompt{
		venue.RedraftNever:  tool.OlderPromptKeep,
		venue.RedraftAlways: tool.OlderPromptRedraft,
	} {
		a.SetRedraftPolicy(policy)
		got, decided := a.projectRedraft()
		assert.True(t, decided, policy)
		assert.Equal(t, want, got, policy)
	}
	a.SetRedraftPolicy(venue.RedraftAsk)
	_, decided = a.projectRedraft()
	assert.False(t, decided, "ask leaves it to the person at a terminal")
}

// A run that prints no plan line reports the stored AI translations made with
// an older prompt in its result, with the decision it took.
func TestOlderPromptOutcome(t *testing.T) {
	plan := UpPlanOutput{FlowCallsProvider: true, Totals: UpPlanScope{
		MissingTarget: 4, Drafts: 4, OlderPrompt: 3, OlderPromptTokens: 1200,
	}}
	a := &App{}
	assert.Equal(t, &OlderPromptOutcome{Count: 3, Tokens: 1200, Decision: "keep"},
		a.olderPromptOutcome(planUnder(plan, "")), "undecided, with nobody to ask, keeps them")
	a.olderPrompt = tool.OlderPromptRedraft
	assert.Equal(t, &OlderPromptOutcome{Count: 3, Tokens: 1200, Decision: "redraft"},
		a.olderPromptOutcome(planUnder(plan, a.olderPrompt)))
	assert.Nil(t, a.olderPromptOutcome(UpPlanOutput{Totals: UpPlanScope{MissingTarget: 1}}))
}
