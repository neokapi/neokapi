package contextop

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/profile"
)

func diffOf(t *testing.T, before, after *profile.VoiceProfile) map[string]VoiceChange {
	t.Helper()
	changes, err := VoiceDiff(before, after)
	require.NoError(t, err)
	out := map[string]VoiceChange{}
	for _, c := range changes {
		require.NotContains(t, out, c.Field)
		out[c.Field] = c
	}
	return out
}

func constraint(id, statement string) profile.Constraint {
	return profile.Constraint{ID: id, Version: 1, Source: "team", Statement: statement, Kind: "guidance"}
}

// A record keeps the first changes, shortened. A person who accepts the change
// reads all of it.
func TestVoiceDiff_ListsEverythingWhole(t *testing.T) {
	long := strings.Repeat("Say what it does. ", 40) + "And never apologize."
	before := &profile.VoiceProfile{ID: "docs", Name: "Docs"}
	after := &profile.VoiceProfile{ID: "docs", Name: "Docs", Description: long}
	for i := range voiceChangeCap + 5 {
		after.Constraints = append(after.Constraints, constraint(fmt.Sprintf("c%02d", i), fmt.Sprintf("Statement %d.", i)))
	}

	record, err := NewVoiceEdit(before, after)
	require.NoError(t, err)
	assert.Len(t, record.Changes, voiceChangeCap)
	assert.NotZero(t, record.Omitted)

	got := diffOf(t, before, after)
	assert.Equal(t, long, got["description"].To)
	last := fmt.Sprintf("constraints[c%02d]", voiceChangeCap+4)
	assert.Equal(t, fmt.Sprintf("Statement %d.", voiceChangeCap+4), got[last+".statement"].To)
	assert.Equal(t, "guidance", got[last+".kind"].To)
}

func TestVoiceDiff_AnItemIsEveryFieldOfIt(t *testing.T) {
	before := &profile.VoiceProfile{ID: "docs", Name: "Docs"}
	after := &profile.VoiceProfile{ID: "docs", Name: "Docs"}
	after.Style.ProhibitedPatterns = []profile.Pattern{{Regex: `\bvery\b`, Description: "No very."}}
	got := diffOf(t, before, after)
	assert.Equal(t, "No very.", got["style.prohibited_patterns[1].description"].To)
	assert.Equal(t, `\bvery\b`, got["style.prohibited_patterns[1].regex"].To)
	for field, c := range diffOf(t, after, before) {
		assert.Empty(t, c.To, field)
		assert.Equal(t, got[field].To, c.From, field)
	}
}

// Two values that read alike are still two values.
func TestVoiceDiff_HidesNoChange(t *testing.T) {
	docs := func(edit func(*profile.VoiceProfile)) *profile.VoiceProfile {
		p := &profile.VoiceProfile{ID: "docs", Name: "Docs", Constraints: []profile.Constraint{constraint("a", "A."), constraint("b", "B.")}}
		p.Tone.Personality = []string{"calm", "plain"}
		edit(p)
		return p
	}
	same := docs(func(*profile.VoiceProfile) {})
	assert.Empty(t, diffOf(t, same, docs(func(p *profile.VoiceProfile) { p.Version = 9 })))

	words := diffOf(t, same, docs(func(p *profile.VoiceProfile) { p.Tone.Personality = []string{"calm, plain"} }))
	assert.Equal(t, VoiceChange{Field: "tone.personality", From: "calm, plain", To: `["calm, plain"]`}, words["tone.personality"])

	moved := diffOf(t, same, docs(func(p *profile.VoiceProfile) {
		p.Constraints[0], p.Constraints[1] = p.Constraints[1], p.Constraints[0]
	}))
	assert.Equal(t, map[string]VoiceChange{"constraints": {Field: "constraints", From: "a, b", To: "b, a"}}, moved)

	twice := diffOf(t, same, docs(func(p *profile.VoiceProfile) {
		p.Constraints = append(p.Constraints, constraint("a", "Another A."))
	}))
	assert.Equal(t, "Another A.", twice["constraints[3].statement"].To)
}
