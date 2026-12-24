package contextop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
)

// docsVoice is a voice with a value of each shape a profile holds.
func docsVoice(change ...func(*profile.VoiceProfile)) *profile.VoiceProfile {
	p := &profile.VoiceProfile{
		ID: "docs", Name: "Docs", Description: "How the docs read.",
		Tone: profile.ToneProfile{Personality: []string{"plain", "precise"}, Formality: "neutral"},
		Style: profile.StyleRules{ActiveVoice: true, SentenceLength: "short",
			ProhibitedPatterns: []profile.Pattern{{Regex: "utili[sz]e", Description: "Say use."}}},
		Constraints: []profile.Constraint{{ID: "no-hype", Version: 1, Source: "us", Statement: "No hype.", Kind: profile.ConstraintGuidance}},
		MinScore:    80,
	}
	for _, c := range change {
		c(p)
	}
	return p
}

func formality(v string) func(*profile.VoiceProfile) {
	return func(p *profile.VoiceProfile) { p.Tone.Formality = v }
}

func prohibits(regex string) func(*profile.VoiceProfile) {
	return func(p *profile.VoiceProfile) {
		p.Style.ProhibitedPatterns = append(p.Style.ProhibitedPatterns, profile.Pattern{Regex: regex, Description: regex})
	}
}

func constrains(id, statement string) func(*profile.VoiceProfile) {
	return func(p *profile.VoiceProfile) {
		for i := range p.Constraints {
			if p.Constraints[i].ID == id {
				p.Constraints[i].Statement = statement
				return
			}
		}
		p.Constraints = append(p.Constraints, profile.Constraint{ID: id, Version: 1, Source: "us", Statement: statement, Kind: profile.ConstraintGuidance})
	}
}

// Accepting an edit that waited changes what the edit changed and nothing a
// later write did.
func TestMergeVoice(t *testing.T) {
	tests := []struct {
		name              string
		base, wrote, held *profile.VoiceProfile
		heldWins          bool
		want              *profile.VoiceProfile
	}{
		{"nothing written since", docsVoice(), docsVoice(formality("formal")), docsVoice(), false,
			docsVoice(formality("formal"))},
		{"another field written since", docsVoice(), docsVoice(formality("formal")), docsVoice(func(p *profile.VoiceProfile) { p.MinScore = 90 }), true,
			docsVoice(formality("formal"), func(p *profile.VoiceProfile) { p.MinScore = 90 })},
		{"the same field written since", docsVoice(), docsVoice(formality("formal")), docsVoice(formality("casual")), true,
			docsVoice(formality("casual"))},
		{"an edit made from an older copy", docsVoice(), docsVoice(formality("formal")), docsVoice(formality("casual")), false,
			docsVoice(formality("formal"))},
		{"both add a pattern", docsVoice(), docsVoice(prohibits("leverage")), docsVoice(prohibits("seamless")), true,
			docsVoice(prohibits("seamless"), prohibits("leverage"))},
		{"the edit removes a pattern and the held profile adds one", docsVoice(prohibits("leverage")), docsVoice(), docsVoice(prohibits("leverage"), prohibits("seamless")), true,
			docsVoice(prohibits("seamless"))},
		{"both change one constraint", docsVoice(), docsVoice(constrains("no-hype", "Never sell.")), docsVoice(constrains("no-hype", "No superlatives.")), true,
			docsVoice(constrains("no-hype", "No superlatives."))},
		{"the edit adds a constraint", docsVoice(), docsVoice(constrains("second-person", "Say you.")), docsVoice(constrains("no-hype", "No superlatives.")), true,
			docsVoice(constrains("no-hype", "No superlatives."), constrains("second-person", "Say you."))},
		{"the edit removes every constraint", docsVoice(), docsVoice(func(p *profile.VoiceProfile) { p.Constraints = nil }), docsVoice(formality("formal")), true,
			docsVoice(formality("formal"), func(p *profile.VoiceProfile) { p.Constraints = []profile.Constraint{} })},
		{"the edit adds a word to a list the held profile changed", docsVoice(), docsVoice(func(p *profile.VoiceProfile) { p.Tone.Personality = []string{"plain", "precise", "warm"} }),
			docsVoice(func(p *profile.VoiceProfile) { p.Tone.Personality = []string{"precise"} }), true,
			docsVoice(func(p *profile.VoiceProfile) { p.Tone.Personality = []string{"precise", "warm"} })},
		{"an older store named the profile by another id", docsVoice(func(p *profile.VoiceProfile) { p.ID = "maMbvyCG" }),
			docsVoice(formality("formal"), func(p *profile.VoiceProfile) { p.ID = "maMbvyCG" }), docsVoice(), false,
			docsVoice(formality("formal"))},
		{"no profile is held", nil, docsVoice(formality("formal")), nil, false, docsVoice(formality("formal"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := contextop.MergeVoice(tt.base, tt.wrote, tt.held, tt.heldWins)
			require.NoError(t, err)
			assert.Equal(t, tt.want.ID, got.ID)
			assert.NotNil(t, got.Constraints, "nil constraints leave the held ones in place")
			edit, err := contextop.NewVoiceEdit(tt.want, got)
			require.NoError(t, err)
			assert.Empty(t, edit.Changes)
		})
	}
}

func TestMergeVoice_KeepsTheHeldRow(t *testing.T) {
	held := docsVoice(func(p *profile.VoiceProfile) { p.Scope, p.Version, p.CreatedBy = "ws", 7, "ada" })
	got, err := contextop.MergeVoice(docsVoice(), docsVoice(formality("formal")), held, false)
	require.NoError(t, err)
	assert.Equal(t, "ws", got.Scope)
	assert.Equal(t, 7, got.Version)
	assert.Equal(t, "ada", got.CreatedBy)
	assert.Equal(t, "neutral", held.Tone.Formality, "the held profile is not written in place")

	_, err = contextop.MergeVoice(nil, nil, held, false)
	require.Error(t, err)
}
