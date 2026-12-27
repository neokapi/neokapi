package host

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A push that left governed terms waiting for review names them, the
// change-set and its review page, in text and in JSON.
func TestContextPush_NamesWhatWaitsForReview(t *testing.T) {
	push := ContextPush{Pushed: 1, Review: &ContextReview{
		Waiting: []string{"banword", "otherword"}, ChangesetID: "cs-9",
		URL: "https://bowrain.example/acme/context/changes/cs-9",
	}}
	var text bytes.Buffer
	require.NoError(t, push.FormatText(&text))
	assert.Contains(t, text.String(), "2 terms wait for review in change-set cs-9: banword, otherword. They take effect when it merges.")

	one := ContextPush{Review: &ContextReview{Waiting: []string{"banword"}, ChangesetID: "cs-9"}}
	var single bytes.Buffer
	require.NoError(t, one.FormatText(&single))
	assert.Contains(t, single.String(), "1 term waits for review in change-set cs-9: banword. It takes effect when it merges.")
	assert.Contains(t, text.String(), "Review it at https://bowrain.example/acme/context/changes/cs-9")

	raw, err := json.Marshal(push)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	assert.Equal(t, map[string]any{
		"waiting": []any{"banword", "otherword"}, "changeset_id": "cs-9",
		"url": "https://bowrain.example/acme/context/changes/cs-9",
	}, doc["review"])

	push.Review = nil
	text.Reset()
	require.NoError(t, push.FormatText(&text))
	assert.NotContains(t, text.String(), "wait for review")

	push.LeftToReview = []string{`"use", not "boat"`}
	require.NoError(t, push.FormatText(&text))
	assert.Contains(t, text.String(), `Your decision on 1 rule is saved as a suggestion: "use", not "boat". Somebody else's change to it already waits for review, and a reviewer decides.`)

	push.OutsideRegion = []string{"ship"}
	require.NoError(t, push.FormatText(&text))
	assert.Contains(t, text.String(), "1 term is outside the region you manage: ship. The change that contains it is saved as a suggestion, and a reviewer decides.")

	push.InEffect = []string{"wharf"}
	require.NoError(t, push.FormatText(&text))
	assert.Contains(t, text.String(), "In effect: wharf. You own the workspace and nobody else can approve this")
}
