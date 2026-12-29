package profile

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFingerprintMovesWithEveryRuleInput(t *testing.T) {
	base := func() *VoiceProfile {
		return &VoiceProfile{ID: "house", Name: "House", Style: StyleRules{ProhibitedPatterns: []Pattern{{Regex: "foo"}}}}
	}
	ref := base().Fingerprint()
	assert.NotEmpty(t, ref)
	assert.Equal(t, ref, base().Fingerprint(), "the same profile digests the same")
	assert.Empty(t, (*VoiceProfile)(nil).Fingerprint())

	pattern := base()
	pattern.Style.ProhibitedPatterns[0].Regex = "bar"
	assert.NotEqual(t, ref, pattern.Fingerprint(), "a changed pattern")

	carried := base().Carry("pack", []TermRule{{Term: "utilise", Replacement: "use"}})
	assert.NotEqual(t, ref, carried.Fingerprint(), "carried word rules")

	scoped := base()
	scoped.constraintScope = ConstraintScope{Channel: "docs"}
	assert.NotEqual(t, ref, scoped.Fingerprint(), "the scope it was resolved for")
}

// Every unexported field of VoiceProfile is one Fingerprint folds in by name;
// a new one must be added there, or the cache that keys on it serves findings
// computed under a different profile.
func TestFingerprintCoversEveryField(t *testing.T) {
	folded := map[string]bool{"carried": true, "constraintScope": true, "plain": true, "unnoted": true}
	typ := reflect.TypeFor[VoiceProfile]()
	for f := range typ.Fields() {
		if f.IsExported() {
			continue
		}
		assert.True(t, folded[f.Name], "VoiceProfile.%s is not serialized; fold it into Fingerprint", f.Name)
	}
}
