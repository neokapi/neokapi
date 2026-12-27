package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestWordingDefaultsReadsTheProjectsVerbs(t *testing.T) {
	t.Parallel()
	var d WordingDefaults
	require.NoError(t, yaml.Unmarshal([]byte("fails: true\nverbs:\n  hold: [contain, have]\n  travel: []\n"), &d))
	assert.True(t, d.Fails)
	assert.Equal(t, map[string][]string{"hold": {"contain", "have"}, "travel": {}}, d.Verbs)
}

func TestWordingDefaultsRejectsWhatIsNotOneWord(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"verbs:\n  hold back: [stop]\n": `"hold back" is not one verb in lower case`,
		"verbs:\n  Hold: [contain]\n":   `"Hold" is not one verb in lower case`,
		"people: [the server]\n":        `"the server" is not one word`,
		"verb:\n  hold: [contain]\n":    "verb",
	} {
		var d WordingDefaults
		assert.ErrorContains(t, yaml.Unmarshal([]byte(in), &d), want, in)
	}
}
