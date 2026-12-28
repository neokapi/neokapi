package profile

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNeedOf(t *testing.T) {
	for src, want := range map[string]*patternNeed{
		`\b(powerful|seamless(?:ly)?)\b`:                        {words: []string{"powerful", "seamless"}},
		`(?i)\blocali[sz](e|ation)\b`:                           {words: []string{"locali"}},
		`(^|[^\w.-])\d+\+?\s+(?:built-in\s+)?(formats|tools)\b`: {words: []string{"formats", "tools"}},
		`\b\w+(ed|en)\s+by\b`:                                   {words: []string{"by"}},
		`!\s*$`:                                                 {words: []string{"!"}},
		`[\x{1F300}-\x{1FAFF}]`:                                 {nonASCII: true},
		`(?:abc){2,}`:                                           {words: []string{"abc"}},
		`(?:abc)*x`:                                             {words: []string{"x"}},
		`(?:abc){0,2}`:                                          nil,
		`(?:abc)?`:                                              nil,
		`abc|\d+`:                                               nil,
		`\s{2,}`:                                                nil,
		`.*`:                                                    nil,
		`(`:                                                     nil,
	} {
		assert.Equal(t, want, needOf(src), src)
	}
}

// No match is lost: a text a pattern matches in always has what the pattern
// needs, whatever its letters and bytes are.
func TestPatternNeed_IsMetByEveryMatch(t *testing.T) {
	patterns := []string{
		`(?i)kelvin`, `(?i)\bstraße|ſ`, `(?i)[ks]elf`, `\x{FFFD}\x{FFFD}`, `(?i)σς`, `É[a-z]+`, `(?i)É[a-z]+`,
		`(?i)just|simply|\bby\b`, `[é-ü]+x?`, `(a|b)c+`, `(?:ab|)c`, `(?s)a.b`, `(?m)^so`, `!\s*$`, `\b\w+(ed|en)\s+by\b`,
	}
	packs, err := filepath.Glob(filepath.Join("packs", "*.yaml"))
	require.NoError(t, err)
	repo, err := filepath.Glob(filepath.Join("testdata", "repovoice", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, packs)
	require.NotEmpty(t, repo)
	for _, path := range slices.Concat(packs, repo) {
		f, err := os.Open(path)
		require.NoError(t, err)
		p, err := LoadProfileYAML(f)
		require.NoError(t, err, path)
		require.NoError(t, f.Close())
		for _, pat := range p.Style.ProhibitedPatterns {
			patterns = append(patterns, pat.Regex)
		}
	}
	compiled := map[string]*regexp.Regexp{}
	for _, src := range patterns {
		compiled[src] = regexp.MustCompile(src)
	}
	pieces := []string{
		"Kelvin", "\u212Aelvin", "\u017Felf", "SELF", "straße", "STRASSE", "\xff\xff", "\uFFFD", "Σς", "É", "été", "abc", "ab", "c", "!", " ", "\n",
		"used by", "Simply", "just", "12 formats", "powerful", "Locali\u017Fed", "localized", "l10n", "termbase", "glossaries", "brand voice",
		"magic", "it’s magic", "translation memory", "😀", "\u2601", "segmented into blocks", "so", "x", "-", ".", "kapi",
	}
	r := rand.New(rand.NewPCG(1, 2))
	matched := map[string]bool{}
	for range 20000 {
		var text strings.Builder
		for range 1 + r.IntN(6) {
			text.WriteString(pieces[r.IntN(len(pieces))])
			if r.IntN(2) == 0 {
				text.WriteByte(' ')
			}
		}
		s := text.String()
		for src, re := range compiled {
			if !re.MatchString(s) {
				continue
			}
			matched[src] = true
			require.True(t, needOf(src).met(foldText(s), isASCII(s)), "%q matches in %q", src, s)
		}
	}
	assert.Greater(t, len(matched), len(compiled)/2, "the texts reach the patterns")
}
