package prompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/surface"
)

// TestTranslateCarriesTheLimit: a block's limit, resolved for the target
// language, reaches the model as a rule on the single path and as a field of
// its segment on the batch path, and moves the context digest.
func TestTranslateCarriesTheLimit(t *testing.T) {
	limit := constraint.Constraint{MaxChars: 20, Kind: "button", Allowance: map[string]constraint.Percent{"nb": 15}}.For("nb")
	p := Translate{SourceLocale: "en", TargetLocale: "nb"}

	turns := p.SingleWithContext("Save changes", false, Context{Limit: limit})
	assert.Contains(t, turns[0].Text, "at most 23 characters (20 + 15% for nb); element: button")
	assert.NotContains(t, turns[1].Text, "23", "the user turn stays the content alone")

	plain := p.SingleWithContext("Save changes", false, Context{})
	assert.NotContains(t, plain[0].Text, "constrained slot")

	assert.NotEmpty(t, Context{Limit: limit}.Digest())
	assert.Empty(t, Context{}.Digest())

	segs := BatchSegments([]string{"Save changes", "Cancel"})
	segs[0].Limit = SegmentLimitOf(limit)
	batch := p.Batch(segs)
	assert.Contains(t, batch[0].Text, "A segment may carry `limit`")
	var payload struct {
		Segments []BatchSegment `json:"segments"`
	}
	require.NoError(t, json.Unmarshal([]byte(batch[1].Text), &payload))
	require.NotNil(t, payload.Segments[0].Limit)
	assert.Equal(t, 23, payload.Segments[0].Limit.MaxChars)
	assert.Nil(t, payload.Segments[1].Limit)

	unlimited := p.Batch(BatchSegments([]string{"Save changes"}))
	assert.False(t, strings.Contains(unlimited[0].Text, "`limit`"))
}

// TestTranslateCarriesTheSurfaceGuidance: the surface, the slot kind and the
// surface's guidance reach the model, the guidance as a target to aim for
// unless a person marked it to fail.
func TestTranslateCarriesTheSurfaceGuidance(t *testing.T) {
	phone := &surface.Profile{ID: "phone", FormFactor: "phone", Modality: surface.ModalityScreen,
		Slots: map[string]surface.Slot{"button": {MaxChars: 20, MaxLines: 1}, "heading": {MaxChars: 30, Fails: true}}}
	c := constraint.Constraint{Kind: "button", Surface: "phone", Profile: phone, Allowance: map[string]constraint.Percent{"nb": 15}}
	p := Translate{SourceLocale: "en", TargetLocale: "nb"}

	system := p.SingleWithContext("Save changes", false, Context{Limit: c.For("nb")})[0].Text
	assert.Contains(t, system, "The translation fills this slot:")
	assert.Contains(t, system, "element: button, surface: phone, modality: screen")
	assert.Contains(t, system, "Aim to stay within them")
	assert.Contains(t, system, "about 23 characters (20 + 15% for nb), 1 line")
	assert.NotContains(t, system, "must meet these limits", "guidance alone is not a hard limit")

	c.Kind = "heading"
	assert.Contains(t, p.SingleWithContext("Welcome", false, Context{Limit: c.For("nb")})[0].Text, "The surface sets these lengths",
		"guidance marked to fail is stated as binding")

	seg := SegmentLimitOf(c.For("nb"))
	require.NotNil(t, seg.Guide)
	assert.Equal(t, "phone", seg.Surface)
	assert.True(t, seg.Guide.Binding)
}
