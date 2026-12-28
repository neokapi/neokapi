package profile

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// PatternHit is one prohibited-pattern match in a piece of text: which rule
// matched, at what byte range, and whether it fails. It is the pattern-side
// counterpart of VocabHit and carries the same byte offsets, so both feed the
// same run-anchored finding mapping.
type PatternHit struct {
	Category    Dimension
	Fails       bool
	Regex       string // the rule's regex source, as authored
	Description string // the rule's human description; may be empty
	Start       int    // byte offset into the searched text (inclusive)
	End         int    // byte offset into the searched text (exclusive)
	// Spelled is the match as the page shows it when an inline code stands for
	// its first or last character (MatchPatternsInRuns), such as a dash written
	// `&mdash;`. No span of the text holds it. Empty for every other match.
	Spelled string
}

// compiledPattern is a compiled regex and the words a match of it needs
// (neededWords).
type compiledPattern struct {
	re    *regexp.Regexp
	words []string
}

// patternCache holds the compiled form of every regex a profile has been matched
// with, keyed by the regex source. Profiles are matched once per block, so
// recompiling a pack's patterns for each block would dominate a corpus pass; the
// sources are configuration literals, so the cache is bounded by the packs and
// profiles a process loads. A source that does not compile caches a nil entry:
// ValidateProfile is where an author learns their regex is broken, and the
// matcher must not re-attempt (or panic on) it once per block.
var patternCache sync.Map // map[string]*compiledPattern

// compilePattern returns the compiled form of a regex source, or nil when the
// source does not compile.
func compilePattern(src string) *regexp.Regexp {
	if p := patternOf(src); p != nil {
		return p.re
	}
	return nil
}

// patternOf returns the compiled form of a regex source and the words it needs,
// or nil when the source does not compile.
func patternOf(src string) *compiledPattern {
	if cached, ok := patternCache.Load(src); ok {
		p, _ := cached.(*compiledPattern)
		return p
	}
	var p *compiledPattern
	if re, err := regexp.Compile(src); err == nil {
		p = &compiledPattern{re: re, words: neededWords(src)}
	}
	patternCache.Store(src, p)
	return p
}

// MatchPatterns returns every prohibited-pattern hit in text under the profile's
// style rules. Each rule's regex is matched as authored, with no implicit case
// folding and no implicit word boundaries: an author who wants either writes
// `(?i)` or `\b`. Matches are leftmost and non-overlapping within a rule and
// independent across rules, so two rules that describe the same span each raise
// their own hit. A hit fails only when its rule is marked failing
// (Pattern.Failing), and otherwise reports. A nil profile, an empty regex, a
// regex that does not compile, and a zero-width match all yield nothing.
//
// A rule scoped to prose or code reads the code spans of text (check.CodeSpans).
// Text from a block's runs goes through [MatchPatternsInRuns], which projects
// the runs onto the same kind of text first.
func MatchPatterns(p *VoiceProfile, text string) []PatternHit {
	return matchPatternText(p, PlainPatternText(text))
}

// MatchPatternsInRuns returns every prohibited-pattern hit in a block's runs,
// matched as [MatchPatterns] matches a string, against the projection
// [RunsPatternText] makes of them. Hit offsets are byte offsets into
// [model.RunsText] of the runs, the space model.RangeAnchorForBytes reads. A
// match whose first or last character an inline code stands for has Spelled.
func MatchPatternsInRuns(p *VoiceProfile, runs []model.Run) []PatternHit {
	t := RunsPatternText(runs)
	hits := matchPatternText(p, t)
	for i := range hits {
		hits[i].Spelled = t.spelled(hits[i].Start, hits[i].End)
		hits[i].Start = t.RealOffset(hits[i].Start)
		hits[i].End = t.RealOffset(hits[i].End)
	}
	return hits
}

// matchPatternText matches the profile's prohibited patterns against one
// projection. Offsets in the hits index into t.Text().
func matchPatternText(p *VoiceProfile, t PatternText) []PatternHit {
	text := t.Text()
	if p == nil || text == "" {
		return nil
	}
	// The byte ranges of code and of URLs, which are addresses (check.URLSpans).
	// Both are computed for the first match of any rule: most texts have none.
	var spans []span
	var urls [][2]int
	located := false

	searched := newWordText(text)

	var hits []PatternHit
	for _, pat := range p.Style.ProhibitedPatterns {
		src := strings.TrimSpace(pat.Regex)
		if src == "" {
			continue
		}
		compiled := patternOf(src)
		if compiled == nil || !searched.mayMatch(compiled.words) {
			continue
		}
		var notAfter *regexp.Regexp
		if src := strings.TrimSpace(pat.NotAfter); src != "" {
			if notAfter = compilePattern(src); notAfter == nil {
				continue
			}
		}

		var found []PatternHit
		matches := compiled.re.FindAllStringIndex(text, -1)
		if len(matches) > 0 && !located {
			spans, urls, located = t.codeSpans(), check.URLSpans(text), true
		}
		for _, m := range matches {
			// A zero-width match marks no text, so it can neither be shown to a
			// reader nor anchored to a run.
			if m[0] == m[1] {
				continue
			}
			if !inScope(pat.Scope, text, spans, m[0]) {
				continue
			}
			if insideURL(urls, m[0]) {
				continue
			}
			if notAfter != nil && notAfter.MatchString(text[:m[0]]) {
				continue
			}
			found = append(found, PatternHit{
				Category:    DimensionStyle,
				Fails:       pat.Failing(),
				Regex:       pat.Regex,
				Description: pat.Description,
				Start:       m[0],
				End:         m[1],
			})
		}

		// A rate permits some of what it matches. Under the ceiling nothing is
		// reported, because the rule says so; over it every match is, because
		// which occurrence is the excess is not a question the text answers.
		if pat.Rate != nil && len(found) <= pat.Rate.Allowance(countWords(text)) {
			continue
		}
		hits = append(hits, found...)
	}
	return hits
}

// PatternHitsToFindings maps prohibited-pattern hits onto voice findings: the
// presentation message, the offending snippet, and the run-anchored position.
// text is the searched string the hits index into; runs are the source runs
// those offsets are anchored to. Pass nil when matching against plain, run-less
// text (the position is then left zero). A Spelled hit is quoted as the page
// shows it and has no position, as a word is (HitsToFindings).
func PatternHitsToFindings(hits []PatternHit, text string, runs []model.Run) []VoiceFinding {
	if len(hits) == 0 {
		return nil
	}
	findings := make([]VoiceFinding, 0, len(hits))
	for _, hit := range hits {
		f := VoiceFinding{
			Category:     string(hit.Category),
			Fails:        hit.Fails,
			OriginalText: text[hit.Start:hit.End],
		}
		switch {
		case hit.Spelled != "":
			f.OriginalText = hit.Spelled
		case len(runs) > 0:
			f.Position = model.RangeAnchorForBytes(runs, hit.Start, hit.End)
		}
		if desc := strings.TrimSpace(hit.Description); desc != "" {
			f.Message = "Prohibited pattern: " + desc
		} else {
			f.Message = fmt.Sprintf("Prohibited pattern %q matched", hit.Regex)
		}
		// The regex identifies the rule: a host grouping findings by rule, or an
		// author tracing a finding back to the line in the profile that raised
		// it, has nothing else to key on.
		f.Metadata = map[string]string{"pattern": hit.Regex}
		if hit.Spelled != "" {
			f.Metadata[check.MetaSpelled] = "true"
		}
		findings = append(findings, f)
	}
	return findings
}

// Findings is a voice file's deterministic gate at BLOCK scope: the word rules
// the file carries plus the voice's prohibited style patterns, mapped onto
// findings in that order. runs anchors the findings' positions; pass nil for
// plain text.
//
// Every surface that reports what a profile says about a piece of text calls
// this rather than assembling the two matchers itself, so no surface can enforce
// one half of a profile and present it as the whole.
//
// The required patterns are not here, and the omission is the rule's semantics
// rather than a gap: see [DocumentFindings].
func Findings(p *VoiceProfile, text string, runs []model.Run) []VoiceFinding {
	findings := HitsToFindings(MatchTermRulesInRuns(CarriedRuleSets(p), text, runs), text, runs)
	return append(findings, PatternFindings(p, text, runs)...)
}

// PatternFindings applies presentation patterns and shared constraints without
// word-rule matching, for tools that locate terms in a separate shared pass.
//
// With runs, the patterns read the block's projection ([MatchPatternsInRuns])
// and text is taken to be model.RunsText(runs); without runs they read text.
func PatternFindings(p *VoiceProfile, text string, runs []model.Run) []VoiceFinding {
	findings := patternHitFindings(p, text, runs)
	return append(findings, constraintFindings(p, text, runs)...)
}

// patternHitFindings matches the profile's prohibited patterns against runs when
// there are any, and against text otherwise, and maps the hits onto findings.
func patternHitFindings(p *VoiceProfile, text string, runs []model.Run) []VoiceFinding {
	if len(runs) == 0 {
		return PatternHitsToFindings(MatchPatterns(p, text), text, nil)
	}
	return PatternHitsToFindings(MatchPatternsInRuns(p, runs), model.RunsText(runs), runs)
}

// DocumentFindings is the profile's deterministic gate at DOCUMENT scope: the
// required style patterns, over a whole document's text.
//
// "This text must contain X" is not a per-block assertion. Every paragraph of a
// page does not carry the call to action, the trademark line or the safety
// notice; the page does. Matched per block the way [Findings] matches the
// prohibited half, a required pattern would flag essentially every block of
// every document, so it is evaluated once, over the concatenation of a
// document's content, and the rules that found nothing are reported against the
// document rather than against any block in it. That is why a streaming tool,
// which sees one block at a time, cannot evaluate them and does not pretend to.
//
// Pass the whole document's text; an empty text still fails every required rule,
// because a document with no content carries nothing the rules ask for.
func DocumentFindings(p *VoiceProfile, text string) []VoiceFinding {
	return RequiredPatternFindings(UnmetRequiredPatterns(p, text))
}

// UnmetRequiredPatterns returns the profile's required patterns that text does
// not satisfy, in their declared order. Each rule's regex is matched as
// authored, with no implicit case folding and no implicit word boundaries, as
// [MatchPatterns] matches the prohibited half, so one profile's two pattern
// lists read the same way. An empty regex declares nothing and is skipped; a
// regex that does not compile is skipped for the same reason it is on the
// prohibited side (ValidateProfile is where an author learns it is broken, and
// a gate must not fail a document over a rule it cannot evaluate).
func UnmetRequiredPatterns(p *VoiceProfile, text string) []Pattern {
	if p == nil {
		return nil
	}
	var unmet []Pattern
	for _, pat := range p.Style.RequiredPatterns {
		src := strings.TrimSpace(pat.Regex)
		if src == "" {
			continue
		}
		re := compilePattern(src)
		if re == nil {
			continue
		}
		if !re.MatchString(text) {
			unmet = append(unmet, pat)
		}
	}
	return unmet
}

// RequiredPatternFindings maps unsatisfied required patterns onto voice
// findings. A required pattern's violation is an absence, so a finding carries
// no snippet and no position: there is no text to point at, which is the whole
// complaint. A finding fails only when its rule is marked failing
// (Pattern.Failing).
func RequiredPatternFindings(unmet []Pattern) []VoiceFinding {
	if len(unmet) == 0 {
		return nil
	}
	findings := make([]VoiceFinding, 0, len(unmet))
	for _, pat := range unmet {
		f := VoiceFinding{
			Category: string(DimensionStyle),
			Fails:    pat.Failing(),
			// The regex identifies the rule. It is the only thing an author has
			// to trace a finding back to the line in the profile that raised it.
			Metadata: map[string]string{"pattern": pat.Regex},
		}
		if desc := strings.TrimSpace(pat.Description); desc != "" {
			f.Message = "Required pattern absent: " + desc
		} else {
			f.Message = fmt.Sprintf("Required pattern %q is absent", pat.Regex)
		}
		findings = append(findings, f)
	}
	return findings
}

// PatternRuleCount is how many style pattern rules a profile applies: the
// number a surface reports as the profile's pattern-rule total. Both lists count
// because both are enforced: the prohibited patterns by [Findings] at block
// scope, the required ones by [DocumentFindings] at document scope. Reporting a
// count from anywhere else is how the two drift, and a rule counted but not
// applied is a profile claiming to govern something it does not.
func PatternRuleCount(p *VoiceProfile) int {
	if p == nil {
		return 0
	}
	return len(p.Style.ProhibitedPatterns) + len(p.Style.RequiredPatterns) + constraintPatternCount(p)
}

// BlockRuleCount is how many rules [Findings] applies to one block of text: the
// word rules the voice file carries, the prohibited style patterns and the
// applicable prohibited-pattern constraints. The required patterns apply at
// document scope and are not counted. A profile with no block rule has nothing
// to find in a block, so a block held to it alone was not checked.
func BlockRuleCount(p *VoiceProfile) int {
	if p == nil {
		return 0
	}
	words := 0
	for _, r := range p.CarriedTerms().Rules {
		if strings.TrimSpace(r.Term) != "" {
			words++
		}
	}
	return words + len(p.Style.ProhibitedPatterns) + constraintPatternCount(p)
}

// span is a half-open byte range of the text.
type span struct{ start, end int }

// headingLine reports whether the line containing pos is a Markdown heading.
func headingLine(text string, pos int) bool {
	start := strings.LastIndexByte(text[:pos], '\n') + 1
	line := text[start:]
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	return strings.HasPrefix(strings.TrimSpace(line), "#")
}

func within(spans []span, pos int) bool {
	for _, s := range spans {
		if pos >= s.start && pos < s.end {
			return true
		}
	}
	return false
}

// insideURL reports whether a match at pos starts inside one of the URLs, past
// its first character. A pattern that matches from where a URL starts, such as
// one for "http://", is a rule about the address and still fires; the words of
// its host and path are not prose for a pattern to judge.
func insideURL(urls [][2]int, pos int) bool {
	for _, u := range urls {
		if pos > u[0] && pos < u[1] {
			return true
		}
	}
	return false
}

// inScope reports whether a match at pos counts for a rule with this scope.
func inScope(scope, text string, spans []span, pos int) bool {
	switch scope {
	case "":
		return true
	case ScopeProse:
		return !within(spans, pos)
	case ScopeCode:
		return within(spans, pos)
	case ScopeHeading:
		return headingLine(text, pos)
	default:
		// An unrecognised scope is a rule nobody can read. Validation reports
		// it; matching treats it as unscoped rather than silently disabling it,
		// because a rule that quietly stops firing is the worse failure.
		return true
	}
}

// countWords counts whitespace-separated words, which is the unit a rate is
// stated in.
func countWords(text string) int { return len(strings.Fields(text)) }
