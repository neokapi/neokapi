package profile

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// VoiceBrief is a profile in the parts a writer reads before changing a file.
// A part the profile does not set is empty.
//
// Vocabulary is left out. A caller that shows a brief shows the word rules
// beside it in one list, merged with the terms in force at the same point, so
// the same rule is never stated twice. RenderVoiceGuide is the full guide.
type VoiceBrief struct {
	Name string `json:"name"`
	// About says what the voice is for: the profile's description.
	About string `json:"about,omitempty"`
	// Manner is the tone and style fields as one sentence.
	Manner     string `json:"manner,omitempty"`
	Guidelines string `json:"guidelines,omitempty"`
	// Avoid and Requires are the patterns, one line each.
	Avoid    []string `json:"avoid,omitempty"`
	Requires []string `json:"requires,omitempty"`
	// Comments states the limits of code comments.
	Comments string         `json:"comments,omitempty"`
	Examples []BriefExample `json:"examples,omitempty"`
	// Constraints are the rules several voices share that hold here, each as its
	// statement. The guide says beside them what a check verifies.
	Constraints []string `json:"constraints,omitempty"`
}

// BriefExample is a wording and what it becomes in the voice.
type BriefExample struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// BriefOf reads a profile as its brief, nil for no profile.
func BriefOf(p *VoiceProfile) *VoiceBrief {
	if p == nil {
		return nil
	}
	b := &VoiceBrief{
		Name:        p.Name,
		About:       sentence(p.Description),
		Manner:      styleSentence(p),
		Guidelines:  sentence(p.Tone.Guidelines),
		Avoid:       patternHints(p.Style.ProhibitedPatterns),
		Requires:    patternHints(p.Style.RequiredPatterns),
		Constraints: constraintStatements(p),
	}
	if p.Style.Comments != nil {
		l := p.Style.Comments.Limits()
		b.Comments = fmt.Sprintf("sentences up to %d words; a comment up to %d words, a doc comment up to %d, "+
			"a package doc comment up to %d; a change adding %d or more comment lines keeps to %s comment lines for each code line. "+
			"Code spans, references and links are not counted.",
			l.SentenceWords, l.CommentWords, l.DocWords, l.PackageDocWords,
			l.DensityMinLines, strconv.FormatFloat(l.DensityRatio, 'f', -1, 64))
	}
	for _, ex := range p.Examples {
		if len(b.Examples) == maxCompactExamples {
			break
		}
		if ex.Before == "" || ex.After == "" {
			continue
		}
		b.Examples = append(b.Examples, BriefExample{Before: ex.Before, After: ex.After})
	}
	return b
}

// constraintStatements are the shared constraints that hold for the profile.
func constraintStatements(p *VoiceProfile) []string {
	var out []string
	for _, r := range ConstraintResolutions(p) {
		if r.Status != "out_of_scope" && r.Status != "excepted" {
			out = append(out, r.Constraint.Statement)
		}
	}
	return out
}

// Line is the brief as one sentence: the first that says what the voice is
// for, or else how it writes. It is empty for a voice that says neither.
func (b *VoiceBrief) Line() string {
	for _, part := range []string{b.About, b.Manner, b.Guidelines} {
		if part != "" {
			return firstSentence(part)
		}
	}
	return ""
}

// firstSentence cuts s after its first sentence: at a line break, or at an end
// mark with a space after it and no lower-case letter next, which leaves
// "e.g. this" whole.
func firstSentence(s string) string {
	if line, _, broken := strings.Cut(s, "\n"); broken {
		s = strings.TrimSpace(line)
	}
	for i, r := range s {
		if !strings.ContainsRune(".!?", r) {
			continue
		}
		rest := s[i+1:]
		next := strings.TrimLeft(rest, " ")
		if next == "" || next == rest {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(next); !unicode.IsLower(r) {
			return s[:i+1]
		}
	}
	return s
}

// RenderVoiceBrief renders a profile's brief as text: the name, what the voice
// is for and how it writes as one paragraph, then the patterns, comment limits,
// examples and shared constraints it carries.
func RenderVoiceBrief(p *VoiceProfile) string {
	brief := BriefOf(p)
	if brief == nil {
		return ""
	}
	lead := []string{"Voice: " + sentence(brief.Name)}
	for _, part := range []string{brief.About, brief.Manner, brief.Guidelines} {
		if part != "" {
			lead = append(lead, part)
		}
	}

	var b strings.Builder
	b.WriteString(strings.Join(lead, " "))
	b.WriteString("\n")

	briefList(&b, "Avoid:", brief.Avoid)
	briefList(&b, "Every document contains:", brief.Requires)
	if brief.Comments != "" {
		fmt.Fprintf(&b, "\nCode comments: %s\n", brief.Comments)
	}
	var pairs []string
	for _, ex := range brief.Examples {
		pairs = append(pairs, fmt.Sprintf("%q becomes %q", ex.Before, ex.After))
	}
	briefList(&b, "Rewrite in this direction:", pairs)
	if guidance := constraintGuide(p); guidance != "" {
		fmt.Fprintf(&b, "\nShared constraints:\n%s\n", guidance)
	}
	return b.String()
}

// briefList writes a labelled list, or nothing when it is empty.
func briefList(b *strings.Builder, label string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s\n", label)
	for _, it := range items {
		fmt.Fprintf(b, "- %s\n", it)
	}
}

// styleSentence renders the tone and style fields a profile sets as one
// sentence, such as "Neutral register, short sentences, second person." It is
// empty when the profile sets none of them.
func styleSentence(p *VoiceProfile) string {
	var parts []string
	if len(p.Tone.Personality) > 0 {
		parts = append(parts, strings.Join(p.Tone.Personality, ", "))
	}
	if v := strings.TrimSpace(p.Tone.Formality); v != "" {
		parts = append(parts, v+" register")
	}
	if v := strings.TrimSpace(p.Tone.Emotion); v != "" {
		parts = append(parts, v+" tone")
	}
	switch v := strings.TrimSpace(p.Tone.Humor); v {
	case "":
	case "none":
		parts = append(parts, "no humor")
	default:
		parts = append(parts, v+" humor")
	}
	if p.Style.ActiveVoice {
		parts = append(parts, "active voice")
	}
	switch v := strings.TrimSpace(p.Style.SentenceLength); v {
	case "":
	case "varied":
		parts = append(parts, "varied sentence length")
	default:
		parts = append(parts, v+" sentences")
	}
	switch v := strings.TrimSpace(p.Style.PersonPOV); v {
	case "":
	case "first_plural":
		parts = append(parts, "first person plural (we)")
	case "second":
		parts = append(parts, "second person (you)")
	case "third":
		parts = append(parts, "third person")
	default:
		parts = append(parts, "point of view: "+v)
	}
	switch v := strings.TrimSpace(p.Style.Contractions); v {
	case "":
	case "always":
		parts = append(parts, "contractions")
	case "sometimes":
		parts = append(parts, "contractions where natural")
	case "never":
		parts = append(parts, "no contractions")
	default:
		parts = append(parts, "contractions: "+v)
	}
	if len(parts) == 0 {
		return ""
	}
	s := strings.Join(parts, ", ")
	r, size := utf8.DecodeRuneInString(s)
	return sentence(string(unicode.ToUpper(r)) + s[size:])
}

// sentence ends s with a full stop unless it already ends a sentence.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "?") {
		return s
	}
	return s + "."
}
