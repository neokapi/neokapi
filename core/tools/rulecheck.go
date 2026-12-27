package tools

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/ianaindex"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/icu"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// Default length-ratio thresholds for the qa length checks. These mirror the
// Okapi Framework bridge length-checker defaults.
const (
	DefaultLengthBreak      = 20  // character count dividing "short" from "long" text
	DefaultMaxPctLongText   = 200 // max target/source % for long text
	DefaultMaxPctShortText  = 350 // max target/source % for short text
	DefaultMinPctLongText   = 45  // min target/source % for long text
	DefaultMinPctShortText  = 30  // min target/source % for short text
	DefaultAbsoluteMaxChars = 255 // absolute max character count
)

// RuleCheckConfig holds configuration for the rule-based check tool.
type RuleCheckConfig struct {
	TargetLocale model.LocaleID `json:"target_locale,omitempty" schema:"-"`

	// --- General checks ---
	CheckLeadingWhitespace        bool   `json:"check_leading_whitespace,omitempty"         schema:"title=Check Leading Whitespace,description=Check for leading whitespace mismatches between source and target,default=true,group=general"`
	CheckTrailingWhitespace       bool   `json:"check_trailing_whitespace,omitempty"         schema:"title=Check Trailing Whitespace,description=Check for trailing whitespace mismatches between source and target,default=true,group=general"`
	CheckEmptyTarget              bool   `json:"check_empty_target,omitempty"                schema:"title=Warn on Empty Target,description=Check for empty target when source has content,default=true,group=general"`
	CheckEmptySource              bool   `json:"check_empty_source,omitempty"                schema:"title=Warn on Non-Empty Target with Empty Source,description=Check for non-empty target when source is empty,default=true,group=general"`
	CheckTargetSameAsSource       bool   `json:"check_target_same_as_source,omitempty"         schema:"title=Warn on Target Same as Source,description=Check when target text is identical to source text,default=true,group=general"`
	TargetSameAsSourceWithCodes   bool   `json:"target_same_as_source_with_codes,omitempty"     schema:"title=Include Codes in Comparison,description=Include inline codes when comparing source and target for identity,default=true,group=general"`
	TargetSameAsSourceWithNumbers bool   `json:"target_same_as_source_with_numbers,omitempty"   schema:"title=Include Number-Only Segments,description=Include number-only segments in same-as-source comparison,default=false,group=general"`
	CheckDoubleSpaces             bool   `json:"check_double_spaces,omitempty"               schema:"title=Check Double Spaces,description=Check for double spaces in target text,default=true,group=general"`
	CheckDoubledWord              bool   `json:"check_doubled_word,omitempty"                schema:"title=Warn on Doubled Words,description=Check for consecutive repeated words in target text,default=true,group=general"`
	DoubledWordExceptions         string `json:"doubled_word_exceptions,omitempty"           schema:"title=Doubled Word Exceptions,description=Semicolon-separated list of words allowed to repeat (e.g. sie;vous;nous),group=general"`
	CheckSpanConstraints          bool   `json:"check_span_constraints,omitempty"            schema:"title=Check Span Constraints,description=Check non-deletable and non-cloneable span constraint violations,default=true,group=general"`

	// --- Inline code checks ---
	CheckCodeDifference bool `json:"check_code_difference,omitempty" schema:"title=Check Code Differences,description=Verify that target segments have the same inline codes as source segments,default=true,group=inlineCodes"`
	StrictCodeOrder     bool `json:"strict_code_order,omitempty"     schema:"title=Enforce Strict Code Order,description=Flag differences when codes appear in a different order between source and target,group=inlineCodes"`

	// --- Pattern checks ---
	CheckPatterns bool           `json:"check_patterns,omitempty" schema:"title=Check Patterns,description=Verify that source patterns have expected corresponding content in the target,default=true,group=patterns"`
	Patterns      []CheckPattern `json:"patterns,omitempty"      schema:"-"`
	// CheckPlaceholders verifies interpolation placeholders the same way the
	// placeholder-check tool does, including reading an ICU plural or select as
	// the message it is, which no regex pattern can express. It is off by
	// default and switched on by the callers that gate on integrity, the way
	// Patterns is.
	CheckPlaceholders bool `json:"check_placeholders,omitempty" schema:"-"`

	// --- Character checks ---
	CheckCorruptedCharacters bool   `json:"check_corrupted_characters,omitempty" schema:"title=Check Corrupted Characters,description=Check for patterns indicating encoding corruption (mojibake, replacement chars, stray control chars),default=true,group=characters"`
	ForbiddenChars           string `json:"forbidden_chars,omitempty"           schema:"title=Forbidden Characters,description=Characters that must not appear in target text (e.g. {}[]),group=characters"`
	RequiredChars            string `json:"required_chars,omitempty"            schema:"title=Required Characters,description=Characters that must appear in target if present in source (e.g. punctuation),group=characters"`
	CheckCharset             bool   `json:"check_charset,omitempty"             schema:"title=Check Against Charset Encoding,description=Warn if a target character is not included in the specified character set encoding,group=characters"`
	Charset                  string `json:"charset,omitempty"                  schema:"title=Character Set Encoding,description=Name of the character set encoding to check against (e.g. ISO-8859-1),default=ISO-8859-1,group=characters"`

	// --- Consistency checks (cross-block, stateful within a run) ---
	CheckTargetInconsistency bool `json:"check_target_inconsistency,omitempty" schema:"title=Check Target Inconsistency,description=Flag when the same source text is translated differently across the run,group=consistency"`
	CheckSourceInconsistency bool `json:"check_source_inconsistency,omitempty" schema:"title=Check Source Inconsistency,description=Flag when different source texts share the same translation,group=consistency"`
	ConsistencyCaseSensitive bool `json:"consistency_case_sensitive,omitempty" schema:"title=Case-Sensitive Consistency,description=Whether consistency comparison is case-sensitive,default=true,group=consistency"`

	// --- Length checks ---
	CheckMaxCharLength         bool `json:"check_max_char_length,omitempty"       schema:"title=Check Maximum Length Ratio,description=Flag targets longer than a percentage of source character length,default=true,group=length"`
	MaxCharLengthBreak         int  `json:"max_char_length_break,omitempty"       schema:"title=Short/Long Threshold (Max),description=Character count above which text is considered long for the maximum length check,default=20,group=length"`
	MaxCharLengthAbove         int  `json:"max_char_length_above,omitempty"       schema:"title=Percentage for Long Text (Max),description=Maximum allowed percentage of source length for long text,default=200,group=length"`
	MaxCharLengthBelow         int  `json:"max_char_length_below,omitempty"       schema:"title=Percentage for Short Text (Max),description=Maximum allowed percentage of source length for short text,default=350,group=length"`
	CheckMinCharLength         bool `json:"check_min_char_length,omitempty"       schema:"title=Check Minimum Length Ratio,description=Flag targets shorter than a percentage of source character length,default=true,group=length"`
	MinCharLengthBreak         int  `json:"min_char_length_break,omitempty"       schema:"title=Short/Long Threshold (Min),description=Character count above which text is considered long for the minimum length check,default=20,group=length"`
	MinCharLengthAbove         int  `json:"min_char_length_above,omitempty"       schema:"title=Percentage for Long Text (Min),description=Minimum required percentage of source length for long text,default=45,group=length"`
	MinCharLengthBelow         int  `json:"min_char_length_below,omitempty"       schema:"title=Percentage for Short Text (Min),description=Minimum required percentage of source length for short text,default=30,group=length"`
	CheckAbsoluteMaxCharLength bool `json:"check_absolute_max_char_length,omitempty" schema:"title=Check Absolute Maximum Length,description=Flag target segments that exceed an absolute character count limit,group=length"`
	AbsoluteMaxCharLength      int  `json:"absolute_max_char_length,omitempty"      schema:"title=Absolute Maximum Characters,description=Maximum number of characters allowed in any target segment,default=255,group=length"`
	CheckMaxWords              bool `json:"check_max_words,omitempty"              schema:"title=Check Maximum Number of Words,description=Flag target segments that exceed an absolute limit on the number of words,group=length"`
	MaxWords                   int  `json:"max_words,omitempty"                   schema:"title=Maximum Words,description=Maximum number of words allowed in any target segment,default=0,group=length"`
}

// CheckPattern defines a source/target regex pattern pair for pattern-based checks.
// With Forbidden set, Source is instead a pattern that must NOT match the target
// text (Target is ignored). That is the forbidden-pattern rule family.
type CheckPattern struct {
	Enabled     bool   `json:"enabled"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	FromSource  bool   `json:"from_source"`
	Forbidden   bool   `json:"forbidden,omitempty"`
	Description string `json:"description"`
}

// ToolName returns the tool name this config applies to.
func (c *RuleCheckConfig) ToolName() string { return "qa" }

// Reset restores default values.
func (c *RuleCheckConfig) Reset() {
	c.TargetLocale = ""

	// General
	c.CheckLeadingWhitespace = true
	c.CheckTrailingWhitespace = true
	c.CheckEmptyTarget = true
	c.CheckEmptySource = true
	c.CheckTargetSameAsSource = true
	c.TargetSameAsSourceWithCodes = true
	c.TargetSameAsSourceWithNumbers = false
	c.CheckDoubleSpaces = true
	c.CheckDoubledWord = true
	c.DoubledWordExceptions = "sie;vous;nous"
	c.CheckSpanConstraints = true

	// Inline codes
	c.CheckCodeDifference = true
	c.StrictCodeOrder = false

	// Patterns
	c.CheckPatterns = true
	c.Patterns = nil

	// Characters
	c.CheckCorruptedCharacters = true
	c.ForbiddenChars = ""
	c.RequiredChars = ""
	c.CheckCharset = false
	c.Charset = "ISO-8859-1"

	// Consistency
	c.CheckTargetInconsistency = false
	c.CheckSourceInconsistency = false
	c.ConsistencyCaseSensitive = true

	// Length
	c.CheckMaxCharLength = true
	c.MaxCharLengthBreak = DefaultLengthBreak
	c.MaxCharLengthAbove = DefaultMaxPctLongText
	c.MaxCharLengthBelow = DefaultMaxPctShortText
	c.CheckMinCharLength = true
	c.MinCharLengthBreak = DefaultLengthBreak
	c.MinCharLengthAbove = DefaultMinPctLongText
	c.MinCharLengthBelow = DefaultMinPctShortText
	c.CheckAbsoluteMaxCharLength = false
	c.AbsoluteMaxCharLength = DefaultAbsoluteMaxChars
	c.CheckMaxWords = false
	c.MaxWords = 0
}

// Validate checks configuration validity.
func (c *RuleCheckConfig) Validate() error {
	if c.TargetLocale.IsEmpty() {
		return errors.New("qa: TargetLocale is required")
	}
	return c.validatePatterns()
}

// validatePatterns rejects check patterns whose regexes do not compile.
//
// This is the whole point of surfacing them: a pattern that fails to compile
// can never match, so a typo'd rule is indistinguishable from a rule that
// legitimately found nothing. The person who wrote it gets silence either way,
// and reads the silence as "my content is clean". Naming the bad expression at
// construction is the only moment the mistake is still attributable.
//
// Split out from Validate so the config factory can enforce it without also
// newly enforcing TargetLocale, which the factory legitimately leaves empty
// when it is building the tool for schema/listing purposes rather than a run.
func (c *RuleCheckConfig) validatePatterns() error {
	for i, p := range c.Patterns {
		if !p.Enabled {
			continue
		}
		label := strconv.Itoa(i)
		if p.Description != "" {
			label = fmt.Sprintf("%d (%s)", i, p.Description)
		}
		if p.Source == "" {
			return fmt.Errorf("qa: pattern %s has no source expression", label)
		}
		if _, err := regexp.Compile(p.Source); err != nil {
			return fmt.Errorf("qa: pattern %s source %q is not a valid regular expression: %w", label, p.Source, err)
		}
		if !p.Forbidden && p.Target != "" && p.Target != "<same>" {
			if _, err := regexp.Compile(p.Target); err != nil {
				return fmt.Errorf("qa: pattern %s target %q is not a valid regular expression: %w", label, p.Target, err)
			}
		}
	}
	return nil
}

// NewRuleCheckConfig creates a RuleCheckConfig with all standard checks enabled.
func NewRuleCheckConfig(targetLocale model.LocaleID) *RuleCheckConfig {
	cfg := &RuleCheckConfig{TargetLocale: targetLocale}
	cfg.Reset()
	cfg.TargetLocale = targetLocale
	return cfg
}

// NewRuleCheckFromConfig creates a qa tool from a config map.
//
// This is the path a recipe's `qa:` step config travels, so it is the one
// place a hand-written regex can arrive. It is therefore the one place a
// hand-written mistake can still be reported to the person who made it.
func NewRuleCheckFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	cfg := NewRuleCheckConfig(model.LocaleID(targetLang))
	if err := schema.ApplyConfig(config, cfg); err != nil {
		return nil, fmt.Errorf("qa config: %w", err)
	}
	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}
	if err := cfg.validatePatterns(); err != nil {
		return nil, fmt.Errorf("qa config: %w", err)
	}
	return NewRuleCheckTool(cfg), nil
}

// checkRouteHandler holds the config reference and provides methods for each check category.
type checkRouteHandler struct {
	tool *tool.BaseTool
	// patterns are the config's check patterns with their source/target regexes
	// compiled once at construction, instead of per block.
	patterns []compiledCheckPattern
	// Consistency state (used only when the consistency checks are enabled):
	// source key → the target keys seen for it, and the reverse. Keys are
	// consistencyKey renderings; each inner value is the readable text the
	// finding's message lists for that key.
	sourceToTargets map[string]map[string]string
	targetToSources map[string]map[string]string
}

// compiledCheckPattern is a CheckPattern with its regexes precompiled. tgtRe is nil
// for "same-match" patterns (empty or "<same>" target).
type compiledCheckPattern struct {
	pat   CheckPattern
	srcRe *regexp.Regexp
	tgtRe *regexp.Regexp
}

// compileCheckPatterns precompiles the enabled patterns, dropping any with an
// invalid (or missing) source regex or an invalid target regex, and keeps
// going past them. Forbidden patterns only need the source regex (matched
// against the target text).
//
// The skip is a backstop, not the report. Every configurable path reaches this
// function through NewRuleCheckFromConfig, which runs validatePatterns first and
// refuses to build the tool at all when a regex does not compile. A typo in a
// recipe therefore names itself instead of producing a rule that quietly never
// fires. What is left here catches an in-process caller that assembled a
// RuleCheckConfig in Go and skipped Validate; dropping the pattern keeps that
// caller running rather than panicking on its behalf.
func compileCheckPatterns(patterns []CheckPattern) []compiledCheckPattern {
	out := make([]compiledCheckPattern, 0, len(patterns))
	for _, p := range patterns {
		if !p.Enabled || p.Source == "" {
			continue
		}
		srcRe, err := regexp.Compile(p.Source)
		if err != nil {
			continue
		}
		cp := compiledCheckPattern{pat: p, srcRe: srcRe}
		if !p.Forbidden && p.Target != "" && p.Target != "<same>" {
			tgtRe, err := regexp.Compile(p.Target)
			if err != nil {
				continue
			}
			cp.tgtRe = tgtRe
		}
		out = append(out, cp)
	}
	return out
}

// checkTextIssues runs the content-*shape* checks: emptiness, whitespace at the
// boundaries, adjacency, repetition, same-as-source, corrupted characters.
//
// srcShape / tgtShape are check.HygieneText flattenings, where each inline-code
// run stands as one sentinel rune. Every predicate below asks where the content
// begins and ends, or what sits next to what. A plain SourceText/TargetText
// answers those wrongly because it drops inline code. `[ph][text " each"]` reads
// as leading whitespace and `[text "a "][ph][text " b"]` as a double space. A
// placeholder-only target reads as empty. sourceText / targetText stay available for
// the judgements that are genuinely about characters (see corruptionFindings,
// which must not see a sentinel).
func (h *checkRouteHandler) checkTextIssues(conf *RuleCheckConfig, v tool.BlockView, sourceText, targetText, srcShape, tgtShape string) []check.Finding {
	var findings []check.Finding

	// Check: empty target (target segments exist but text is empty).
	if conf.CheckEmptyTarget && tgtShape == "" && srcShape != "" {
		findings = append(findings, check.Finding{
			Category: "empty-target",
			Fails:    true,
			Message:  "Target is empty but source has content",
		})
	}

	// Check: empty source (non-empty target but empty source).
	if conf.CheckEmptySource && srcShape == "" && tgtShape != "" {
		findings = append(findings, check.Finding{
			Category: "empty-source",
			Message:  "Target is not empty but source is empty",
		})
	}

	// Check: leading whitespace mismatch.
	if conf.CheckLeadingWhitespace && tgtShape != "" {
		srcLeading := check.LeadingWhitespace(srcShape)
		tgtLeading := check.LeadingWhitespace(tgtShape)
		if srcLeading != tgtLeading {
			findings = append(findings, check.Finding{
				Category: "leading-whitespace",
				Message:  "Leading whitespace differs between source and target",
			})
		}
	}

	// Check: trailing whitespace mismatch.
	if conf.CheckTrailingWhitespace && tgtShape != "" {
		srcTrailing := check.TrailingWhitespace(srcShape)
		tgtTrailing := check.TrailingWhitespace(tgtShape)
		if srcTrailing != tgtTrailing {
			findings = append(findings, check.Finding{
				Category: "trailing-whitespace",
				Message:  "Trailing whitespace differs between source and target",
			})
		}
	}

	// Check: double spaces in target.
	if conf.CheckDoubleSpaces && check.DoubleSpaces(tgtShape) {
		findings = append(findings, check.Finding{
			Category: "double-spaces",
			Message:  "Target contains double spaces",
		})
	}

	// Check: doubled words in target.
	if conf.CheckDoubledWord && tgtShape != "" {
		if word := check.DoubledWord(tgtShape, conf.DoubledWordExceptions); word != "" {
			findings = append(findings, check.Finding{
				Category:     "doubled-word",
				Message:      fmt.Sprintf("Target contains doubled word: %q", word),
				OriginalText: word,
			})
		}
	}

	// Check: target same as source. The comparison is on the shapes, so a target
	// that merely moved a placeholder is not "identical"; the word/number
	// heuristics below stay on the plain text, which is what they are about.
	// Whether the *codes* count too is TargetSameAsSourceWithCodes: see
	// sameAsSource. A source with nothing to translate (see textOutsideCode and
	// textToTranslate) keeps its target as it is, so that target is not reported,
	// and neither is one that is only a number unless
	// TargetSameAsSourceWithNumbers asks for it.
	if conf.CheckTargetSameAsSource && keepsSourceText(conf, srcShape, tgtShape, v.SourceRuns(), v.TargetRuns(conf.TargetLocale)) {
		findings = append(findings, check.Finding{
			Category: TargetSameAsSourceCategory,
			Message:  "Target is identical to source",
		})
	}

	// Check: corrupted characters (mojibake, replacement chars, control chars).
	if conf.CheckCorruptedCharacters && targetText != "" {
		findings = append(findings, corruptionFindings(targetText)...)
	}

	return findings
}

// keepsSourceText reports whether a target is its source, in a text that has
// something to translate.
func keepsSourceText(conf *RuleCheckConfig, srcShape, tgtShape string, sourceRuns, targetRuns []model.Run) bool {
	if tgtShape == "" || srcShape == "" || !sameAsSource(conf, srcShape, tgtShape, sourceRuns, targetRuns) {
		return false
	}
	text := textToTranslate(textOutsideCode(sourceRuns))
	return containsWordChar(text) && (conf.TargetSameAsSourceWithNumbers || !isNumberOnly(text))
}

// TargetKeepsSource is the `target-same-as-source` rule with its default
// settings, for a caller that asks about one pair and runs no other check.
func TargetKeepsSource(source, target []model.Run) bool {
	return keepsSourceText(NewRuleCheckConfig(""), check.HygieneText(source), check.HygieneText(target), source, target)
}

// textOutsideCode is the text of runs with each code span as a space. A code
// span is a [model.TypeInlineCode] pair, as readers hold `server.url` in a table
// cell and a <code> element: its content is a command, a path or a name, which
// every language keeps as it is. Every other inline code is absent, as from
// [model.RunsText].
func textOutsideCode(runs []model.Run) string {
	view := model.NewHygieneView(runs)
	text := view.Text()
	var b strings.Builder
	for i, r := range text {
		code, ok := model.Run{}, false
		if r == model.ObjectReplacement {
			code, ok = view.Code(i)
		}
		switch {
		case !ok:
			b.WriteRune(r)
		case code.PcOpen != nil && code.PcOpen.Type == model.TypeInlineCode:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// textToTranslate is what text holds outside its code, its web and e-mail
// addresses and its interpolation tokens, each of which stands as a space here.
// Placeholder runs are already absent from text. What a format holds as plain
// text can still be nothing to translate: a value that is one Markdown code span
// ("`translated`" in a YAML reference), an address, or a message of ICU or printf
// arguments ("{value} {label}", "%s: %d") in a plain JSON catalog. Code spans are
// check.CodeSpans; tokens are check.InterpolationToken, the narrow reading
// placeholder parity uses, so a braced run of prose ("{draught, number}") stays.
func textToTranslate(text string) string {
	spans := check.CodeSpans(text)
	if len(spans) > 0 {
		var b strings.Builder
		at := 0
		for _, sp := range spans {
			if sp[0] < at {
				continue
			}
			b.WriteString(text[at:sp[0]])
			b.WriteByte(' ')
			at = sp[1]
		}
		b.WriteString(text[at:])
		text = b.String()
	}
	return check.InterpolationToken.ReplaceAllString(addressPattern.ReplaceAllString(text, " "), " ")
}

// addressPattern matches a web address written with its scheme or www, and an
// e-mail address. An address is printable ASCII without <, > and ", so it ends
// where a sentence in a script without spaces goes on.
var addressPattern = regexp.MustCompile(`\b(?i:https?://|mailto:|www\.)[!#-;=?-~]+|[\w.+-]+@[\w-]+(?:\.[\w-]+)+`)

// sameAsSource decides whether a target counts as identical to its source for
// the `target-same-as-source` rule, honouring TargetSameAsSourceWithCodes.
//
// The shapes settle the text and where the codes sit: they are check.HygieneText
// flattenings, so each inline code stands as one sentinel and a target that
// merely moved a placeholder is already not identical. That is Okapi's
// IGNORE_CODE comparison ("ignore difference in codes; markers are still
// considered"), and it is the `withCodes = false` reading.
//
// With TargetSameAsSourceWithCodes set (the default, and Okapi's), *which* codes
// they are counts too: the target must also carry exactly the source's inline
// codes, by model.DiffRunCodes, the predicate every stage that commits a
// machine-selected target keys off. This is Okapi's CODE_DATA_ONLY: text equal
// AND codes equal. A target with the source's words but a different placeholder
// is then not "identical to source". Swapping {name} for {count} is a change,
// and `missing-code` / `extra-code` report it. It is Okapi's
// target_same_as_source_with_codes.
func sameAsSource(conf *RuleCheckConfig, srcShape, tgtShape string, sourceRuns, targetRuns []model.Run) bool {
	if srcShape != tgtShape {
		return false
	}
	if !conf.TargetSameAsSourceWithCodes {
		return true
	}
	return model.DiffRunCodes(sourceRuns, targetRuns).Balanced()
}

// checkCharacterIssues runs the character rules ported from the retired
// chars-check fragment: forbidden characters, required characters, and
// charset-encodability.
func (h *checkRouteHandler) checkCharacterIssues(conf *RuleCheckConfig, sourceText, targetText string) []check.Finding {
	var findings []check.Finding

	// Check: forbidden characters in target.
	if conf.ForbiddenChars != "" {
		for _, ch := range conf.ForbiddenChars {
			if strings.ContainsRune(targetText, ch) {
				findings = append(findings, check.Finding{
					Category:     "forbidden-char",
					Fails:        true,
					Message:      fmt.Sprintf("Target contains forbidden character %q (U+%04X)", ch, ch),
					OriginalText: string(ch),
				})
			}
		}
	}

	// Check: required characters (characters present in source must also appear in target).
	if conf.RequiredChars != "" {
		for _, ch := range conf.RequiredChars {
			if strings.ContainsRune(sourceText, ch) && !strings.ContainsRune(targetText, ch) {
				findings = append(findings, check.Finding{
					Category:     "required-char-missing",
					Message:      fmt.Sprintf("Source contains %q (U+%04X) but target does not", ch, ch),
					OriginalText: string(ch),
				})
			}
		}
	}

	// Check: characters against charset encoding.
	if conf.CheckCharset && conf.Charset != "" {
		findings = append(findings, checkCharset(targetText, conf.Charset)...)
	}

	return findings
}

// checkConsistencyIssues runs the cross-block consistency checks ported from
// the retired inconsistency-check fragment. It records the source↔target
// mapping for every block it sees and flags the current block when the same
// source has been translated differently (target inconsistency) or different
// sources share the same translation (source inconsistency).
//
// Both sides are keyed by consistencyKey, which keeps the inline codes in the
// key. The plain text drops them, so "Hello {name}" and "Hello {count}" would
// share one source and a placeholder-only block would key as "", and either
// reports a translation that differs for a reason the text cannot show.
func (h *checkRouteHandler) checkConsistencyIssues(conf *RuleCheckConfig, sourceRuns, targetRuns []model.Run) []check.Finding {
	normSource, srcDisplay := consistencyKey(sourceRuns, conf.ConsistencyCaseSensitive)
	normTarget, tgtDisplay := consistencyKey(targetRuns, conf.ConsistencyCaseSensitive)

	// Record source -> target mapping.
	if h.sourceToTargets[normSource] == nil {
		h.sourceToTargets[normSource] = make(map[string]string)
	}
	h.sourceToTargets[normSource][normTarget] = tgtDisplay

	// Record target -> source mapping (only if needed).
	if conf.CheckSourceInconsistency {
		if h.targetToSources[normTarget] == nil {
			h.targetToSources[normTarget] = make(map[string]string)
		}
		h.targetToSources[normTarget][normSource] = srcDisplay
	}

	// Target inconsistency: same source, different targets.
	if conf.CheckTargetInconsistency && len(h.sourceToTargets[normSource]) > 1 {
		alternatives := alternativesExcluding(h.sourceToTargets[normSource], normTarget)
		return []check.Finding{{
			Category: "inconsistency",
			Fails:    true,
			Message:  "Source has more than one translation; also seen as: " + strings.Join(alternatives, ", "),
		}}
	}

	// Source inconsistency: different sources, same target.
	if conf.CheckSourceInconsistency && len(h.targetToSources[normTarget]) > 1 {
		alternatives := alternativesExcluding(h.targetToSources[normTarget], normSource)
		return []check.Finding{{
			Category: "inconsistency",
			Fails:    true,
			Message:  "Different sources share this translation; also from: " + strings.Join(alternatives, ", "),
		}}
	}

	return nil
}

// consistencyKey renders a Run sequence for the consistency maps and returns
// the key beside the readable text a finding lists for it.
//
// The walk is the hygiene flattening (model.NewHygieneView), the same one the
// shape rules read, so a code occupies a position and a placeholder-only block
// is not "". In the key each sentinel is replaced by the code's
// model.RunCodeSignature, the identity every placeholder check compares, so a
// block that differs from another only in which code it carries is a different
// source. A collapsed model.TypeInlineCode span keeps the text between its
// halves. The sentinel rune fences the signature on both sides, so no text
// can spell one.
//
// With caseSensitive clear, the text is lowercased and the codes are not:
// `{Name}` and `{name}` are two placeholders.
//
// The readable text draws each code as its original data (`{name}`, `<b>`),
// or as `{id}` when a reader minted none.
func consistencyKey(runs []model.Run, caseSensitive bool) (key, display string) {
	view := model.NewHygieneView(runs)
	text := view.Text()
	realText := model.RunsText(runs)

	var keyBuf, displayBuf strings.Builder
	segment := func(s string) {
		if !caseSensitive {
			s = strings.ToLower(s)
		}
		keyBuf.WriteString(s)
	}

	start := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r != model.ObjectReplacement {
			i += size
			continue
		}
		code, ok := view.Code(i)
		if !ok {
			// A literal U+FFFC in the text, not a sentinel: it is content.
			i += size
			continue
		}
		segment(text[start:i])
		displayBuf.WriteString(text[start:i])

		// A collapsed code span stands for its contents too: RealOffset maps
		// the sentinel's edges onto the RunsText bytes it covers.
		inner := realText[view.RealOffset(i):view.RealOffset(i+size)]

		sig, _ := model.RunCodeSignature(code)
		keyBuf.WriteRune(model.ObjectReplacement)
		keyBuf.WriteString(sig)
		keyBuf.WriteString(inner)
		keyBuf.WriteRune(model.ObjectReplacement)

		displayBuf.WriteString(codeDisplay(code))
		displayBuf.WriteString(inner)
		if inner != "" || code.PcOpen != nil && code.PcOpen.Type == model.TypeInlineCode {
			displayBuf.WriteString(closingDisplay(runs, code))
		}

		i += size
		start = i
	}
	segment(text[start:])
	displayBuf.WriteString(text[start:])

	return strings.TrimSpace(keyBuf.String()), strings.TrimSpace(displayBuf.String())
}

// codeDisplay is the readable form of one inline-code run: its original data
// when the reader kept it, else the structural form model.RunsStructuralText
// uses.
func codeDisplay(r model.Run) string {
	switch {
	case r.Ph != nil:
		if r.Ph.Data != "" {
			return r.Ph.Data
		}
		if r.Ph.Equiv != "" {
			return "{" + r.Ph.Equiv + "}"
		}
		return "{" + r.Ph.ID + "/}"
	case r.PcOpen != nil:
		if r.PcOpen.Data != "" {
			return r.PcOpen.Data
		}
		return "{" + r.PcOpen.ID + "}"
	case r.PcClose != nil:
		if r.PcClose.Data != "" {
			return r.PcClose.Data
		}
		return "{/" + r.PcClose.ID + "}"
	case r.Sub != nil:
		return "[" + r.Sub.ID + "]"
	}
	return ""
}

// closingDisplay is the readable form of the closing half paired with the
// opening half open, found by ID in runs, or "" when open is not an opening
// half or its pair is absent.
func closingDisplay(runs []model.Run, open model.Run) string {
	if open.PcOpen == nil {
		return ""
	}
	for _, r := range runs {
		if r.PcClose != nil && r.PcClose.ID == open.PcOpen.ID {
			return codeDisplay(r)
		}
	}
	return ""
}

// alternativesExcluding returns the readable text of every entry in the set
// except the excluded key, in sorted order so the message is stable.
func alternativesExcluding(set map[string]string, exclude string) []string {
	result := make([]string, 0, len(set))
	for k, display := range set {
		if k != exclude {
			result = append(result, display)
		}
	}
	sort.Strings(result)
	return result
}

// checkLengthIssues runs length-related checks: max ratio, min ratio, absolute max.
func (h *checkRouteHandler) checkLengthIssues(conf *RuleCheckConfig, sourceText, targetText string) []check.Finding {
	var findings []check.Finding

	// Check: maximum character length ratio.
	if conf.CheckMaxCharLength && targetText != "" && sourceText != "" {
		srcLen := len([]rune(sourceText))
		tgtLen := len([]rune(targetText))
		if srcLen > 0 {
			pct := (tgtLen * 100) / srcLen
			maxPct := conf.MaxCharLengthBelow
			if srcLen > conf.MaxCharLengthBreak {
				maxPct = conf.MaxCharLengthAbove
			}
			if pct > maxPct {
				findings = append(findings, check.Finding{
					Category: "max-length",
					Message:  fmt.Sprintf("Target is %d%% of source length (max allowed: %d%%)", pct, maxPct),
				})
			}
		}
	}

	// Check: minimum character length ratio.
	if conf.CheckMinCharLength && targetText != "" && sourceText != "" {
		srcLen := len([]rune(sourceText))
		tgtLen := len([]rune(targetText))
		if srcLen > 0 {
			pct := (tgtLen * 100) / srcLen
			minPct := conf.MinCharLengthBelow
			if srcLen > conf.MinCharLengthBreak {
				minPct = conf.MinCharLengthAbove
			}
			if pct < minPct {
				findings = append(findings, check.Finding{
					Category: "min-length",
					Message:  fmt.Sprintf("Target is %d%% of source length (min required: %d%%)", pct, minPct),
				})
			}
		}
	}

	// Check: absolute maximum character length.
	if conf.CheckAbsoluteMaxCharLength && targetText != "" {
		tgtLen := len([]rune(targetText))
		if tgtLen > conf.AbsoluteMaxCharLength {
			findings = append(findings, check.Finding{
				Category: "absolute-max-length",
				Message:  fmt.Sprintf("Target has %d characters (max allowed: %d)", tgtLen, conf.AbsoluteMaxCharLength),
			})
		}
	}

	// Check: absolute maximum word count.
	if conf.CheckMaxWords && conf.MaxWords > 0 && targetText != "" {
		wordCount := model.CountWords(targetText)
		if wordCount > conf.MaxWords {
			findings = append(findings, check.Finding{
				Category: "max-words",
				Message:  fmt.Sprintf("Target has %d words (max allowed: %d)", wordCount, conf.MaxWords),
			})
		}
	}

	return findings
}

// checkPatternAndCodeIssues runs pattern verification and inline code/span constraint checks.
func (h *checkRouteHandler) checkPatternAndCodeIssues(conf *RuleCheckConfig, v tool.BlockView, sourceText, targetText string) []check.Finding {
	var findings []check.Finding

	// Check: pattern verification.
	if conf.CheckPatterns && len(h.patterns) > 0 {
		findings = append(findings, h.checkPatterns(sourceText, targetText)...)
	}

	// Check: placeholder integrity, and the text the source keeps as written.
	if conf.CheckPlaceholders {
		findings = append(findings, placeholderFindings(conf.TargetLocale, sourceText, targetText)...)
		if v.HasTarget(conf.TargetLocale) {
			findings = append(findings, protectedTextFindings(conf.TargetLocale, v.SourceRuns(), v.TargetRuns(conf.TargetLocale))...)
		}
	}

	// Check: inline code differences.
	if conf.CheckCodeDifference {
		sourceRuns := v.SourceRuns()
		if runsHaveInline(sourceRuns) && v.HasTarget(conf.TargetLocale) {
			targetRuns := v.TargetRuns(conf.TargetLocale)
			findings = append(findings, checkCodeDifferencesRuns(conf.TargetLocale, sourceRuns, targetRuns, conf.StrictCodeOrder)...)
		}
	}

	// Check: run constraint violations.
	if conf.CheckSpanConstraints {
		sourceRuns := v.SourceRuns()
		if runsHaveInline(sourceRuns) && v.HasTarget(conf.TargetLocale) {
			targetRuns := v.TargetRuns(conf.TargetLocale)
			findings = append(findings, checkRunConstraints(sourceRuns, targetRuns)...)
		}
	}

	return findings
}

// protectedTextFindings reports each stretch of text the source marks
// do-not-translate (the inside of a code span, a task checkbox) that the
// target does not hold as written (model.MissingProtectedText). A command or a
// file name a translation rewrote is wrong in every language, so the finding
// fails, and the loop treats such a model draft as owing a new one.
func protectedTextFindings(locale model.LocaleID, sourceRuns, targetRuns []model.Run) []check.Finding {
	var findings []check.Finding
	for _, s := range model.MissingProtectedText(sourceRuns, targetRuns) {
		findings = append(findings, check.Finding{
			Category:     ProtectedTextCategory,
			Fails:        true,
			Message:      fmt.Sprintf("The %s target does not keep %q as the source writes it", locale, s),
			Suggestion:   fmt.Sprintf("Keep %q unchanged in the target", s),
			OriginalText: s,
		})
	}
	return findings
}

// ProtectedTextCategory is the category of a finding that a target changed
// text its source keeps as written (protectedTextFindings).
const ProtectedTextCategory = "protected-text"

// NewRuleCheckTool creates the rule-based check tool.
// It examines source and target text for common translation quality issues
// and records them as core/check.Finding under the unified quality.findings
// annotation (check.Annotate), where they accumulate alongside any other
// checker's findings on the same block.
func NewRuleCheckTool(cfg *RuleCheckConfig) *tool.BaseTool {
	t := &tool.BaseTool{
		ToolName:        "qa",
		ToolDescription: "Performs rule-based quality checks on translations",
		Cfg:             cfg,
	}
	h := &checkRouteHandler{
		tool:            t,
		patterns:        compileCheckPatterns(cfg.Patterns),
		sourceToTargets: make(map[string]map[string]string),
		targetToSources: make(map[string]map[string]string),
	}

	t.Annotate = func(v tool.BlockView) error {
		if !v.Translatable() {
			return nil
		}

		conf := t.Cfg.(*RuleCheckConfig)

		sourceText := v.SourceText()
		// The shape flattening keeps inline code visible as a sentinel; every
		// boundary/adjacency/emptiness predicate reads it instead of the plain
		// text (check.HygieneText).
		srcShape := check.HygieneText(v.SourceRuns())

		// If there is no target, check if empty target is an issue.
		if !v.HasTarget(conf.TargetLocale) {
			if conf.CheckEmptyTarget && srcShape != "" {
				check.Annotate(v, "qa", []check.Finding{{
					Category: "empty-target",
					Fails:    true,
					Message:  "Target is empty but source has content",
				}})
			}
			return nil
		}

		targetText := v.TargetText(conf.TargetLocale)
		tgtShape := check.HygieneText(v.TargetRuns(conf.TargetLocale))

		var findings []check.Finding
		findings = append(findings, h.checkTextIssues(conf, v, sourceText, targetText, srcShape, tgtShape)...)
		findings = append(findings, h.checkCharacterIssues(conf, sourceText, targetText)...)
		findings = append(findings, h.checkLengthIssues(conf, sourceText, targetText)...)
		findings = append(findings, h.checkPatternAndCodeIssues(conf, v, sourceText, targetText)...)
		if conf.CheckTargetInconsistency || conf.CheckSourceInconsistency {
			findings = append(findings, h.checkConsistencyIssues(conf, v.SourceRuns(), v.TargetRuns(conf.TargetLocale))...)
		}

		check.Annotate(v, "qa", findings)

		return nil
	}
	return t
}

// runFingerprint returns a string key for matching runs: "type|kind".
// Kind is one of ph / pcOpen / pcClose / sub, mirroring the old
// Span fingerprint ("type|SpanType") shape.
func runFingerprint(r model.Run) (key string, ok bool) {
	switch {
	case r.Ph != nil:
		return r.Ph.Type + "|ph", true
	case r.PcOpen != nil:
		return r.PcOpen.Type + "|pcOpen", true
	case r.PcClose != nil:
		return r.PcClose.Type + "|pcClose", true
	case r.Sub != nil:
		return "sub|sub", true
	}
	return "", false
}

// runConstraints returns (deletable, cloneable) for a run, reading
// the per-run RunConstraints when present and falling back to
// "inline codes mirror source structure" defaults otherwise. For
// PcClose runs, which don't carry their own Constraints per RFC
// 0001, we look up the matching PcOpen in the reference run list
// so the closing half inherits the opening half's constraints.
func runConstraints(r model.Run, reference []model.Run) (deletable, cloneable bool) {
	var c *model.RunConstraints
	switch {
	case r.Ph != nil:
		c = r.Ph.Constraints
	case r.PcOpen != nil:
		c = r.PcOpen.Constraints
	case r.PcClose != nil:
		// Find the matching PcOpen by ID in the same runs scope so
		// the pair shares constraint metadata.
		if paired := findPcOpen(reference, r.PcClose.ID); paired != nil {
			c = paired.Constraints
		}
	}
	if c == nil {
		return false, false
	}
	return c.Deletable, c.Cloneable
}

// findPcOpen walks `runs` looking for a PcOpen with the given id.
// Recurses into plural / select forms so the search respects the
// same scope rules as the rest of the checks.
func findPcOpen(runs []model.Run, id string) *model.PcOpenRun {
	for _, r := range runs {
		if r.PcOpen != nil && r.PcOpen.ID == id {
			return r.PcOpen
		}
		if r.Plural != nil {
			for _, form := range r.Plural.Forms {
				if p := findPcOpen(form, id); p != nil {
					return p
				}
			}
		}
		if r.Select != nil {
			for _, form := range r.Select.Cases {
				if p := findPcOpen(form, id); p != nil {
					return p
				}
			}
		}
	}
	return nil
}

// checkRunConstraints compares source and target inline-code counts
// by (type, kind) fingerprint and reports violations where a
// non-deletable code is missing from the target or a non-cloneable
// code is duplicated. Direct Run-native port of check_span_constraints.
func checkRunConstraints(source, target []model.Run) []check.Finding {
	sourceCounts, sourceRuns := inlineCodeFingerprints(source)
	targetCounts, _ := inlineCodeFingerprints(target)

	var findings []check.Finding

	// Non-deletable missing from target.
	for key, srcCount := range sourceCounts {
		tgtCount := targetCounts[key]
		if tgtCount >= srcCount {
			continue
		}
		r := sourceRuns[key]
		deletable, _ := runConstraints(r, source)
		if deletable {
			continue
		}
		kind, typ := splitFingerprint(key)
		missing := srcCount - tgtCount
		findings = append(findings, check.Finding{
			Category: "non-deletable-span-missing",
			Fails:    true,
			Message:  fmt.Sprintf("Non-deletable %s span %q is missing from target (%d missing)", kind, typ, missing),
		})
	}

	// Non-cloneable duplicated in target.
	for key, tgtCount := range targetCounts {
		srcCount := sourceCounts[key]
		if tgtCount <= srcCount {
			continue
		}
		r, ok := sourceRuns[key]
		if !ok {
			continue
		}
		_, cloneable := runConstraints(r, source)
		if cloneable {
			continue
		}
		kind, typ := splitFingerprint(key)
		extra := tgtCount - srcCount
		findings = append(findings, check.Finding{
			Category: "non-cloneable-span-duplicated",
			Fails:    true,
			Message:  fmt.Sprintf("Non-cloneable %s span %q was duplicated in target (%d extra)", kind, typ, extra),
		})
	}

	return findings
}

// inlineCodeFingerprints counts inline-code runs by fingerprint and
// also returns the exemplar run for each fingerprint (used to look
// up constraints).
//
// The forms of a plural or select are alternatives: a reader sees one of
// them, so a code that every form carries appears once. Each plural or
// select contributes, per fingerprint, the largest count any one of its
// forms holds, and a plural target built from a flat source that names
// {count} in every form carries {count} once, as the source does.
func inlineCodeFingerprints(runs []model.Run) (map[string]int, map[string]model.Run) {
	exemplars := make(map[string]model.Run)
	var count func(rs []model.Run) map[string]int
	branches := func(forms [][]model.Run, into map[string]int) {
		most := make(map[string]int)
		for _, form := range forms {
			for key, n := range count(form) {
				most[key] = max(most[key], n)
			}
		}
		for key, n := range most {
			into[key] += n
		}
	}
	count = func(rs []model.Run) map[string]int {
		counts := make(map[string]int)
		for _, r := range rs {
			if key, ok := runFingerprint(r); ok {
				counts[key]++
				if _, seen := exemplars[key]; !seen {
					exemplars[key] = r
				}
			}
			if r.Plural != nil {
				forms := make([][]model.Run, 0, len(r.Plural.Forms))
				for _, form := range r.Plural.Forms {
					forms = append(forms, form)
				}
				branches(forms, counts)
			}
			if r.Select != nil {
				cases := make([][]model.Run, 0, len(r.Select.Cases))
				for _, form := range r.Select.Cases {
					cases = append(cases, form)
				}
				branches(cases, counts)
			}
		}
		return counts
	}
	return count(runs), exemplars
}

// splitFingerprint decomposes "type|kind" into its two halves. Used
// by the finding message formatters.
func splitFingerprint(key string) (kind, typ string) {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == '|' {
			return mapKindToSpanName(key[i+1:]), key[:i]
		}
	}
	return "", key
}

// mapKindToSpanName renders a Run kind as the human-friendly SpanType
// name the check messages carry ("Opening" / "Closing" / "Placeholder").
func mapKindToSpanName(kind string) string {
	switch kind {
	case "pcOpen":
		return "Opening"
	case "pcClose":
		return "Closing"
	case "ph":
		return "Placeholder"
	case "sub":
		return "Sub"
	}
	return kind
}

// containsWordChar returns true if s contains at least one Unicode letter or digit.
func containsWordChar(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// isNumberOnly returns true if s contains only digits, whitespace, and punctuation (no letters).
func isNumberOnly(s string) bool {
	hasDigit := false
	for _, r := range s {
		if unicode.IsDigit(r) {
			hasDigit = true
		} else if unicode.IsLetter(r) {
			return false
		}
	}
	return hasDigit
}

// mojibakePatterns are common sequences that indicate UTF-8 decoded as Latin-1.
var mojibakePatterns = []string{
	"\u00c3\u00a4", // Ã¤ (ä mojibake)
	"\u00c3\u00b6", // Ã¶ (ö mojibake)
	"\u00c3\u00bc", // Ã¼ (ü mojibake)
	"\u00c3\u00a9", // Ã© (é mojibake)
	"\u00c3\u00a8", // Ã¨ (è mojibake)
	"\u00c3\u00ab", // Ã« (ë mojibake)
	"\u00c3\u00af", // Ã¯ (ï mojibake)
	"\u00c3\u00b1", // Ã± (ñ mojibake)
	"\u00c3\u0089", // Ã‰ (É mojibake)
	"\u00c3\u0096", // Ã– (Ö mojibake)
	"\u00c3\u009c", // Ãœ (Ü mojibake)
}

// corruptionFindings detects common text corruption patterns: UTF-8 mojibake,
// the Unicode replacement character, and stray control characters. Ported from
// the retired chars-check fragment.
func corruptionFindings(text string) []check.Finding {
	var findings []check.Finding

	// Check for mojibake patterns.
	for _, pattern := range mojibakePatterns {
		if strings.Contains(text, pattern) {
			findings = append(findings, check.Finding{
				Category:     "mojibake",
				Fails:        true,
				Message:      fmt.Sprintf("Possible mojibake detected: %q (UTF-8 decoded as Latin-1)", pattern),
				OriginalText: pattern,
			})
			break // Report mojibake once, not per pattern.
		}
	}

	// Check for Unicode replacement character U+FFFD.
	if strings.ContainsRune(text, unicode.ReplacementChar) {
		findings = append(findings, check.Finding{
			Category: "replacement-char",
			Fails:    true,
			Message:  "Target contains Unicode replacement character U+FFFD",
		})
	}

	// Check for control characters (U+0000-U+001F except \t, \n, \r).
	for _, r := range text {
		if r <= 0x1F && r != '\t' && r != '\n' && r != '\r' {
			findings = append(findings, check.Finding{
				Category: "control-char",
				Fails:    true,
				Message:  fmt.Sprintf("Target contains control character U+%04X", r),
			})
			break // Report once.
		}
	}

	return findings
}

// check_charset verifies that all characters in text can be encoded in the named charset.
func checkCharset(text, charsetName string) []check.Finding {
	enc, err := ianaindex.IANA.Encoding(charsetName)
	if err != nil || enc == nil {
		return []check.Finding{{
			Category: "charset-lookup-error",
			Message:  fmt.Sprintf("Unknown character set encoding %q", charsetName),
		}}
	}
	encoder := enc.NewEncoder()
	for _, r := range text {
		_, err := encoder.Bytes([]byte(string(r)))
		if err != nil {
			return []check.Finding{{
				Category:     "charset-violation",
				Message:      fmt.Sprintf("Character %q (U+%04X) cannot be encoded in %s", r, r, charsetName),
				OriginalText: string(r),
			}}
		}
	}
	return nil
}

// check_patterns verifies source/target pattern pairs using precompiled regexes.
func (h *checkRouteHandler) checkPatterns(sourceText, targetText string) []check.Finding {
	var findings []check.Finding
	for _, cp := range h.patterns {
		p := cp.pat

		// Forbidden patterns check the target directly: the pattern must not
		// appear there at all (ported from pattern-check's MustNotMatch rules).
		if p.Forbidden {
			if m := cp.srcRe.FindString(targetText); m != "" {
				desc := p.Description
				if desc == "" {
					desc = fmt.Sprintf("Forbidden pattern %q found in target", p.Source)
				}
				findings = append(findings, check.Finding{
					Category:     "forbidden-pattern",
					Fails:        true,
					Message:      desc,
					OriginalText: m,
				})
			}
			continue
		}

		matches := cp.srcRe.FindAllString(sourceText, -1)
		if len(matches) == 0 {
			continue
		}

		// Check that target matches the target pattern.
		if cp.tgtRe == nil {
			// Target should contain the same matches.
			for _, m := range matches {
				if !strings.Contains(targetText, m) {
					desc := p.Description
					if desc == "" {
						desc = fmt.Sprintf("Pattern %q found in source but not in target", m)
					}
					findings = append(findings, check.Finding{
						Category:     "pattern-mismatch",
						Message:      desc,
						OriginalText: m,
					})
				}
			}
		} else {
			tgtMatches := cp.tgtRe.FindAllString(targetText, -1)
			if len(tgtMatches) != len(matches) {
				desc := p.Description
				if desc == "" {
					desc = fmt.Sprintf("Pattern count mismatch: %d in source, %d in target", len(matches), len(tgtMatches))
				}
				findings = append(findings, check.Finding{
					Category: "pattern-mismatch",
					Message:  desc,
				})
			}
		}
	}
	return findings
}

// checkCodeDifferencesRuns compares the inline codes of a target in locale with
// its source's by type.
//
// A message with plural forms is held form by form, because a language writes
// the forms it has: Japanese writes other alone, and Russian four. The target's
// other form carries the codes of the source's other form. Every further form
// carries, of each type, as many codes as one of the source's forms or a number
// between them, so "One file" beside "{count} files" leaves a translation free
// to name the count for one. A form that stands for one number alone in the
// target's language may leave that number out, and carries every other code
// (model.OneNumberForm). The cases of a select are compared by name.
func checkCodeDifferencesRuns(locale model.LocaleID, source, target []model.Run, strictOrder bool) []check.Finding {
	sourceForms, sourceCases := codeBranches(source)
	targetForms, targetCases := codeBranches(target)
	pivots := pluralPivots(source, target)

	var findings []check.Finding
	reported := map[string]bool{}
	report := func(category, typ, format string, inSource, inTarget int) {
		if reported[category+typ] {
			return
		}
		reported[category+typ] = true
		findings = append(findings, check.Finding{
			Category: category,
			Message:  fmt.Sprintf(format, typ, inSource, inTarget),
		})
	}
	reordered := false
	for _, name := range union(sourceCases, targetCases) {
		for _, form := range targetForms {
			targetCodes := inlineCodes(target, form, name, pivots)
			sourceCodes := inlineCodes(source, form, name, pivots)
			var free []string
			if model.OneNumberForm(string(locale), form) {
				free = pivotsWriting(target, form)
			}
			// The fewest and the most codes of each type one form of the
			// source holds. The target's other form answers to the source's.
			against := sourceForms
			if form == model.PluralOther {
				against = sourceForms[:1]
			}
			var fewest, most map[string]int
			for _, sourceForm := range against {
				codes := inlineCodes(source, sourceForm, name, pivots)
				counts, owed := countCodes(codes, nil), codesOwed(codes, targetCodes, free)
				if fewest == nil {
					fewest, most = owed, counts
					continue
				}
				for typ, n := range fewest {
					fewest[typ] = min(n, owed[typ])
				}
				for typ, n := range counts {
					most[typ] = max(most[typ], n)
				}
			}
			targetCounts := countCodes(targetCodes, nil)
			for _, typ := range slices.Sorted(maps.Keys(fewest)) {
				if n := targetCounts[typ]; n < fewest[typ] {
					report("missing-code", typ, "Inline code %q missing from target (%d in source, %d in target)", fewest[typ], n)
				}
			}
			for _, typ := range slices.Sorted(maps.Keys(targetCounts)) {
				if n := targetCounts[typ]; n > most[typ] {
					report("extra-code", typ, "Extra inline code %q in target (%d in source, %d in target)", most[typ], n)
				}
			}
			if len(sourceCodes) == len(targetCodes) && !slices.EqualFunc(sourceCodes, targetCodes, func(a, b inlineCode) bool { return a.typ == b.typ }) {
				reordered = true
			}
		}
	}

	if strictOrder && len(findings) == 0 && reordered {
		findings = append(findings, check.Finding{
			Category: "code-order",
			Message:  "Inline code order differs between source and target",
		})
	}
	return findings
}

// inlineCode is one inline code a reader meets: its type, and the pivot of the
// plural whose number it writes, empty for any other code.
type inlineCode struct {
	typ   string
	pivot string
}

// countCodes counts codes by type: all of them, or only those writing the
// number of a plural on one of pivots.
func countCodes(codes []inlineCode, pivots []string) map[string]int {
	out := map[string]int{}
	for _, c := range codes {
		if pivots == nil || slices.Contains(pivots, c.pivot) {
			out[c.typ]++
		}
	}
	return out
}

// codesOwed counts by type the codes a target owes a form of its source: all of
// them but the numbers of the plurals on the pivots in free that the target
// leaves out.
func codesOwed(source, target []inlineCode, free []string) map[string]int {
	owed := countCodes(source, nil)
	if len(free) == 0 {
		return owed
	}
	written := countCodes(target, free)
	for typ, n := range countCodes(source, free) {
		owed[typ] -= max(0, n-written[typ])
	}
	return owed
}

// codeBranches returns the plural forms and the select cases runs write, at any
// depth, each with other first. A message without them has other alone.
func codeBranches(runs []model.Run) (forms []model.PluralForm, cases []string) {
	formSet, caseSet := map[model.PluralForm]bool{}, map[string]bool{}
	var walk func(rs []model.Run)
	walk = func(rs []model.Run) {
		for _, r := range rs {
			if r.Plural != nil {
				for form, branch := range r.Plural.Forms {
					formSet[form] = true
					walk(branch)
				}
			}
			if r.Select != nil {
				for name, branch := range r.Select.Cases {
					caseSet[name] = true
					walk(branch)
				}
			}
		}
	}
	walk(runs)
	delete(formSet, model.PluralOther)
	delete(caseSet, selectOther)
	forms = append([]model.PluralForm{model.PluralOther}, slices.Sorted(maps.Keys(formSet))...)
	cases = append([]string{selectOther}, slices.Sorted(maps.Keys(caseSet))...)
	return forms, cases
}

// selectOther is the case a select falls back to.
const selectOther = "other"

// union is a, then what b holds beside it.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// inlineCodes returns the inline codes a reader meets, in order, when every
// plural in runs shows form and every select the case name. A plural without the
// form, and a select without the case, shows its other. pivots are the plurals
// of the message, by which a code that writes one's number is known.
func inlineCodes(runs []model.Run, form model.PluralForm, name string, pivots []string) []inlineCode {
	var codes []inlineCode
	var walk func(rs []model.Run, inside string)
	walk = func(rs []model.Run, inside string) {
		for _, r := range rs {
			switch {
			case r.Ph != nil:
				codes = append(codes, inlineCode{typ: r.Ph.Type, pivot: numberOf(r.Ph, inside, pivots)})
			case r.PcOpen != nil:
				codes = append(codes, inlineCode{typ: r.PcOpen.Type})
			case r.PcClose != nil:
				codes = append(codes, inlineCode{typ: r.PcClose.Type})
			case r.Sub != nil:
				codes = append(codes, inlineCode{typ: "sub"})
			case r.Plural != nil:
				branch, ok := r.Plural.Forms[form]
				if !ok {
					branch = r.Plural.Forms[model.PluralOther]
				}
				walk(branch, r.Plural.Pivot)
			case r.Select != nil:
				branch, ok := r.Select.Cases[name]
				if !ok {
					branch = r.Select.Cases[selectOther]
				}
				walk(branch, inside)
			}
		}
	}
	walk(runs, "")
	return codes
}

// numberOf returns the pivot of the plural whose number ph writes, or empty for
// a code that writes something else. ICU's # writes the number of the plural it
// stands in, inside, and any other placeholder the number of the plural on the
// argument it names. A plural that names no pivot is one whose number cannot be
// told from its other codes.
func numberOf(ph *model.PlaceholderRun, inside string, pivots []string) string {
	if ph.Data == "#" {
		return inside
	}
	for _, s := range []string{ph.Equiv, ph.Data} {
		if slices.Contains(pivots, s) {
			return s
		}
		nodes, err := icu.Parse(s)
		if err == nil && len(nodes) == 1 && !nodes[0].Type.Picker() && slices.Contains(pivots, nodes[0].ArgName) {
			return nodes[0].ArgName
		}
	}
	return ""
}

// pluralPivots returns the argument each plural in messages chooses its form
// by, at any depth, once each.
func pluralPivots(messages ...[]model.Run) []string {
	var out []string
	for _, runs := range messages {
		walkPlurals(runs, func(p *model.PluralRun) {
			if p.Pivot != "" && !slices.Contains(out, p.Pivot) {
				out = append(out, p.Pivot)
			}
		})
	}
	return out
}

// pivotsWriting returns the pivots of the plurals in runs that write form.
func pivotsWriting(runs []model.Run, form model.PluralForm) []string {
	var out []string
	walkPlurals(runs, func(p *model.PluralRun) {
		if _, ok := p.Forms[form]; ok && p.Pivot != "" && !slices.Contains(out, p.Pivot) {
			out = append(out, p.Pivot)
		}
	})
	return out
}

// walkPlurals calls visit for each plural in runs, at any depth.
func walkPlurals(runs []model.Run, visit func(*model.PluralRun)) {
	for _, r := range runs {
		if r.Plural != nil {
			visit(r.Plural)
			for _, branch := range r.Plural.Forms {
				walkPlurals(branch, visit)
			}
		}
		if r.Select != nil {
			for _, branch := range r.Select.Cases {
				walkPlurals(branch, visit)
			}
		}
	}
}

// RuleCheckCanaries is the known-bad input the rule checker must flag under
// cfg: a dropped placeholder when placeholders are checked, else a doubled word
// or a double space in the target. With none of those checks on, uncheckable
// says so.
func RuleCheckCanaries(cfg *RuleCheckConfig) ([]check.Canary, string) {
	canary := func(name, source, target string) []check.Canary {
		b := check.CanaryBlock(source)
		b.SetTargetText(cfg.TargetLocale, target)
		return []check.Canary{{Name: name, Block: b}}
	}
	switch {
	case cfg.CheckPlaceholders:
		return canary("dropped placeholder", "Hello {name}", "Hello"), ""
	case cfg.CheckDoubledWord:
		return canary("doubled word in the target", "A canary", "A canary canary"), ""
	case cfg.CheckDoubleSpaces:
		return canary("double space in the target", "A canary", "A  canary"), ""
	}
	return nil, "no configured rule can be broken by a known-bad target"
}
