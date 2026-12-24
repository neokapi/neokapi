package profile

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A field a profile leaves unset renders nothing, and a section with nothing
// set renders no heading.
func TestRenderVoiceGuideOmitsUnsetFields(t *testing.T) {
	p := (&VoiceProfile{
		Name:        "Fernwell",
		Description: "Plain, for studio owners.",
		Tone:        ToneProfile{Formality: "neutral"},
	}).Carry("pack fernwell", []TermRule{{Term: "seat", Replacement: "person"}})
	guide := RenderVoiceGuide(p)
	assert.Contains(t, guide, "- Formality: neutral\n")
	for _, empty := range []string{"Emotion:", "Humor:", "## Style Rules", "Sentence length:", "Point of view:", "Contractions:", "## Vocabulary"} {
		assert.NotContains(t, guide, empty)
	}
	assert.Contains(t, guide, "## Terms (pack fernwell)\n- ~~seat~~ → use **person**\n")

	assert.Equal(t, "# Voice Guide: Bare\n\n", RenderVoiceGuide(&VoiceProfile{Name: "Bare"}))
}

func TestRenderVoiceBrief(t *testing.T) {
	p := (&VoiceProfile{
		Name:        "Fernwell",
		Description: "Plain, for studio owners who are not accountants",
		Tone:        ToneProfile{Formality: "neutral"},
		Style: StyleRules{
			SentenceLength:     "short",
			PersonPOV:          "second",
			ProhibitedPatterns: []Pattern{{Regex: `(?i)\b(?:endpoint|payload)\b`, Description: "implementation vocabulary"}},
		},
		Examples: []VoiceExample{{Before: "Utilize the seat", After: "Use the person"}},
	}).Carry("test", []TermRule{{Term: "seat", Replacement: "person"}})
	brief := RenderVoiceBrief(p)
	assert.Equal(t,
		"Voice: Fernwell. Plain, for studio owners who are not accountants. Neutral register, short sentences, second person (you).\n"+
			"\nAvoid:\n- implementation vocabulary (such as endpoint, payload)\n"+
			"\nRewrite in this direction:\n- \"Utilize the seat\" becomes \"Use the person\"\n",
		brief)
	assert.NotContains(t, brief, "person**", "vocabulary is left to the caller's merged list")
	assert.Equal(t, "Voice: Bare.\n", RenderVoiceBrief(&VoiceProfile{Name: "Bare"}))
}

// The one line is the first sentence that says what the voice is for, or else
// how it writes.
func TestVoiceBriefLine(t *testing.T) {
	for about, want := range map[string]string{
		"Plain, for studio owners. Not for accountants.": "Plain, for studio owners.",
		"Plain, for studio owners":                       "Plain, for studio owners.",
		"Write units in full, e.g. metres. Then stop.":   "Write units in full, e.g. metres.",
		"Version 1.5 and later! Older pages stay.":       "Version 1.5 and later!",
		"For the help site\n\nState things plainly.":     "For the help site",
		"": "Neutral register.",
	} {
		brief := BriefOf(&VoiceProfile{Name: "Fernwell", Description: about, Tone: ToneProfile{Formality: "neutral"}})
		assert.Equal(t, want, brief.Line())
	}
	assert.Empty(t, BriefOf(&VoiceProfile{Name: "Bare"}).Line())
	assert.Nil(t, BriefOf(nil))
}
