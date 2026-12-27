package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeManifest(t *testing.T) {
	p, err := DecodeManifest([]byte(`version: v1
plugins:
  okapi: {version: ">=1"}
requires:
  a-plugin-nobody-has: ">=1"
defaults:
  source_language: en
  exclude: ["docs/drafts/**"]
  engine: okapi
collections:
  - name: docs
    base: docs
    content: [{path: "**/*.md", format: mdx}]
  - name: strings
    content: [{path: "locales/{lang}.json"}, {path: "locales/{lang}/*.json", source_language: nb}]
  - path: "{lang}.txt"
    source_language: de
`))
	require.NoError(t, err)

	at := p.AtSourceLanguage()
	for path, collection := range map[string]string{
		"docs/a/b.md": "docs", "locales/en.json": "strings", "locales/nb/app.json": "strings",
	} {
		assert.Equal(t, collection, at.ContentCollectionForPath(path, false), path)
	}
	_, _, claimed := at.ContentItemForPath("de.txt", false)
	assert.True(t, claimed)
	for _, path := range []string{"docs/drafts/a.md", "locales/fr.json", "locales/en/app.json", "en.txt", "package.json"} {
		_, _, claimed := at.ContentItemForPath(path, false)
		assert.False(t, claimed, path)
	}
	assert.Equal(t, "locales/{lang}.json", p.Collections[1].Content[0].Path, "the project itself keeps its patterns")
}

// DecodeManifest has no path to resolve a file against, so it reports what is in
// the manifest alone.
func TestDecodeManifest_Rejects(t *testing.T) {
	for name, text := range map[string]string{
		"no version":         "name: Site\n",
		"another version":    "version: v9\n",
		"not YAML":           "version: [\n",
		"a list":             "- one\n",
		"an empty path":      "version: v1\ncollections: [{name: docs, content: [{format: mdx}]}]\n",
		"too large":          "version: v1\n#" + strings.Repeat("x", MaxManifestBytes),
		"excessive aliasing": "version: v1\nx0: &x0 [a,a,a,a,a,a,a,a,a,a]\n" + aliases(9) + "defaults: {formats: {json: {config: {a: *x9}}}}\n",
	} {
		_, err := DecodeManifest([]byte(text))
		assert.Error(t, err, name)
	}
}

// aliases are n lists of ten references to the list before.
func aliases(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		from, to := string(rune('0'+i-1)), string(rune('0'+i))
		b.WriteString("x" + to + ": &x" + to + " [" + strings.TrimSuffix(strings.Repeat("*x"+from+",", 10), ",") + "]\n")
	}
	return b.String()
}

// A decoded manifest claims the files a loaded one does.
func TestDecodeManifest_ReadsAsALoadedOne(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", RecipeFileName))
	require.NoError(t, err)
	p, err := DecodeManifest(data)
	require.NoError(t, err)
	loaded, err := LoadWithOptions(filepath.Join("..", "..", RecipeFileName), LoadOptions{SkipRequiresCheck: true, SkipContextFiles: true})
	require.NoError(t, err)
	_, want, err := EncodeGovernance(loaded)
	require.NoError(t, err)
	_, got, err := EncodeGovernance(p)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// The record of the patterns MatchGlob has seen stays bounded.
func TestMatchGlob_KeepsABoundedRecord(t *testing.T) {
	long := strings.Repeat("a", maxValidGlobLen+1)
	assert.True(t, MatchGlob(long, long))
	_, kept := validGlobs.Load(long)
	assert.False(t, kept)
	for i := range 3 * maxValidGlobs {
		MatchGlob("docs/"+strings.Repeat("*", i%7+1)+"/"+string(rune('a'+i%26))+strings.Repeat("x", i/26%997)+".md", "docs/a/b.md")
	}
	n := 0
	validGlobs.Range(func(any, any) bool { n++; return true })
	assert.LessOrEqual(t, n, maxValidGlobs)
	assert.True(t, MatchGlob("docs/**/*.md", "docs/a/b.md"))
}
