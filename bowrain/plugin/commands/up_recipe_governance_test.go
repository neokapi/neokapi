package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/transfer"
)

// recipeGovernancePush is a push whose recipe governance ended in state.
func recipeGovernancePush(state host.GovernanceState) *transfer.PushResult {
	return &transfer.PushResult{RecipeGovernance: host.GovernanceStage{
		State: state, Op: "0vgg0vbexnmgk32r65p0eeg9", Base: "0vgg0vaaaaaaaaaaaaaaaaaa", Head: "0vgg0vcccccccccccccccccc",
	}}
}

// TestReportRecipeGovernance_TextMatchesPushFooter asserts up's push phase
// says what the push did with the recipe's governance, in the lines `kapi
// push` prints.
func TestReportRecipeGovernance_TextMatchesPushFooter(t *testing.T) {
	for _, state := range []host.GovernanceState{host.GovernanceWritten, host.GovernanceBehind} {
		cmd, stdout, stderr := voiceReportCmd()
		require.NoError(t, reportRecipeGovernance(cmd, nil, recipeGovernancePush(state), false))
		got := stderr.String()
		require.NotEmpty(t, got)
		assert.Empty(t, stdout.String())

		var push strings.Builder
		require.NoError(t, output.PushOutput{UpToDate: true, RecipeGovernance: recipeGovernanceOutput(recipeGovernancePush(state))}.FormatText(&push))
		assert.Contains(t, push.String(), got, "kapi push prints the same lines")
	}
}

// TestReportRecipeGovernance_JSONLine asserts --json carries the report as one
// NDJSON record of type "recipe_governance".
func TestReportRecipeGovernance_JSONLine(t *testing.T) {
	cmd, stdout, stderr := voiceReportCmd()
	require.NoError(t, reportRecipeGovernance(cmd, nil, recipeGovernancePush(host.GovernanceWritten), true))
	assert.Empty(t, stderr.String())
	var line struct {
		Type  string `json:"type"`
		State string `json:"state"`
		Write string `json:"write"`
		Base  string `json:"base"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &line))
	assert.Equal(t, "recipe_governance", line.Type)
	assert.Equal(t, "written", line.State)
	assert.Equal(t, "0vgg0vbexnmgk32r65p0eeg9", line.Write)
	assert.Equal(t, "0vgg0vaaaaaaaaaaaaaaaaaa", line.Base)
}

// TestReportRecipeGovernance_SilentWhenAgreed asserts a push whose recipe
// agrees with the server, or that has no venue governance, prints nothing.
func TestReportRecipeGovernance_SilentWhenAgreed(t *testing.T) {
	for _, pr := range []*transfer.PushResult{{BlocksPushed: 1}, recipeGovernancePush(host.GovernanceAgreed), recipeGovernancePush(host.GovernanceUnchanged)} {
		for _, jsonOut := range []bool{false, true} {
			cmd, stdout, stderr := voiceReportCmd()
			require.NoError(t, reportRecipeGovernance(cmd, nil, pr, jsonOut))
			assert.Empty(t, stdout.String())
			assert.Empty(t, stderr.String())
		}
	}
}
