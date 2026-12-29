package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/model"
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

// A word rule with a part of speech reports in the English source of a project with the
// grammar rule. The guidance has the part of speech only where no other check of the text
// fails for the word, so a project that translates to English has none.
func TestComparesPartOfSpeech(t *testing.T) {
	const on = "  wording: {grammar: true}\n"
	docs := "collections:\n  - name: docs\n    content: [{path: \"docs/*.md\"}]\n"
	for _, tc := range []struct {
		name, settings, collections string
		collection                  string
		language                    model.LocaleID
		want                        bool
	}{
		{name: "off", collections: docs},
		{name: "on", settings: on, collections: docs, want: true},
		{name: "on, the whole check off", settings: "  wording: {grammar: true, off: true}\n", collections: docs},
		{name: "on, for English text", settings: on, collections: docs, language: "en-US", want: true},
		{name: "on, for Norwegian text", settings: on, collections: docs, language: "nb"},
		{name: "a Norwegian source", settings: on + "  source_language: nb\n", collections: docs},
		{name: "translations to Norwegian", settings: on + "  target_languages: [nb]\n", collections: docs, want: true},
		{name: "translations to English", settings: on + "  target_languages: [en-GB]\n", collections: docs},
		{name: "a collection translated to English", settings: on, collections: docs + "    target_languages: [en_GB]\n"},
		{name: "a Norwegian collection", settings: on, collections: docs + "    source_language: nb\n", collection: "docs"},
		{name: "another collection is Norwegian", settings: on, collections: docs + "  - name: nettsted\n    source_language: nb\n    content: [{path: \"nb/*.md\"}]\n", collection: "docs", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), RecipeFileName)
			require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: words\ndefaults:\n"+tc.settings+tc.collections), 0o600))
			p, err := Load(path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.ComparesPartOfSpeech(tc.collection, tc.language))
		})
	}
	assert.False(t, (*KapiProject)(nil).ComparesPartOfSpeech("", ""))
}
