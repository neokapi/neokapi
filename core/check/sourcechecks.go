package check

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	// The rendered-fit measurer a slot's max_lines is held to when its
	// surface states a measure.
	_ "github.com/neokapi/neokapi/core/surface/fit"
	"github.com/neokapi/neokapi/core/tool"
)

// This file hosts the source-side checkers behind `kapi check`. They were
// once registry tools (content-lint, and the source scopes of length-check and
// pattern-check) but are check infrastructure, not user-facing pipeline tools:
// host.ComputeCheck instantiates them directly, so they live here, next to the
// Finding/Report vocabulary they produce.

// The ids of the source-side checkers: the name each records its findings
// under, and the name each is documented by. A finding's stable rule id is
// `<family>.<category>`, and the family is the one the venue attributes the
// checker to (host.collectFileDiagnostics reports the content-lint checker's
// findings under `hygiene`), not the id here.
//
// They are exported because a user meets these checkers and documentation is
// written for them, and this file is the only record of which ones exist.
// [SourceChecks] is the list, with the family and the categories each reports.
// The reference generator holds the authored dossiers under
// `scripts/gen-refs/nativedocs` to it: retiring a checker fails the build until
// its dossier goes with it, adding one fails until it has a dossier, and a
// dossier names exactly the rule ids the checker reports.
const (
	ContentLintID   = "content-lint"
	SourceLengthID  = "length-check"
	SourcePatternID = "pattern-check"
)

// The families the source-side checkers' findings are reported under: the
// first segment of the rule id a user reads, `hygiene.doubled-word`.
const (
	FamilyHygiene = "hygiene"
	FamilyLength  = "length"
	FamilyPattern = "pattern"
	FamilyComment = "comment"
	FamilyWording = "wording"
)

// The categories the content-lint checker reports, under [FamilyHygiene].
const (
	CategoryEmpty              = "empty"
	CategoryLeadingWhitespace  = "leading-whitespace"
	CategoryTrailingWhitespace = "trailing-whitespace"
	CategoryDoubleSpaces       = "double-spaces"
	CategoryDoubledWord        = "doubled-word"
	CategoryControlChar        = "control-char"
)

// The categories the length checker reports, under [FamilyLength].
const (
	CategoryMaxChars = "max-chars-exceeded"
	CategoryMaxLines = "max-lines-exceeded"
	CategoryMaxWords = "max-words-exceeded"
	// CategoryMaxSeconds is a spoken text over a speech surface's guidance
	// on duration.
	CategoryMaxSeconds = "max-seconds-exceeded"
)

// LengthCategory reports a category of the length checker: a block's source
// runs past a hard limit or the surface's guidance. A block with such a
// finding counts as over a limit in the project map.
func LengthCategory(category string) bool {
	switch category {
	case CategoryMaxChars, CategoryMaxLines, CategoryMaxWords, CategoryMaxSeconds:
		return true
	}
	return false
}

// The categories the pattern checker reports, under [FamilyPattern].
const (
	CategoryForbiddenPattern = "forbidden-pattern"
	CategoryPatternMissing   = "pattern-missing"
)

// SourceCheck is one source-side checker as a reader meets it: the id the code
// registers it under, the family its findings are reported under, and the
// categories it reports. A finding's rule id is `<Family>.<category>`.
type SourceCheck struct {
	ID         string
	Family     string
	Categories []string
}

// RuleIDs returns the rule ids the checker's findings carry, in the order the
// checker reports them.
func (c SourceCheck) RuleIDs() []string {
	out := make([]string, 0, len(c.Categories))
	for _, category := range c.Categories {
		out = append(out, RuleID(c.Family, category))
	}
	return out
}

// SourceChecks returns every source-side checker, in the order `kapi check`
// runs them, with the rule ids each reports.
func SourceChecks() []SourceCheck {
	return []SourceCheck{
		{ID: ContentLintID, Family: FamilyHygiene, Categories: []string{
			CategoryEmpty, CategoryLeadingWhitespace, CategoryTrailingWhitespace,
			CategoryDoubleSpaces, CategoryDoubledWord, CategoryControlChar,
		}},
		{ID: PlainWordingID, Family: FamilyWording, Categories: []string{CategoryThingAsPerson, CategoryProjectVerb}},
		{ID: SourceLengthID, Family: FamilyLength, Categories: []string{CategoryMaxChars, CategoryMaxLines, CategoryMaxWords, CategoryMaxSeconds}},
		{ID: SourcePatternID, Family: FamilyPattern, Categories: []string{CategoryForbiddenPattern, CategoryPatternMissing}},
		{ID: CommentStyleID, Family: FamilyComment, Categories: []string{CategorySentenceLength, CategoryCommentLength, CategoryCommentDensity}},
		{ID: GrammarID, Family: FamilyGrammar, Categories: []string{CategoryThingSubject, CategoryUnlistedForm}},
	}
}

// SourceCheckIDs returns the ids of every source-side checker, in the order
// `kapi check` runs them.
func SourceCheckIDs() []string {
	checks := SourceChecks()
	ids := make([]string, 0, len(checks))
	for _, c := range checks {
		ids = append(ids, c.ID)
	}
	return ids
}

// NewContentLintTool creates the generic, source-side content-hygiene checker.
// It inspects a single text (the source) with no target or locale comparison
// and records issues as Finding under the unified quality.findings annotation
// (Annotate), where they accumulate alongside other checkers. It is always-on
// in `kapi check`.
func NewContentLintTool() *tool.BaseTool {
	t := &tool.BaseTool{
		ToolName:        ContentLintID,
		ToolDescription: "Flags text-hygiene issues (empty, double spaces, doubled words, stray whitespace, control chars) in source content",
	}
	t.Annotate = func(v tool.BlockView) error {
		if !v.Translatable() {
			return nil
		}
		isComment := v.Type() == comment.BlockType && v.Property(comment.PropLanguage) != ""
		Annotate(v, ContentLintID, contentLintFindings(HygieneText(v.SourceRuns()), isComment))
		return nil
	}
	return t
}

// contentLintFindings runs the single-text hygiene heuristics over text and
// returns one Finding per issue. Empty/whitespace-only content is the single
// major issue (and short-circuits the rest); the remaining nits are minor.
//
// text must be a [HygieneText] flattening, not a plain SourceText: every
// predicate here is a judgement about the content's shape, which dropped
// inline-code runs distort. isComment selects the double-space rule for a
// comment's text (CommentDoubleSpaces).
func contentLintFindings(text string, isComment bool) []Finding {
	if strings.TrimSpace(text) == "" {
		return []Finding{{
			Category: CategoryEmpty,
			Fails:    true,
			Message:  "Content is empty or whitespace-only",
		}}
	}

	var findings []Finding

	if LeadingWhitespace(text) != "" {
		findings = append(findings, Finding{
			Category: CategoryLeadingWhitespace,
			Message:  "Content has leading whitespace",
		})
	}

	// The stray edge, not the whole one: a single terminating line break belongs
	// to the content the way a line ending does, and a format may require it
	// (see [StrayTrailingWhitespace]). This rule judges one text on its own, so
	// nothing else can tell the two apart for it.
	if StrayTrailingWhitespace(text) != "" {
		findings = append(findings, Finding{
			Category: CategoryTrailingWhitespace,
			Message:  "Content has trailing whitespace",
		})
	}

	// A comment reads a rule that leaves its layout out, so what it reports is a
	// slip the reader sees rather than alignment.
	doubleSpaces := DoubleSpaces
	if isComment {
		doubleSpaces = CommentDoubleSpaces
	}
	if doubleSpaces(text) {
		findings = append(findings, Finding{
			Category: CategoryDoubleSpaces,
			Message:  "Content contains consecutive spaces",
		})
	}

	if word := DoubledWord(text, ""); word != "" {
		findings = append(findings, Finding{
			Category:     CategoryDoubledWord,
			Message:      fmt.Sprintf("Content contains a doubled word: %q", word),
			OriginalText: word,
		})
	}

	if r, ok := firstControlChar(text); ok {
		findings = append(findings, Finding{
			Category: CategoryControlChar,
			Message:  fmt.Sprintf("Content contains a stray control character (U+%04X)", r),
		})
	}

	return findings
}

// LengthLimits is what the length checker holds a block to: the constraints
// in force at the point the blocks sit at, and the limits `kapi check
// --max-chars/--max-words` set for the run.
//
// Each block is held to the point's constraint together with the block's own
// format facts (constraint.Resolve): the strictest hard limit, and the
// surface guidance for the block's slot kind. MaxChars, when set, overrides
// the resolved hard character limit for every block; a translation still
// takes its language's allowance over it. A comment is held to MaxChars and
// MaxWords alone, because it fills no slot.
type LengthLimits struct {
	Point    constraint.Constraint
	MaxChars int
	MaxWords int
	// Placed answers the constraint at the points a selector places a block
	// at, by the block's key and signals, in place of Point. False keeps
	// Point.
	Placed func(b constraint.BlockRef) (constraint.Constraint, bool)
}

// Configured reports whether the run asks for a length check whatever the
// blocks hold: a flag, a hard limit at the point, or surface guidance.
func (l LengthLimits) Configured() bool {
	return l.MaxChars > 0 || l.MaxWords > 0 || l.Point.Measures() || l.Placed != nil
}

// For resolves the constraint one block is held to. b is the block's key, from
// which a slot kind may be read (constraint.Resolve), and its properties.
func (l LengthLimits) For(isComment bool, facts constraint.Constraint, b constraint.BlockRef) constraint.Constraint {
	var c constraint.Constraint
	if !isComment {
		point := l.Point
		if l.Placed != nil {
			if placed, ok := l.Placed(b); ok {
				point = placed
			}
		}
		c = constraint.Resolve(point, facts, b)
	}
	if l.MaxChars > 0 {
		c.MaxChars = l.MaxChars
	}
	return c
}

// HasConstraintFacts reports whether any translatable block carries a
// constraint fact a format recorded (constraint.FromBlock).
func HasConstraintFacts(blocks []*model.Block) bool {
	for _, b := range blocks {
		if b != nil && b.Translatable && !comment.IsBlock(b) {
			if c := constraint.FromBlock(b); c.MaxChars > 0 || c.MaxLines > 0 {
				return true
			}
		}
	}
	return false
}

// NewSourceLengthTool creates the source-scope length checker behind `kapi
// check`: it holds each block's source to the constraint resolved for it
// (LengthLimits.For) and to the run's word limit. It errors on negative
// limits.
func NewSourceLengthTool(l LengthLimits) (*tool.BaseTool, error) {
	if l.MaxChars < 0 {
		return nil, errors.New("length-check: MaxChars must be non-negative")
	}
	if l.MaxWords < 0 {
		return nil, errors.New("length-check: MaxWords must be non-negative")
	}
	t := &tool.BaseTool{
		ToolName:        SourceLengthID,
		ToolDescription: "Verifies source length constraints (chars, lines, words)",
	}
	t.Annotate = func(v tool.BlockView) error {
		if !v.Translatable() {
			return nil
		}
		isComment := v.Type() == comment.BlockType && v.Property(comment.PropLanguage) != ""
		props := v.Properties()
		limit := l.For(isComment, constraint.FromFacts(v.DisplayHint(), props), constraint.BlockRef{Key: v.Name(), Props: props}).For("")
		findings := ConstraintFindings(limit, v.SourceText(), "Source")
		Annotate(v, SourceLengthID, append(findings, wordLimitFindings(v.SourceText(), "Source", l.MaxWords)...))
		return nil
	}
	return t, nil
}

// ConstraintFindings holds text to a resolved limit, attributing each finding
// to subject ("Source", "Translation (nb)"). The message names the count, the
// limit and, for a translation, the allowance the limit took.
//
// A hard limit fails. A surface's guidance reports, and fails only when a
// person marked the slot `fails: true` without `advisory: true`; its message
// names the surface and the slot kind, and its metadata carries
// `guidance: true`. A line count measured at the surface's width and font
// says so in the message and carries `rendered: true`.
func ConstraintFindings(limit constraint.Limit, text, subject string) []Finding {
	var findings []Finding
	for _, v := range limit.Exceeds(text) {
		category, unit, key := "", "", ""
		switch v.Measure {
		case constraint.MeasureChars:
			category, unit, key = CategoryMaxChars, "characters", "max_chars"
		case constraint.MeasureLines:
			category, unit, key = CategoryMaxLines, "lines", "max_lines"
		case constraint.MeasureWords:
			category, unit, key = CategoryMaxWords, "words", "max_words"
		case constraint.MeasureSeconds:
			category, unit, key = CategoryMaxSeconds, "seconds spoken", "max_seconds"
		default:
			continue
		}
		bound := strconv.Itoa(v.Max)
		meta := map[string]string{"count": strconv.Itoa(v.Count), key: strconv.Itoa(v.Max)}
		var msg string
		if v.Guidance {
			if v.Measure == constraint.MeasureChars && limit.Guide.Allowance != 0 {
				bound += fmt.Sprintf(" (%d + %s for %s)", limit.Guide.BaseChars, limit.Guide.Allowance, limit.Language)
			}
			if v.Rendered {
				unit = "lines " + limit.Guide.MeasureText()
				meta["rendered"] = "true"
				meta["width_px"] = strconv.Itoa(limit.Guide.Measure.WidthPx)
			}
			msg = fmt.Sprintf("%s has %d %s, over the %s guidance of %s", subject, v.Count, unit, guidanceSubject(limit), bound)
			meta["guidance"] = "true"
			if limit.Surface != "" {
				meta["surface"] = limit.Surface
			}
			if limit.Kind != "" {
				meta["kind"] = limit.Kind
			}
		} else {
			if v.Measure == constraint.MeasureChars {
				if note := limit.AllowanceNote(); note != "" {
					bound += " (" + note + ")"
				}
			}
			msg = fmt.Sprintf("%s has %d %s, exceeds maximum of %s", subject, v.Count, unit, bound)
		}
		findings = append(findings, Finding{Category: category, Fails: v.Fails, Message: msg, Metadata: meta})
	}
	return findings
}

// guidanceSubject names whose guidance a text ran past: "phone button".
func guidanceSubject(l constraint.Limit) string {
	var parts []string
	if l.Surface != "" {
		parts = append(parts, l.Surface)
	}
	if l.Kind != "" {
		parts = append(parts, l.Kind)
	}
	if len(parts) == 0 {
		return "surface"
	}
	return strings.Join(parts, " ")
}

// wordLimitFindings holds text to an absolute word limit.
func wordLimitFindings(text, subject string, maxWords int) []Finding {
	var findings []Finding
	if maxWords > 0 {
		wordCount := model.CountWords(text)
		if wordCount > maxWords {
			findings = append(findings, Finding{
				Category: CategoryMaxWords,
				Fails:    true,
				Message:  fmt.Sprintf("%s has %d words, exceeds maximum of %d", subject, wordCount, maxWords),
			})
		}
	}
	return findings
}

// PatternRule defines a regex pattern to validate in source content.
type PatternRule struct {
	Name         string // Human-readable name (e.g., "forbidden-1", "required-1")
	Pattern      string // Regex pattern to match (e.g., `(?i)todo`, `&\w+;`)
	MustMatch    bool   // If true, pattern MUST appear in the source
	MustNotMatch bool   // If true, pattern must NOT appear in the source
}

// NewSourcePatternTool creates the source-scope pattern checker behind `kapi
// check --forbid/--require`: forbidden (MustNotMatch) patterns must be absent
// from the source, required (MustMatch) patterns must be present. It errors on
// empty, invalid, or contradictory rules, mirroring the retired pattern-check
// config validation.
func NewSourcePatternTool(rules []PatternRule) (*tool.BaseTool, error) {
	type compiledRule struct {
		PatternRule
		re *regexp.Regexp
	}
	compiled := make([]compiledRule, len(rules))
	for i, rule := range rules {
		if rule.Pattern == "" {
			return nil, fmt.Errorf("pattern-check: Patterns[%d].Pattern is empty", i)
		}
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			return nil, fmt.Errorf("pattern-check: Patterns[%d].Pattern is invalid: %w", i, err)
		}
		if rule.MustMatch && rule.MustNotMatch {
			return nil, fmt.Errorf("pattern-check: Patterns[%d] cannot have both MustMatch and MustNotMatch", i)
		}
		compiled[i] = compiledRule{PatternRule: rule, re: re}
	}

	t := &tool.BaseTool{
		ToolName:        SourcePatternID,
		ToolDescription: "Validates forbidden and required regex patterns in source content",
	}
	t.Annotate = func(v tool.BlockView) error {
		if !v.Translatable() {
			return nil
		}
		text := v.SourceText()
		var findings []Finding
		for _, rule := range compiled {
			if rule.MustMatch && !rule.re.MatchString(text) {
				findings = append(findings, Finding{
					Category: CategoryPatternMissing,
					Fails:    true,
					Message: fmt.Sprintf("Pattern %q (%s): required pattern not found in source",
						rule.Name, rule.Pattern),
				})
			}
			if rule.MustNotMatch {
				if loc := rule.re.FindString(text); loc != "" {
					findings = append(findings, Finding{
						Category: CategoryForbiddenPattern,
						Fails:    true,
						Message: fmt.Sprintf("Pattern %q (%s): forbidden pattern found in source",
							rule.Name, rule.Pattern),
						OriginalText: loc,
					})
				}
			}
		}
		Annotate(v, SourcePatternID, findings)
		return nil
	}
	return t, nil
}

// HygieneCanaries is the known-bad input the content-hygiene checker must flag.
func HygieneCanaries() []Canary {
	return []Canary{
		{Name: "doubled word", Block: CanaryBlock("A canary with a doubled doubled word."), Expect: CategoryDoubledWord},
		{
			Name:   "double space in a comment",
			Block:  commentCanary("func/Canary", true, "A canary comment with two  spaces.\nIts next line holds no column."),
			Expect: CategoryDoubleSpaces,
		},
	}
}

// LengthCanaries returns, for each limit that is set, text one past it.
//
// A run whose only limits are a format's block facts gets a canary carrying
// such a fact, so the checker is shown to read them.
func LengthCanaries(l LengthLimits) []Canary {
	var out []Canary
	maxChars, maxWords := l.For(false, constraint.Constraint{}, constraint.BlockRef{}).MaxChars, l.MaxWords
	if maxChars > 0 {
		out = append(out, Canary{
			Name:   fmt.Sprintf("%d characters", maxChars+1),
			Block:  CanaryBlock(strings.Repeat("x", maxChars+1)),
			Expect: CategoryMaxChars,
		})
	}
	if lines := l.Point.MaxLines; lines > 0 {
		out = append(out, Canary{
			Name:   fmt.Sprintf("%d lines", lines+1),
			Block:  CanaryBlock(strings.TrimSuffix(strings.Repeat("x\n", lines+1), "\n")),
			Expect: CategoryMaxLines,
		})
	}
	if maxChars == 0 && l.Point.MaxLines == 0 {
		b := CanaryBlock("xxxxx")
		b.DisplayHint = &model.DisplayHint{MaxLength: 4}
		out = append(out, Canary{Name: "5 characters in a 4-character slot", Block: b, Expect: CategoryMaxChars})
	}
	if maxWords > 0 {
		out = append(out, Canary{
			Name:   fmt.Sprintf("%d words", maxWords+1),
			Block:  CanaryBlock(strings.TrimSpace(strings.Repeat("w ", maxWords+1))),
			Expect: CategoryMaxWords,
		})
	}
	return out
}

// PatternCanaries returns a canary for each rule: text a forbidden pattern
// matches, or text a required pattern does not. A rule that no text can violate
// (a forbidden pattern that only matches the empty string, a required one such
// as `.*`) checks nothing, and because each rule was asked for explicitly, the
// whole set is then reported as uncheckable rather than partly probed.
func PatternCanaries(rules []PatternRule) ([]Canary, string) {
	var out []Canary
	for _, rule := range rules {
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			return nil, fmt.Sprintf("pattern %q does not compile", rule.Pattern)
		}
		switch {
		case rule.MustNotMatch:
			text, ok := TextMatching(re)
			if !ok {
				return nil, fmt.Sprintf("no text can contain the forbidden pattern %q", rule.Pattern)
			}
			out = append(out, Canary{Name: "forbidden " + rule.Name, Block: CanaryBlock(text), Expect: CategoryForbiddenPattern})
		case rule.MustMatch:
			text, ok := TextNotMatching(re)
			if !ok {
				return nil, fmt.Sprintf("every text satisfies the required pattern %q", rule.Pattern)
			}
			out = append(out, Canary{Name: "required " + rule.Name, Block: CanaryBlock(text), Expect: CategoryPatternMissing})
		}
	}
	return out, ""
}

// firstControlChar returns the first non-whitespace control character in s.
// Tab, newline, and carriage return are treated as ordinary whitespace, so only
// stray control codes (e.g. NUL, BEL, ESC) are reported.
func firstControlChar(s string) (rune, bool) {
	for _, r := range s {
		switch r {
		case '\t', '\n', '\r':
			continue
		}
		if unicode.IsControl(r) {
			return r, true
		}
	}
	return 0, false
}
