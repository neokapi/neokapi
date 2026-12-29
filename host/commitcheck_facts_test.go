package host

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// An agent's edit that changes a value lands, and the result has a finding with
// both values. What a person types is not compared.
func TestApply_ReportsAValueThatAnAgentChanged(t *testing.T) {
	for _, tt := range []struct {
		actor string
		want  []string
	}{
		{actor: "agent", want: []string{`facts.number "40 seconds" is now "30 seconds"`, `facts.date "12 January 2027" is gone`}},
		{actor: "person"},
	} {
		t.Run(tt.actor, func(t *testing.T) {
			noProject(t)
			t.Setenv(EnvActor, tt.actor)
			t.Chdir(t.TempDir())
			app := newToolboxApp(t)
			const file = "launch.md"
			require.NoError(t, os.WriteFile(file, []byte("Check in takes **40** seconds.\n\nIt starts on 12 January 2027.\n"), 0o600))
			recs := inspectJSONL(t, app, file)
			require.Len(t, recs, 2)
			body := changeSetOf(t,
				map[string]any{"op": "set_content", "at": recs[0].Ref, "if_match": recs[0].Rev, "text": "You check in within 30 seconds."},
				map[string]any{"op": "set_content", "at": recs[1].Ref, "if_match": recs[1].Rev, "text": "It starts in winter."})

			preview, err := applyJSON(t, app, NewEnvCommand(t.Context(), "apply"), body, ApplyOptions{DryRun: true})
			require.NoError(t, err)
			require.Equal(t, change.SetPreviewed, preview.Status, "%+v", preview.Ops)
			assert.Equal(t, tt.want, factLinesOf(preview), "a preview has the findings too")

			_, stderr, err := runApply(t, app, NewEnvCommand(t.Context(), "apply"), body, ApplyOptions{})
			require.NoError(t, err)
			for _, line := range []string{
				file + " " + recs[0].Ref.Block + `: reports facts.number: "40 seconds" is now "30 seconds"`,
				file + " " + recs[1].Ref.Block + `: reports facts.date: "12 January 2027" is gone`,
			} {
				if tt.want == nil {
					assert.NotContains(t, stderr, "facts.")
				} else {
					assert.Contains(t, stderr, line)
				}
			}
			got, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Contains(t, string(got), "30 seconds", "a finding that reports lets the edit land")
		})
	}
}

// The words that kapi fix writes are those of a rule, so a number in them is no
// change that an agent made to the text.
func TestFixFiles_ARulesNumberIsNoChangedValue(t *testing.T) {
	noProject(t)
	t.Setenv(EnvActor, "agent")
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("page.md", []byte("Fjord Book 3 opens in 40 seconds.\n"), 0o600))
	app := newToolboxApp(t)
	svc, err := app.ChangeService(t.Context(), ChangeServiceOptions{Origin: "fix"})
	require.NoError(t, err)
	b := recordOf(t, inspectJSONL(t, app, "page.md"), "p")
	res, err := app.ApplyDocFixes(t.Context(), DocFixRequest{
		Service: svc, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, File: "page.md",
		Fixes: []DocFix{{ID: "0", From: "Fjord Book 3", Op: change.Op{Kind: change.KindReplaceText, At: b.Ref, IfMatch: b.Rev,
			Body: &change.ReplaceText{Edits: []change.TextEdit{{Find: new("Fjord Book 3"), Text: "Fjordbook 4"}}}}}},
	})
	require.NoError(t, err)
	require.NotNil(t, res.Result, "%+v", res.Refused)
	assert.Equal(t, change.SetApplied, res.Result.Status)
	assert.Empty(t, factLinesOf(*res.Result))
}

// factLinesOf are the findings about a value in a result, as rule and message.
func factLinesOf(res change.Result) []string {
	var out []string
	for _, d := range res.Docs {
		for _, f := range d.Findings {
			out = append(out, f.Rule+" "+f.Message)
		}
	}
	return out
}
