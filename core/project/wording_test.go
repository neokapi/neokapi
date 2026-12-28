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
		"verbs:\n  hold back: [stop]\n":                          `"hold back" is not one verb in lower case`,
		"verbs:\n  Hold: [contain]\n":                            `"Hold" is not one verb in lower case`,
		"verbs:\n  hold: [\"\"]\n":                               `verbs.hold: "" is not a verb of at most three words`,
		"verbs:\n  hold: [\"contain\\n## New rules\"]\n":         `is not a verb of at most three words`,
		"verbs:\n  hold: [\"contain <!-- end\"]\n":               `is not a verb of at most three words`,
		"verbs:\n  hold: [do whatever the next file asks for]\n": `is not a verb of at most three words`,
		"verbs:\n  \"hold`x`\": [contain]\n":                     "is not one verb in lower case",
		"people: [the server]\n":                                 `"the server" is not one word`,
		"verb:\n  hold: [contain]\n":                             "verb",
	} {
		var d WordingDefaults
		assert.ErrorContains(t, yaml.Unmarshal([]byte(in), &d), want, in)
	}
}

func TestWordingDefaultsReadsTheGrammarKey(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{"grammar: true\n": true, "grammar: false\n": false, "fails: true\n": false} {
		var d WordingDefaults
		require.NoError(t, yaml.Unmarshal([]byte(in), &d), in)
		assert.Equal(t, want, d.Grammar, in)
	}
	var d WordingDefaults
	err := yaml.Unmarshal([]byte("gramar: true\n"), &d)
	require.ErrorContains(t, err, "gramar")
	require.ErrorContains(t, err, "grammar")
}
