package redaction

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/neokapi/neokapi/core/model"
)

// Rule declares one sensitive-content matcher. Exactly one of Term or
// Pattern must be set.
//
// Term names a text, and matches it as a reader sees it: over a line break or
// with a no-break space, with a soft hyphen or another character that shows
// nothing inside, and with a letter written as one character or as two. Pattern
// is a regular expression (RE2 syntax) and means what it says. It also matches
// the text without the characters that show nothing.
type Rule struct {
	Term     string   `yaml:"term,omitempty" json:"term,omitempty"`
	Pattern  string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	Category string   `yaml:"category" json:"category"`
	Flags    []string `yaml:"flags,omitempty" json:"flags,omitempty"`
}

// Supported rule flags.
const (
	FlagIgnoreCase = "ignorecase"
	FlagWholeWord  = "wholeword" // only meaningful for Term rules
)

type compiledRule struct {
	category string
	// term is what a Term rule looks for.
	term wording
	// pattern is the expression of a Pattern rule, and shown the same with each
	// letter as one character. Both are nil for a Term rule.
	pattern, shown *regexp.Regexp
}

// RuleDetector matches declared literal terms and regular expressions. It is
// offline and deterministic. It is the default detector, and the only one that
// preserves the locality guarantee without qualification.
type RuleDetector struct {
	rules []compiledRule
}

// NewRuleDetector compiles a rule set into a detector. Rules with an empty
// category, or with neither/both of Term and Pattern set, are rejected.
func NewRuleDetector(rules []Rule) (*RuleDetector, error) {
	compiled := make([]compiledRule, 0, len(rules))
	for i, r := range rules {
		if strings.TrimSpace(r.Category) == "" {
			return nil, fmt.Errorf("redaction rule %d: category is required", i)
		}
		hasTerm := r.Term != ""
		hasPattern := r.Pattern != ""
		if hasTerm == hasPattern {
			return nil, fmt.Errorf("redaction rule %d (%q): set exactly one of term or pattern", i, r.Category)
		}

		rule, err := compileRule(r)
		if err != nil {
			return nil, fmt.Errorf("redaction rule %d (%q): %w", i, r.Category, err)
		}
		compiled = append(compiled, rule)
	}
	return &RuleDetector{rules: compiled}, nil
}

func compileRule(r Rule) (compiledRule, error) {
	out := compiledRule{category: r.Category}
	flags := ""
	if hasFlag(r.Flags, FlagIgnoreCase) {
		flags = "(?i)"
	}
	if r.Pattern != "" {
		var err error
		if out.pattern, err = regexp.Compile(flags + r.Pattern); err != nil {
			return out, err
		}
		if out.shown, err = regexp.Compile(flags + norm.NFC.String(r.Pattern)); err != nil {
			out.shown = out.pattern
		}
		return out, nil
	}
	out.term = wordingOf(r.Term)
	if out.term.text == "" {
		return out, errors.New("the term has no character a reader sees")
	}
	out.term.apart = hasFlag(r.Flags, FlagWholeWord)
	if flags != "" {
		out.term = out.term.inAnyCase()
	}
	return out, nil
}

// Name identifies this detector.
func (d *RuleDetector) Name() string { return "rules" }

// Detect returns every rule match in text, sorted and without overlaps. Rules
// read every language alike, so the locale is unused.
func (d *RuleDetector) Detect(_ context.Context, text string, _ model.LocaleID) ([]Match, error) {
	return NormalizeMatches(d.detectIn(fold(&reading{text: text}))), nil
}

func (d *RuleDetector) detectIn(text *folded) []Match {
	if text.text.text == "" {
		return nil
	}
	var out []Match
	for _, rule := range d.rules {
		if rule.pattern == nil {
			out = append(out, text.find(rule.term, rule.category)...)
			continue
		}
		out = append(out, rule.matches(rule.pattern, text, text.text)...)
		if shown := text.forPatterns(); shown != text.text || rule.shown.String() != rule.pattern.String() {
			out = append(out, rule.matches(rule.shown, text, shown)...)
		}
	}
	return out
}

// matches returns what re matches in r, a reading of text.
func (c compiledRule) matches(re *regexp.Regexp, text *folded, r *reading) []Match {
	var out []Match
	for _, at := range re.FindAllStringIndex(r.text, -1) {
		if at[1] > at[0] {
			out = append(out, text.match(r, span{at[0], at[1]}, c.category))
		}
	}
	return out
}

func hasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(strings.TrimSpace(f), want) {
			return true
		}
	}
	return false
}
