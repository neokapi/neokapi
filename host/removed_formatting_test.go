package host

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
)

const (
	formattedPage = `<p>Read the <a href="https://old.example/guide">shop guide</a> before you <b>order</b>.</p>` + "\n"
	plainPage     = "<p>Read the shop guide before you order.</p>\n"

	linkRemoved = `hyperlink on "shop guide" is no longer in the text (<x id="1"/>)`
	boldRemoved = `bold on "order" is no longer in the text (<x id="2"/>)`
)

// kapi apply writes plain text over a link and a bold word, and its answer
// lists both, for a person and as JSON.
func TestApply_ReportsRemovedFormatting(t *testing.T) {
	noProject(t)
	t.Chdir(t.TempDir())
	app := newToolboxApp(t)
	apply := func(opts ApplyOptions) (string, change.Result, error) {
		require.NoError(t, os.WriteFile("guide.html", []byte(formattedPage), 0o644))
		p := recordOf(t, inspectJSONL(t, app, "guide.html"), "p")
		body := changeSetOf(t, map[string]any{"op": "set_content", "at": p.Ref, "if_match": p.Rev, "text": "Read the shop guide before you order."})
		if opts.JSON {
			res, err := applyJSON(t, app, NewEnvCommand(t.Context(), "apply"), body, opts)
			return "", res, err
		}
		_, stderr, err := runApply(t, app, NewEnvCommand(t.Context(), "apply"), body, opts)
		return stderr, change.Result{}, err
	}

	_, res, err := apply(ApplyOptions{JSON: true})
	require.NoError(t, err, "removed formatting is reported and does not reject the edit")
	got, err := os.ReadFile("guide.html")
	require.NoError(t, err)
	assert.Equal(t, plainPage, string(got))
	require.Len(t, res.Ops, 1)
	assert.Equal(t, []change.Finding{
		{Rule: change.RuleFormattingRemoved, Message: linkRemoved},
		{Rule: change.RuleFormattingRemoved, Message: boldRemoved},
	}, res.Ops[0].Findings)

	text, _, err := apply(ApplyOptions{})
	require.NoError(t, err)
	assert.Contains(t, text, "formatting.removed: "+linkRemoved)
	assert.Contains(t, text, "formatting.removed: "+boldRemoved)
}
