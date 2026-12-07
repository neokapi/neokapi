package xliff2_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
)

// The Size and Length Restriction module: a unit's slr:sizeRestriction is a
// hard character limit when the general profile in force counts code points.
const sizeRestrictionDoc = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="2.0" xmlns="urn:oasis:names:tc:xliff:document:2.0" xmlns:slr="urn:oasis:names:tc:xliff:sizerestriction:2.0" srcLang="en" trgLang="fr">
  <file id="f1">
    <slr:profiles generalProfile="xliff:codepoints" storageProfile="xliff:utf8"/>
    <unit id="button" slr:sizeRestriction="12">
      <segment id="s1">
        <source>Save</source>
        <target>Enregistrer</target>
      </segment>
    </unit>
    <unit id="range" slr:sizeRestriction="2,20">
      <segment id="s1">
        <source>Plan a crossing</source>
      </segment>
    </unit>
    <unit id="free">
      <segment id="s1">
        <source>No limit here</source>
      </segment>
    </unit>
    <group id="g1">
      <slr:profiles generalProfile="xliff:glyphs"/>
      <unit id="glyphs" slr:sizeRestriction="8">
        <segment id="s1">
          <source>Counted in glyphs</source>
        </segment>
      </unit>
    </group>
  </file>
  <file id="f2">
    <unit id="unprofiled" slr:sizeRestriction="10">
      <segment id="s1">
        <source>No profile declared</source>
      </segment>
    </unit>
  </file>
</xliff>`

func TestSizeRestriction_ReadAsAHardLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		skeleton bool
	}{
		{name: "document tree", skeleton: false},
		{name: "streaming skeleton", skeleton: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blocks := readUnits(t, sizeRestrictionDoc, tc.skeleton)
			require.Len(t, blocks, 5)
			limits := map[string]int{}
			for _, b := range blocks {
				limits[b.ID] = constraint.FromBlock(b).MaxChars
			}
			assert.Equal(t, map[string]int{
				"button":     12, // the file's codepoints profile
				"range":      20, // a minimum and a maximum: the maximum
				"free":       0,  // no restriction
				"glyphs":     0,  // the group's glyph profile counts no characters
				"unprofiled": 0,  // no profile says what the number counts
			}, limits)
		})
	}
}

func TestSizeRestriction_SurvivesARoundTrip(t *testing.T) {
	assert.Equal(t, sizeRestrictionDoc, snippetRoundtripWithSkeleton(t, sizeRestrictionDoc), "streaming skeleton")
	out, err := readWrite(t, []byte(sizeRestrictionDoc))
	require.NoError(t, err)
	assert.Equal(t, sizeRestrictionDoc, string(out), "document tree")
}
