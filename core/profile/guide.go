package profile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// RenderVoiceGuide produces a markdown-formatted voice guide optimized for
// LLM consumption. It is the single source of truth for turning a VoiceProfile
// into prompt text — used by the AI translate prompt (so generation is on-brand),
// the voice check tool, the local `kapi voice show` command, and the
// bowrain cloud MCP `get_voice_guide` tool.
//
// Output is deterministic: slices render in their declared order and map-derived
// sections (abbreviations) are sorted by key, so the same profile always yields
// byte-identical text.
func RenderVoiceGuide(p *VoiceProfile) string {
	var b strings.Builder
	if p == nil {
		return ""
	}

	fmt.Fprintf(&b, "# Voice Guide: %s\n\n", p.Name)
	if p.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", p.Description)
	}

	if guidance := constraintGuide(p); guidance != "" {
		b.WriteString("## Shared constraints\n")
		b.WriteString(guidance + "\n\n")
	}

	// A field the profile leaves unset renders nothing, and a section with
	// nothing set renders no heading: "- Humor:" with no value reads to a model
	// as a rule it cannot follow.
	section(&b, "Tone", toneLines(p))
	section(&b, "Style Rules", styleLines(p))

	// The word rules the voice file carries: a starter pack's terms.
	if carried := p.CarriedTerms(); len(carried.Rules) > 0 {
		fmt.Fprintf(&b, "## Terms (%s)\n", carried.From)
		for _, t := range carried.Rules {
			b.WriteString(termLine(t) + "\n")
		}
		b.WriteString("\n")
	}

	// Examples
	if len(p.Examples) > 0 {
		b.WriteString("## Examples\n")
		for i, ex := range p.Examples {
			fmt.Fprintf(&b, "### Example %d", i+1)
			if ex.Category != "" {
				fmt.Fprintf(&b, " (%s)", ex.Category)
			}
			b.WriteString("\n")
			fmt.Fprintf(&b, "- Before: %q\n", ex.Before)
			fmt.Fprintf(&b, "- After: %q\n", ex.After)
			if ex.Explanation != "" {
				fmt.Fprintf(&b, "- Why: %s\n", ex.Explanation)
			}
			b.WriteString("\n")
		}
	}

	return b.String()
}

// section writes one `##` section of the guide, or nothing when it has no
// lines.
func section(b *strings.Builder, title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "## %s\n", title)
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
}

// toneLines are the tone fields the profile sets, one line each.
func toneLines(p *VoiceProfile) []string {
	var lines []string
	if len(p.Tone.Personality) > 0 {
		lines = append(lines, "- Personality: "+strings.Join(p.Tone.Personality, ", "))
	}
	for _, f := range []struct{ label, value string }{
		{"Formality", p.Tone.Formality},
		{"Emotion", p.Tone.Emotion},
		{"Humor", p.Tone.Humor},
		{"Guidelines", p.Tone.Guidelines},
	} {
		if v := strings.TrimSpace(f.value); v != "" {
			lines = append(lines, "- "+f.label+": "+v)
		}
	}
	return lines
}

// styleLines are the style rules the profile sets. Pattern lists and comment
// limits carry nested lines, so an entry may span several.
func styleLines(p *VoiceProfile) []string {
	var lines []string
	if p.Style.ActiveVoice {
		lines = append(lines, "- Use active voice")
	}
	for _, f := range []struct{ label, value string }{
		{"Sentence length", p.Style.SentenceLength},
		{"Point of view", p.Style.PersonPOV},
		{"Contractions", p.Style.Contractions},
	} {
		if v := strings.TrimSpace(f.value); v != "" {
			lines = append(lines, "- "+f.label+": "+v)
		}
	}
	// Both renderers name the words a pattern bans (#2240), so the guide a
	// person or an assistant reads says which words a rule means.
	if len(p.Style.ProhibitedPatterns) > 0 {
		lines = append(lines, "- Prohibited patterns:")
		for _, pat := range p.Style.ProhibitedPatterns {
			lines = append(lines, "  - "+patternHint(pat)+outcomeHint(pat))
		}
	}
	if len(p.Style.RequiredPatterns) > 0 {
		lines = append(lines, "- Required in the document:")
		for _, pat := range p.Style.RequiredPatterns {
			lines = append(lines, "  - "+patternHint(pat)+outcomeHint(pat))
		}
	}
	lines = append(lines, commentLimitLines(p)...)
	return lines
}

// commentLimitLines renders the code-comment limits a profile sets, nil when
// it sets none.
func commentLimitLines(p *VoiceProfile) []string {
	if p.Style.Comments == nil {
		return nil
	}
	l := p.Style.Comments.Limits()
	return []string{
		"- Code comments:",
		fmt.Sprintf("  - A sentence: at most %d words", l.SentenceWords),
		fmt.Sprintf("  - A comment that documents no declaration: at most %d words", l.CommentWords),
		fmt.Sprintf("  - A declaration's doc comment: at most %d words", l.DocWords),
		fmt.Sprintf("  - A package or module doc comment: at most %d words", l.PackageDocWords),
		"  - Code spans, references and links are not counted as words",
		fmt.Sprintf("  - A change adding %d or more comment lines: at most %s comment lines for each code line it adds, "+
			"not counting the package doc comment", l.DensityMinLines, strconv.FormatFloat(l.DensityRatio, 'f', -1, 64)),
	}
}

// maxCompactExamples is how many before/after pairs the compact form carries.
// Three is what vendor guidance suggests is enough to steer, and this form
// exists to be short.
const maxCompactExamples = 3

// RenderVoiceGuideCompact renders a condensed single-paragraph form of the
// profile's actionable rules, intended for inlining into a translation system
// prompt where the full guide would be too verbose. Every constraint the full
// guide renders is represented: tone (personality, formality, emotion, humor,
// guidelines), style (active voice, sentence length, point of view,
// contractions, prohibited and required patterns), and vocabulary bans
// (forbidden and competitor terms, with or without a replacement), so no
// populated profile field is silently dead context at generation time. Only
// the illustrative material (preferred terms, examples) is left to the full
// guide; preferred term renderings travel as term rules instead. Output is
// deterministic.
//
// This is the prompt's wording. Stored translations are keyed by VoiceKey,
// which renders the same fields in a frozen form, so a rewording here serves
// every stored translation again. To reword, give this function a body of its
// own and leave voiceGuideCompactV1 as it is.
func RenderVoiceGuideCompact(p *VoiceProfile) string { return voiceGuideCompactV1(p) }

// voiceGuideCompactV1 is the compact guide as VoiceKey renders it. Its output
// for any profile is part of every stored translation's context fingerprint,
// so it never changes: testdata/voice_key.golden holds it.
func voiceGuideCompactV1(p *VoiceProfile) string {
	if p == nil {
		return ""
	}
	var parts []string
	if len(p.Tone.Personality) > 0 {
		parts = append(parts, "personality: "+strings.Join(p.Tone.Personality, ", "))
	}
	if p.Tone.Formality != "" {
		parts = append(parts, "formality: "+p.Tone.Formality)
	}
	if p.Tone.Emotion != "" {
		parts = append(parts, "emotion: "+p.Tone.Emotion)
	}
	if p.Tone.Humor != "" {
		parts = append(parts, "humor: "+p.Tone.Humor)
	}
	if p.Style.ActiveVoice {
		parts = append(parts, "use active voice")
	}
	if p.Style.SentenceLength != "" {
		parts = append(parts, "sentence length: "+p.Style.SentenceLength)
	}
	if p.Style.PersonPOV != "" {
		parts = append(parts, "point of view: "+p.Style.PersonPOV)
	}
	if p.Style.Contractions != "" {
		parts = append(parts, "contractions: "+p.Style.Contractions)
	}

	var b strings.Builder
	if len(parts) > 0 {
		fmt.Fprintf(&b, "Voice profile (%s).", strings.Join(parts, "; "))
	}

	if g := strings.TrimSpace(p.Tone.Guidelines); g != "" {
		fmt.Fprintf(&b, " Tone guidance: %s", g)
		if !strings.HasSuffix(g, ".") {
			b.WriteString(".")
		}
	}

	if hints := patternHints(p.Style.ProhibitedPatterns); len(hints) > 0 {
		b.WriteString(" Avoid these patterns: ")
		b.WriteString(strings.Join(hints, "; "))
		b.WriteString(".")
	}

	if hints := patternHints(p.Style.RequiredPatterns); len(hints) > 0 {
		b.WriteString(" The document must carry these: ")
		b.WriteString(strings.Join(hints, "; "))
		b.WriteString(".")
	}

	if p.Style.Comments != nil {
		l := p.Style.Comments.Limits()
		fmt.Fprintf(&b, " Code comments: a sentence over %d words is flagged, and so is a comment over %d words, "+
			"a doc comment over %d or a package doc comment over %d, and a change adding %d or more comment lines and more than %s for each code line.",
			l.SentenceWords, l.CommentWords, l.DocWords, l.PackageDocWords,
			l.DensityMinLines, strconv.FormatFloat(l.DensityRatio, 'f', -1, 64))
	}

	swaps := termSwaps(p)
	if len(swaps) > 0 {
		b.WriteString(" Never use these terms (use the replacement): ")
		b.WriteString(strings.Join(swaps, "; "))
		b.WriteString(".")
	}

	if bans := termBans(p); len(bans) > 0 {
		b.WriteString(" Never use these terms (rephrase to avoid them): ")
		b.WriteString(strings.Join(bans, "; "))
		b.WriteString(".")
	}

	// The examples, which this used to drop entirely.
	//
	// A before/after pair is the strongest steering a profile carries: describing
	// a register has been measured not to move a model's output, and showing one
	// has. Dropping them left the translation path — the one place kapi writes
	// prose on a user's behalf at scale — with only the description.
	//
	// Capped, because this form exists to be short. The full guide has them all.
	if len(p.Examples) > 0 {
		b.WriteString(" Rewrite in this direction: ")
		var pairs []string
		for i, ex := range p.Examples {
			if i >= maxCompactExamples {
				break
			}
			if ex.Before == "" || ex.After == "" {
				continue
			}
			pairs = append(pairs, fmt.Sprintf("%q becomes %q", ex.Before, ex.After))
		}
		b.WriteString(strings.Join(pairs, "; "))
		b.WriteString(".")
	}
	if guidance := constraintGuide(p); guidance != "" {
		b.WriteString(" Shared constraints: " + guidance)
	}
	return strings.TrimSpace(b.String())
}

// termLine renders one rule the way it is meant to be obeyed.
//
// Three shapes, and the middle one is why this exists. A rule whose replacement
// IS its term says "use this word, and here is how" — a convention, not a ban.
// Rendering it as a swap produced, from a profile kapi inferred itself:
//
//   - ~~grep~~ → use **grep**
//   - ~~PCRE2~~ → use **PCRE2**
//
// which instructs a model to avoid a word in favour of that word. The note said
// what the rule actually was ("named plainly and given its own entry; no
// put-downs") and was rendered for preferred terms only, so the one section
// where it carried the whole meaning was the one that dropped it.
//
// The comparison is exact rather than case-folded: `Ripgrep` → `ripgrep` is a
// real rule about capitalisation, and folding would silence it.
func termLine(t TermRule) string {
	var b strings.Builder
	switch {
	case t.Term == "":
		// A preferred form, which rejects nothing.
		fmt.Fprintf(&b, "- **%s**", t.Replacement)
	case t.Replacement == "":
		// A ban with nothing to use instead. It shares a list with preferred
		// forms, so it is struck through to read as one.
		fmt.Fprintf(&b, "- ~~%s~~", t.Term)
	case t.Replacement != t.Term:
		fmt.Fprintf(&b, "- ~~%s~~ → use **%s**", t.Term, t.Replacement)
	default:
		// A replacement identical to the term states a convention for the
		// word, not a swap, so it is not struck through.
		fmt.Fprintf(&b, "- **%s**", t.Term)
	}
	if t.Note != "" {
		fmt.Fprintf(&b, ": %s", t.Note)
	}
	return b.String()
}

// patternHints returns a pattern list's prompt-facing hints, in declared order.
//
// Both halves, and this is the fix for issue #2240. The description said WHY a
// pattern is banned and the regex says WHAT is banned, and the description won:
// a rule carrying
//
//	regex:       (?i)\b(?:endpoint|payload|webhook|HTTP POST|JSON|HMAC|API)\b
//	description: implementation vocabulary, which this reader does not have
//
// reached the model as "avoid these patterns: implementation vocabulary, which
// this reader does not have", naming none of the seven words. The document it
// then wrote used five of them, each a violation the check would flag. A user
// who wrote a careful description made the guide LESS actionable than one who
// wrote none.
//
// Duplicates are dropped: two patterns sharing a description rendered the same
// sentence twice and spent context on nothing.
func patternHints(pats []Pattern) []string {
	var hints []string
	seen := map[string]bool{}
	for _, pat := range pats {
		hint := patternHint(pat)
		if hint == "" || seen[hint] {
			continue
		}
		seen[hint] = true
		hints = append(hints, hint)
	}
	return hints
}

// patternHint renders one pattern as something a model can act on.
func patternHint(pat Pattern) string {
	desc := strings.TrimSpace(pat.Description)
	words := patternWords(pat.Regex)

	// A rate and a scope change what the rule asks for, so a guide that omitted
	// them would state a stricter or wider rule than the check enforces — the
	// same defect as a pattern arriving without its words (#2240), one field
	// along.
	var qualifiers []string
	if r := pat.Rate; r != nil && r.Max > 0 {
		per := r.Per
		if per <= 0 {
			per = DefaultRateWindow
		}
		qualifiers = append(qualifiers, fmt.Sprintf("at most %d per %d words", r.Max, per))
	}
	switch pat.Scope {
	case ScopeProse:
		qualifiers = append(qualifiers, "in prose, not in code")
	case ScopeCode:
		qualifiers = append(qualifiers, "in code samples only")
	case ScopeHeading:
		qualifiers = append(qualifiers, "in headings only")
	}
	if len(qualifiers) > 0 {
		suffix := ", " + strings.Join(qualifiers, ", ")
		if desc != "" && words != "" {
			return desc + " (" + words + ")" + suffix
		}
		if desc != "" {
			return desc + suffix
		}
		return strings.TrimSpace(pat.Regex) + suffix
	}

	switch {
	case desc != "" && words != "":
		return desc + " (" + words + ")"
	case desc != "":
		// Nothing extractable — an anchor, a character class, a backreference.
		// The description alone is what there is.
		return desc
	default:
		return strings.TrimSpace(pat.Regex)
	}
}

// patternWords pulls the literal words out of a regex, for the common shape a
// vocabulary rule takes: an alternation of plain words.
//
// A regex is poor prompt material and a word list is good prompt material, so
// this renders the list where the pattern is one and says nothing where it is
// not. Only literals survive: a piece carrying any regex syntax is dropped
// rather than shown to a model as though it were a word.
//
// It splits rather than matches. Matching each alternative with its delimiters
// cannot see consecutive ones — in `(a|b|c)` the match for `b` consumes both
// pipes, so `c` has no opening delimiter left and vanishes. That silently
// dropped every other word in a list.
func patternWords(regex string) string {
	if regex == "" {
		return ""
	}
	var words []string
	seen := map[string]bool{}
	for _, piece := range splitTopLevel(regex) {
		w := literalWord(piece)
		if w == "" || seen[strings.ToLower(w)] {
			continue
		}
		seen[strings.ToLower(w)] = true
		words = append(words, w)
	}
	if len(words) == 0 {
		return ""
	}
	if len(words) > maxPatternWords {
		words = append(words[:maxPatternWords:maxPatternWords], "…")
	}
	return "such as " + strings.Join(words, ", ")
}

// splitTopLevel splits a regex on the alternation pipes at its shallowest
// depth, leaving nested ones alone.
//
// Splitting on every pipe reaches inside nested groups: `chang(er|ing)` yielded
// the piece `ing)`, which trimmed to `ing` and was published to a model as a
// word to avoid. A fragment of a word is worse than no word, because a reader
// of the guide cannot tell it is one.
func splitTopLevel(regex string) []string {
	depth, min := 0, -1
	for _, r := range regex {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '|':
			if min < 0 || depth < min {
				min = depth
			}
		}
	}
	if min < 0 {
		return []string{regex}
	}
	if min > 0 && alternationInsideWord(regex, min) {
		return nil
	}
	var out []string
	depth, start := 0, 0
	for i, r := range regex {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == min {
				out = append(out, regex[start:i])
				start = i + 1
			}
		}
	}
	return append(out, regex[start:])
}

// alternationInsideWord reports whether a group holding the alternation at
// depth sits against a word character: `glossar(y|ies)` or
// `localiz(e|ing|ation)`. Its alternatives are then endings of one word, and
// an ending such as `ies` read as a word to avoid misleads a writer, so the
// pattern yields no words at all. `\b` before a group is a boundary, not a
// letter.
func alternationInsideWord(regex string, depth int) bool {
	isWord := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
	}
	var opens []int
	for i := range len(regex) {
		switch regex[i] {
		case '(':
			opens = append(opens, i)
		case ')':
			if len(opens) == 0 {
				continue
			}
			o := opens[len(opens)-1]
			opens = opens[:len(opens)-1]
			if len(opens) != depth-1 || !strings.Contains(regex[o:i], "|") {
				continue
			}
			before := o > 0 && (regex[o-1] == ']' || isWord(regex[o-1]) && (o < 2 || regex[o-2] != '\\'))
			after := i+1 < len(regex) && (regex[i+1] == '[' || isWord(regex[i+1]))
			if before || after {
				return true
			}
		}
	}
	return false
}

// literalWord strips the syntax around one alternative and returns what is left
// when that is a plain word or phrase, else "".
func literalWord(piece string) string {
	// Until nothing more comes off: the syntax nests, so `(?i)\b(?:endpoint`
	// needs three passes and one pass each dropped the first and last word of
	// every list.
	for changed := true; changed; {
		changed = false
		for _, prefix := range []string{"(?i)", "(?s)", "(?m)", "(?:", "(", `\b`, "^"} {
			if t := strings.TrimPrefix(strings.TrimSpace(piece), prefix); t != piece {
				piece, changed = t, true
			}
		}
		for _, suffix := range []string{")", `\b`, "$"} {
			if t := strings.TrimSuffix(strings.TrimSpace(piece), suffix); t != piece {
				piece, changed = t, true
			}
		}
	}
	piece = strings.TrimSpace(piece)
	if len(piece) < 3 {
		return ""
	}
	// Anything still carrying syntax is not a word. Checked after trimming, so
	// a genuine word that merely sat inside a group is kept.
	if strings.ContainsAny(piece, `\[](){}*+?.^$|`) {
		return ""
	}
	for i, r := range piece {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == ' ' || r == '-'
		if !ok || (i == 0 && !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))) {
			return ""
		}
	}
	return piece
}

// maxPatternWords caps the list. A rule banning fifty words does not need all
// fifty in the prompt to be followed, and the check still holds every one.
const maxPatternWords = 12

// termSwaps returns deterministic "term → replacement" hints derived from
// the carried word rules that declare a replacement.
func termSwaps(p *VoiceProfile) []string {
	if p == nil {
		return nil
	}
	var swaps []string
	add := func(rules []TermRule) {
		for _, t := range rules {
			// A replacement identical to its term is a convention, not a swap;
			// rendering it as one tells a model to avoid a word in favour of
			// itself. See termLine.
			if t.Replacement != "" && t.Replacement != t.Term {
				swaps = append(swaps, fmt.Sprintf("%q → %q", t.Term, t.Replacement))
			}
		}
	}
	add(p.CarriedTerms().Rules)
	sort.Strings(swaps)
	return swaps
}

// termBans returns deterministic quoted bans derived from the carried word
// rules that declare NO replacement — the counterpart of termSwaps,
// so a bare ban still reaches the model instead of being dead context.
func termBans(p *VoiceProfile) []string {
	if p == nil {
		return nil
	}
	var bans []string
	add := func(rules []TermRule) {
		for _, t := range rules {
			if t.Term != "" && t.Replacement == "" {
				bans = append(bans, fmt.Sprintf("%q", t.Term))
			}
		}
	}
	add(p.CarriedTerms().Rules)
	sort.Strings(bans)
	return bans
}

// outcomeHint says what a match of a pattern rule does in a check: it fails
// a check when the rule is marked failing, and otherwise it reports.
func outcomeHint(pat Pattern) string {
	if pat.Failing() {
		return "; fails a check"
	}
	return "; reports"
}
