//go:build js && wasm

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// entityRun is a character reference as the HTML reader keeps it.
func entityRun(id, data string) model.Run {
	return model.PhR(model.PlaceholderRun{ID: id, Type: "code:entity", Data: data})
}

// The lab's word-rule overlay finds a term beside a character reference the
// way `kapi check` does, and a term a reference spells an edge of carries the
// page's spelling.
func TestVoiceOverlayReadsCharacterReferences(t *testing.T) {
	cases := []struct {
		name    string
		runs    []model.Run
		spelled string
	}{
		{"before a reference", []model.Run{model.TextR("utilize"), entityRun("1", "&amp;"), model.TextR("more")}, ""},
		{"after a reference", []model.Run{model.TextR("word"), entityRun("1", "&nbsp;"), model.TextR("login")}, ""},
		{"between references", []model.Run{entityRun("1", "&amp;"), model.TextR("Acme"), entityRun("2", "&nbsp;")}, ""},
		{"a reference spells the last letter", []model.Run{model.TextR("logi"), entityRun("1", "&#110;")}, "login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := model.RunsText(tc.runs)
			hits := profile.MatchTermRulesInRuns(profile.CarriedRuleSets(voiceProfile), source, tc.runs)
			ov := voiceOverlay(voiceProfile, tc.runs, source)
			if !assert.NotNil(t, ov) || !assert.Len(t, ov.Spans, len(hits)) || !assert.Len(t, hits, 1) {
				return
			}
			assert.Equal(t, hits[0].Term, ov.Spans[0].Props["term"])
			assert.Equal(t, model.RangeAnchorForBytes(tc.runs, hits[0].Start, hits[0].End), ov.Spans[0].Range)
			assert.Equal(t, tc.spelled, ov.Spans[0].Props["spelled"])
		})
	}
}

// A page's own words mark their uses as terms and their avoided forms as
// findings, beside the rules of the starter pack it names.
func TestAnnotatePageWords(t *testing.T) {
	opts := annotateOptions{
		Voice: true,
		Pack:  "technical-docs",
		Words: []annotateWord{{Use: []string{"partner", "partners"}, Avoid: []string{"seller", "sellers"}}},
	}
	voice, err := opts.voice()
	require.NoError(t, err)

	block := model.NewBlock("b1", "Two partners invite a seller, who can simply sign up.")
	parts := []*model.Part{{Type: model.PartBlock, Resource: block}}
	annotateParts(t.Context(), parts, opts, voice)

	require.Len(t, block.Overlays, 2)
	assert.Equal(t, model.OverlayTerm, block.Overlays[0].Type)
	require.Len(t, block.Overlays[0].Spans, 1)
	assert.Equal(t, "partner", block.Overlays[0].Spans[0].Props["term"])

	findings := block.Overlays[1].Spans
	require.Len(t, findings, 2)
	assert.Equal(t, "seller", findings[0].Props["term"])
	assert.Equal(t, "partner", findings[0].Props["replacement"])
	assert.Equal(t, "true", findings[0].Props["fails"])
	assert.Equal(t, "voice-pattern", findings[1].Props["category"])

	assert.NotContains(t, voiceProfile.CarriedTerms().Rules, profile.TermRule{Term: "seller"})
}

func TestAnnotateVoice(t *testing.T) {
	voice, err := annotateOptions{}.voice()
	require.NoError(t, err)
	assert.Same(t, voiceProfile, voice, "a page that names no rules keeps the demo voice")

	_, err = annotateOptions{Pack: "no-such-pack"}.voice()
	assert.Error(t, err)
}
