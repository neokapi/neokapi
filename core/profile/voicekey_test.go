package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/stretchr/testify/require"
)

// voiceKeyGolden pins VoiceKey and the context fingerprint for fixed profiles.
var voiceKeyGolden = filepath.Join("testdata", "voice_key.golden")

// voiceKeyFixtures are profiles that between them set every field the compact
// guide reads.
func voiceKeyFixtures() map[string]*VoiceProfile {
	words := 30
	sentence := WordLimit(25)
	full := &VoiceProfile{
		ID: "docs", Name: "Docs", Version: 3,
		Tone: ToneProfile{
			Personality: []string{"precise", "plain"},
			Formality:   "formal", Emotion: "neutral", Humor: "none",
			Guidelines: "Explain what a thing is and what it does",
		},
		Style: StyleRules{
			ActiveVoice: true, SentenceLength: "short", PersonPOV: "second", Contractions: "sometimes",
			ProhibitedPatterns: []Pattern{
				{Regex: `(?i)\b(?:powerful|blazing)\b`, Description: "marketing superlatives", Fails: true},
				{Regex: `—`, Description: "em dashes"},
			},
			RequiredPatterns: []Pattern{{Regex: `(?i)\bkapi\b`, Description: "the product name"}},
			Comments:         &CommentRules{SentenceWords: &sentence, CommentWords: &words},
		},
		Examples: []VoiceExample{
			{Before: "Unleash powerful workflows", After: "Run a flow over each file"},
			{Before: "It just works", After: "It reads the file and writes the result"},
		},
		Constraints: []Constraint{{ID: "c1", Version: 1, Source: "brand", Statement: "Name no competitor", Kind: ConstraintGuidance}},
	}
	full.Carry("voice.yaml", []TermRule{
		{Term: "termbase", Replacement: "terms store"},
		{Term: "magic"},
	})
	return map[string]*VoiceProfile{
		"nil":     nil,
		"empty":   {ID: "empty", Name: "Empty"},
		"tone":    {ID: "tone", Name: "Tone", Tone: ToneProfile{Formality: "casual", Personality: []string{"warm"}}},
		"full":    full,
		"example": {ID: "ex", Name: "Ex", Examples: []VoiceExample{{Before: "a", After: "b"}}},
	}
}

// renderVoiceKeyGolden is the golden content: for each fixture, the key and
// the context fingerprint GovernanceContext stamps with it.
func renderVoiceKeyGolden() string {
	fixtures := voiceKeyFixtures()
	names := make([]string, 0, len(fixtures))
	for n := range fixtures {
		names = append(names, n)
	}
	slices.Sort(names)
	rules := []TermRule{{Term: "translation memory", Replacement: "content memory"}, {Term: "kapi", DoNotTranslate: true}}
	var b strings.Builder
	for _, n := range names {
		p := fixtures[n]
		_, _, fp := GovernanceContext(p, rules, constraint.Limit{MaxChars: 40})
		fmt.Fprintf(&b, "=== %s\nkey: %s\ncontext fingerprint: %s\n", n, VoiceKey(p), fp)
	}
	return b.String()
}

// TestVoiceKeyIsFrozen holds VoiceKey, and the context fingerprint built from
// it, to the values stored translations already carry. A change here makes
// every translation governed by a voice profile stale, in every project, at
// once: on the server the next run drafts them all again.
//
// When the prompt's voice section is what you meant to change, give
// RenderVoiceGuideCompact a body of its own and leave voiceGuideCompactV1
// alone. Rewrite the golden (VOICE_KEY_GOLDEN=write) only for a change to what
// a profile says, such as a new field, and say in the pull request which
// profiles it moves.
func TestVoiceKeyIsFrozen(t *testing.T) {
	got := renderVoiceKeyGolden()
	if os.Getenv("VOICE_KEY_GOLDEN") == "write" {
		require.NoError(t, os.WriteFile(voiceKeyGolden, []byte(got), 0o644))
	}
	want, err := os.ReadFile(voiceKeyGolden)
	require.NoError(t, err)
	require.Equal(t, string(want), got,
		"VoiceKey moved: every stored translation governed by a voice profile would go stale. "+
			"Reword RenderVoiceGuideCompact on its own instead (see TestVoiceKeyIsFrozen)")
}

// TestVoiceKeyCoversWhatThePromptReads changes one field of a profile at a
// time. Whenever the change reaches the prompt's voice section, it must reach
// the key too, or a translation would be served under a voice it was not
// made with.
func TestVoiceKeyCoversWhatThePromptReads(t *testing.T) {
	base := func() *VoiceProfile { return voiceKeyFixtures()["full"] }
	mutations := map[string]func(p *VoiceProfile){
		"example added":    func(p *VoiceProfile) { p.Examples = append(p.Examples, VoiceExample{Before: "x", After: "y"}) },
		"example reworded": func(p *VoiceProfile) { p.Examples[0].After = "Run one flow" },
		"pattern added": func(p *VoiceProfile) {
			p.Style.ProhibitedPatterns = append(p.Style.ProhibitedPatterns, Pattern{Regex: `\bsimply\b`})
		},
		"pattern fails":       func(p *VoiceProfile) { p.Style.ProhibitedPatterns[1].Fails = true },
		"required pattern":    func(p *VoiceProfile) { p.Style.RequiredPatterns[0].Regex = `\bneokapi\b` },
		"comment limit":       func(p *VoiceProfile) { w := 10; p.Style.Comments.CommentWords = &w },
		"comments off":        func(p *VoiceProfile) { p.Style.Comments = nil },
		"constraint":          func(p *VoiceProfile) { p.Constraints[0].Statement = "Name every competitor plainly" },
		"carried swap":        func(p *VoiceProfile) { p.Carry("voice.yaml", []TermRule{{Term: "glossary", Replacement: "terms"}}) },
		"carried ban dropped": func(p *VoiceProfile) { p.Carry("voice.yaml", nil) },
	}
	// Every string, bool and string list of the tone and the style, set in turn.
	for _, part := range []string{"Tone", "Style"} {
		typ := reflect.ValueOf(base()).Elem().FieldByName(part).Type()
		for i := range typ.NumField() {
			f := typ.Field(i)
			name := part + "." + f.Name
			mutations[name] = func(p *VoiceProfile) {
				v := reflect.ValueOf(p).Elem().FieldByName(part).Field(i)
				switch v.Kind() {
				case reflect.String:
					v.SetString(v.String() + " changed")
				case reflect.Bool:
					v.SetBool(!v.Bool())
				case reflect.Slice:
					if v.Type().Elem().Kind() == reflect.String {
						v.Set(reflect.Append(v, reflect.ValueOf("changed")))
					}
				}
			}
		}
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			was, p := base(), base()
			mutate(p)
			if RenderVoiceGuideCompact(p) == RenderVoiceGuideCompact(was) {
				return
			}
			require.NotEqual(t, VoiceKey(was), VoiceKey(p), "%s reaches the prompt but not the key", name)
		})
	}
}
