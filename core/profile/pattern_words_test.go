package profile

import (
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNeededWords(t *testing.T) {
	for src, want := range map[string][]string{
		`\b(powerful|seamless(?:ly)?)\b`:                        {"powerful", "seamless"},
		`(?i)\bLocali[sz](e|ation)\b`:                           {"locali"},
		`(^|[^\w.-])\d+\+?\s+(?:built-in\s+)?(formats|tools)\b`: {"formats", "tools"},
		`\b\w+(ed|en)\s+by\b`:                                   {"by"},
		`!\s*$`:                                                 {"!"},
		`(?:abc){2,}`:                                           {"abc"},
		`(?:abc)*x`:                                             {"x"},
		`É[a-z]+`:                                               {"é"},
		`(?i)ſ`:                                                 {"s"}, // as the parser writes it

		// No word is in every match.
		`(?:abc){0,2}`:          nil,
		`(?:abc)?`:              nil,
		`abc|`:                  nil,
		`abc|\d+`:               nil,
		`(?:abc|x*)`:            nil,
		`[\x{1F300}-\x{1FAFF}]`: nil,
		`\s{2,}`:                nil,
		`.*`:                    nil,
		`^$`:                    nil,
		// A letter outside ASCII, in any case.
		`(?i)É[a-z]+`: nil,
		`(?i)σς`:      nil,
		`(?i)Éa|just`: nil,
		// Not a regex.
		`(`: nil,
		// More words than the search is worth.
		strings.Join(strings.Split("abcdefghijklmnopqrstuvwxyz0123456789", ""), ".|"): nil,
	} {
		assert.Equal(t, want, neededWords(src), src)
	}
}

// TestLowerCase_IsOneFormOfAnASCIILetter: of the characters a regex that
// ignores case matches as an ASCII letter, only ſ has another lower case.
func TestLowerCase_IsOneFormOfAnASCIILetter(t *testing.T) {
	var others []rune
	for c := 'a'; c <= 'z'; c++ {
		for r := unicode.SimpleFold(c); r != c; r = unicode.SimpleFold(r) {
			if unicode.ToLower(r) != c {
				others = append(others, r)
			}
		}
	}
	assert.Equal(t, []rune{'ſ'}, others)
}

// runsOnEveryText is a pattern with the regex of src and no words, so it runs on
// every text. It is spelled another way, which the cache keeps apart.
func runsOnEveryText(src string) string {
	spelled := `(?:` + src + `)`
	patternCache.Store(spelled, &compiledPattern{re: regexp.MustCompile(src)})
	return spelled
}

// shippedPatterns are the prohibited patterns of the starter packs and of the
// voices of this repository, each once.
func shippedPatterns(t testing.TB) []Pattern {
	t.Helper()
	var patterns []Pattern
	for _, dir := range []string{"packs", filepath.Join("testdata", "repovoice")} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
		require.NoError(t, err)
		require.NotEmpty(t, paths)
		for _, path := range paths {
			f, err := os.Open(path)
			require.NoError(t, err)
			p, err := LoadProfileYAML(f)
			require.NoError(t, err, path)
			require.NoError(t, f.Close())
			for _, pat := range p.Style.ProhibitedPatterns {
				if !slices.ContainsFunc(patterns, func(have Pattern) bool { return reflect.DeepEqual(have, pat) }) {
					patterns = append(patterns, pat)
				}
			}
		}
	}
	require.NotEmpty(t, patterns)
	return patterns
}

// docsTexts are the paragraphs of the documentation of this repository, each
// once, and in a short run every fourth of them.
func docsTexts(t testing.TB) []string {
	t.Helper()
	var texts []string
	seen := map[string]bool{}
	require.NoError(t, filepath.WalkDir(filepath.Join("..", "..", "web", "docs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(filepath.Ext(path), ".md") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for text := range strings.SplitSeq(string(raw), "\n\n") {
			if !seen[text] {
				seen[text] = true
				if !testing.Short() || len(seen)%4 == 0 {
					texts = append(texts, text)
				}
			}
		}
		return nil
	}))
	require.Greater(t, len(texts), 1000)
	return texts
}

// TestPatternFindings_AreThoseOfPatternsThatRunOnEveryText compares the
// findings of every shipped pattern over the documentation of this repository
// with the findings of the same patterns without a word to search by.
func TestPatternFindings_AreThoseOfPatternsThatRunOnEveryText(t *testing.T) {
	shipped := shippedPatterns(t)
	// The docs follow the voice of the repository, so its patterns find little
	// there. These find a lot, with a rate, a scope and a guard before it.
	shipped = append(shipped,
		Pattern{Regex: `(?i)\bthe\b`, Rate: &PatternRate{Max: 2, Per: 40}},
		Pattern{Regex: `(?i)\bkapi\b`, Scope: ScopeProse},
		Pattern{Regex: `\bkapi\b`, Scope: ScopeCode},
		Pattern{Regex: `(?i)\bfile\b`, NotAfter: `(?i)\ba $`},
	)
	skipping := &VoiceProfile{Style: StyleRules{ProhibitedPatterns: shipped}}
	every := &VoiceProfile{Style: StyleRules{ProhibitedPatterns: slices.Clone(shipped)}}
	searched := 0
	original := map[string]string{}
	for i := range every.Style.ProhibitedPatterns {
		pat := &every.Style.ProhibitedPatterns[i]
		if neededWords(strings.TrimSpace(pat.Regex)) != nil {
			searched++
		}
		spelled := runsOnEveryText(strings.TrimSpace(pat.Regex))
		original[spelled], pat.Regex = pat.Regex, spelled
	}
	assert.Greater(t, searched, len(shipped)/2, "most patterns have a word to search by")

	texts, found := docsTexts(t), map[string]int{}
	for _, text := range texts {
		runs := []model.Run{model.TextR(text)}
		want := MatchPatternsInRuns(every, runs)
		for i := range want {
			want[i].Regex = original[want[i].Regex]
			found[want[i].Regex]++
		}
		require.Equal(t, want, MatchPatternsInRuns(skipping, runs), text)
	}
	t.Logf("%d texts, matches by pattern: %v", len(texts), found)
	assert.Greater(t, len(found), 6, "the patterns find something in the docs")
}

// A rate counts the matches and the words of one text, so a text without a
// match has none over the rate, whether its pattern ran or not.
func TestMatchPatterns_RateOfASkippedText(t *testing.T) {
	p := &VoiceProfile{Style: StyleRules{ProhibitedPatterns: []Pattern{
		{Regex: `\bjust\b`, Rate: &PatternRate{Max: 1, Per: 100}},
		{Regex: `\beasily\b`, Rate: &PatternRate{Max: 0, Per: 100}},
	}}}
	assert.Empty(t, MatchPatterns(p, "Open the export settings."))
	assert.Empty(t, MatchPatterns(p, "You just open the export settings."))
	assert.Len(t, MatchPatterns(p, "You just open them and just export."), 2)
}

// requireNoMatchSkipped fails when a text has a match and its pattern would not
// run on it.
func requireNoMatchSkipped(t testing.TB, src string, re *regexp.Regexp, text string) {
	t.Helper()
	if words := neededWords(src); !newWordText(text).mayMatch(words) {
		require.False(t, re.MatchString(text), "%q matches in %q, which has none of %q", src, text, words)
	}
}

// wordLetters are the characters random patterns and texts are made of: few, so
// that they match often, and the ones that fold in a special way.
var wordLetters = []string{"a", "b", "k", "s", "S", "K", "i", "I", "ſ", "\u212A", "é", "É", "İ", "ı", "σ", "ς", "Σ", "ß", "ẞ", "-", " ", "\n", "\uFFFD"}

func randomPattern(r *rand.Rand, depth int) string {
	if depth == 0 {
		if r.IntN(5) == 0 {
			return []string{`\b`, `\w`, `[a-k]`, `[^s]`, `[Kk]`, `[éÉ]`, `.`, `^`, `$`, `\s`, `(?:)`}[r.IntN(11)]
		}
		var word strings.Builder
		for range 1 + r.IntN(3) {
			word.WriteString(regexp.QuoteMeta(wordLetters[r.IntN(len(wordLetters))]))
		}
		return word.String()
	}
	a, b := randomPattern(r, depth-1), randomPattern(r, depth-1)
	switch r.IntN(9) {
	case 0:
		return `(` + a + `|` + b + `)`
	case 1:
		return `(?:` + a + `|)` + b
	case 2:
		return `(?:` + a + `)?` + b
	case 3:
		return `(?:` + a + `)*` + b
	case 4:
		return `(?:` + a + `)+`
	case 5:
		return `(?i:` + a + `)` + b
	case 6:
		return `(?:` + a + `){0,2}` + b
	case 7:
		return `(?:` + a + `){1,3}`
	default:
		return a + b
	}
}

// TestNeededWords_AreInEveryMatch runs random patterns on random texts.
func TestNeededWords_AreInEveryMatch(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	matched, skipped := 0, 0
	for range 4000 {
		src := randomPattern(r, r.IntN(4))
		if r.IntN(2) == 0 {
			src = `(?i)` + src
		}
		re := regexp.MustCompile(src)
		for range 40 {
			var text strings.Builder
			for range r.IntN(9) {
				if r.IntN(40) == 0 {
					text.WriteByte(0xFF) // not UTF-8
				}
				text.WriteString(wordLetters[r.IntN(len(wordLetters))])
			}
			requireNoMatchSkipped(t, src, re, text.String())
			if re.MatchString(text.String()) {
				matched++
			}
			if !newWordText(text.String()).mayMatch(neededWords(src)) {
				skipped++
			}
		}
	}
	assert.Greater(t, matched, 10000)
	assert.Greater(t, skipped, 10000)
}

func FuzzNeededWords(f *testing.F) {
	for _, pat := range shippedPatterns(f) {
		f.Add(pat.Regex, "It’s magic: 12 formats, powerful and locali\u017Fed. 😀")
	}
	f.Add(`(?i)k(?:s|ß)+|É`, "\u212A\u017F")
	f.Fuzz(func(t *testing.T, src, text string) {
		re, err := regexp.Compile(src)
		if err != nil {
			return
		}
		requireNoMatchSkipped(t, src, re, text)
	})
}
