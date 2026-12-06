// Package constraint holds the constraints on the slot a text fills: how many
// characters or lines it may take, how much longer a translation into each
// language may run, what kind of element it is and how it reaches a reader.
//
// A recipe binds constraints at points, beside a voice and terms
// (core/project.ResolveGovernanceFor), and a format states them for a single
// block (FromBlock). The check holds source and target to them, the translate
// prompt carries them, and review shows them.
//
// Two operations combine constraints, and they answer different questions.
// Over layers a finer declaration over a coarser one along one point's
// resolution path, so a channel narrows its profile field by field. Strictest
// combines constraints that all hold at once (a block at several points, a
// block fact beside a point's constraint), so the tightest limit wins.
package constraint

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// The modalities a slot's text reaches its reader through.
const (
	ModalityScreen       = "screen"
	ModalityNotification = "notification"
	ModalitySpeech       = "speech"
)

// Modalities lists the modalities a constraint may name.
func Modalities() []string {
	return []string{ModalityScreen, ModalityNotification, ModalitySpeech}
}

// AnyLanguage is the allowance key that applies to every target language the
// allowance names no entry for.
const AnyLanguage = "*"

// kindPattern is the shape of an element kind: a lowercase slug such as
// `button` or `menu-item`.
var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Constraint is the set of constraints on one slot. The zero value constrains
// nothing.
type Constraint struct {
	// MaxChars is the most characters the source may hold, counted as Unicode
	// code points. A translation may run longer by its language's Allowance.
	// Zero is unlimited.
	MaxChars int `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	// MaxLines is the most lines the text may take, counted as line breaks
	// plus one. It applies to source and target alike. Zero is unlimited.
	MaxLines int `yaml:"max_lines,omitempty" json:"max_lines,omitempty"`
	// Allowance is how much longer than MaxChars a translation into a
	// language may run, in percent, keyed by language (`nb`, `pt-BR`) or by
	// AnyLanguage. A regional tag falls back to its language, then to
	// AnyLanguage. A negative allowance tightens the limit.
	Allowance map[string]Percent `yaml:"allowance,omitempty" json:"allowance,omitempty"`
	// Kind is the element the text fills: button, label, heading, and so on.
	Kind string `yaml:"kind,omitempty" json:"kind,omitempty"`
	// Modality is how the text reaches its reader: screen, notification or
	// speech.
	Modality string `yaml:"modality,omitempty" json:"modality,omitempty"`
}

// IsZero reports whether c constrains nothing.
func (c Constraint) IsZero() bool {
	return c.MaxChars == 0 && c.MaxLines == 0 && len(c.Allowance) == 0 && c.Kind == "" && c.Modality == ""
}

// Validate reports the first value in c a recipe may not write. field names
// the recipe key, so the error points at the line to fix.
func (c Constraint) Validate(field string) error {
	if c.MaxChars < 0 {
		return fmt.Errorf("%s.max_chars: %d is negative", field, c.MaxChars)
	}
	if c.MaxLines < 0 {
		return fmt.Errorf("%s.max_lines: %d is negative", field, c.MaxLines)
	}
	for _, lang := range slices.Sorted(maps.Keys(c.Allowance)) {
		if lang != AnyLanguage && !languagePattern.MatchString(lang) {
			return fmt.Errorf("%s.allowance: %q is not a language tag (want `nb`, `pt-BR` or `*`)", field, lang)
		}
		if p := c.Allowance[lang]; float64(p) <= -100 {
			return fmt.Errorf("%s.allowance.%s: %s leaves no room for any text", field, lang, p)
		}
	}
	if c.Kind != "" && !kindPattern.MatchString(c.Kind) {
		return fmt.Errorf("%s.kind: %q is not a slug (lowercase letters, digits and hyphens, such as button or menu-item)", field, c.Kind)
	}
	if c.Modality != "" && !slices.Contains(Modalities(), c.Modality) {
		return fmt.Errorf("%s.modality: %q is not one of %s", field, c.Modality, strings.Join(Modalities(), ", "))
	}
	return nil
}

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}([-_][A-Za-z0-9]{1,8})*$`)

// Over layers c over coarser, field by field: each field c sets replaces
// coarser's, and an allowance entry c names replaces coarser's entry for that
// language. It is the rule along one point's resolution path, where a finer
// declaration narrows or widens what a coarser one said.
func (c Constraint) Over(coarser Constraint) Constraint {
	out := coarser
	if c.MaxChars != 0 {
		out.MaxChars = c.MaxChars
	}
	if c.MaxLines != 0 {
		out.MaxLines = c.MaxLines
	}
	if c.Kind != "" {
		out.Kind = c.Kind
	}
	if c.Modality != "" {
		out.Modality = c.Modality
	}
	if len(c.Allowance) > 0 {
		merged := make(map[string]Percent, len(coarser.Allowance)+len(c.Allowance))
		maps.Copy(merged, coarser.Allowance)
		maps.Copy(merged, c.Allowance)
		out.Allowance = merged
	} else if len(coarser.Allowance) > 0 {
		out.Allowance = maps.Clone(coarser.Allowance)
	}
	return out
}

// Strictest combines constraints that all hold at once, such as a block at
// several points or a format's limit beside a point's: the result admits only
// text every input admits.
//
// The character limit is compared per language, after each input's allowance,
// so the strictest limit for Norwegian is the smallest Norwegian limit, which
// need not come from the input with the smallest source limit. Line limits take
// the smallest. Kinds and modalities that differ are all kept, sorted and
// joined with ", ", because a text that fills a button on one surface and a
// label on another has to work as both.
func Strictest(cs ...Constraint) Constraint {
	var set []Constraint
	for _, c := range cs {
		if !c.IsZero() {
			set = append(set, c)
		}
	}
	switch len(set) {
	case 0:
		return Constraint{}
	case 1:
		return set[0].clone()
	}
	out := Constraint{
		MaxChars: minLimit(set, func(c Constraint) int { return c.MaxChars }),
		MaxLines: minLimit(set, func(c Constraint) int { return c.MaxLines }),
		Kind:     joinDistinct(set, func(c Constraint) string { return c.Kind }),
		Modality: joinDistinct(set, func(c Constraint) string { return c.Modality }),
	}
	if out.MaxChars == 0 {
		return out
	}
	langs := map[string]bool{AnyLanguage: true}
	for _, c := range set {
		for lang := range c.Allowance {
			langs[lang] = true
		}
	}
	for _, lang := range slices.Sorted(maps.Keys(langs)) {
		limit := 0
		for _, c := range set {
			if l := c.charsFor(lang); l > 0 && (limit == 0 || l < limit) {
				limit = l
			}
		}
		if limit == out.MaxChars {
			continue
		}
		if out.Allowance == nil {
			out.Allowance = map[string]Percent{}
		}
		out.Allowance[lang] = Percent(float64(limit-out.MaxChars) * 100 / float64(out.MaxChars))
	}
	return out
}

func (c Constraint) clone() Constraint {
	c.Allowance = maps.Clone(c.Allowance)
	return c
}

func minLimit(set []Constraint, get func(Constraint) int) int {
	limit := 0
	for _, c := range set {
		if v := get(c); v > 0 && (limit == 0 || v < limit) {
			limit = v
		}
	}
	return limit
}

func joinDistinct(set []Constraint, get func(Constraint) string) string {
	var vals []string
	for _, c := range set {
		for v := range strings.SplitSeq(get(c), ",") {
			if v = strings.TrimSpace(v); v != "" && !slices.Contains(vals, v) {
				vals = append(vals, v)
			}
		}
	}
	slices.Sort(vals)
	return strings.Join(vals, ", ")
}

// allowanceFor returns the allowance for a language: the exact tag, then its
// language subtag, then AnyLanguage. The second result reports whether any
// entry applied.
func (c Constraint) allowanceFor(lang string) (Percent, bool) {
	if len(c.Allowance) == 0 || lang == "" {
		return 0, false
	}
	want := canonicalTag(lang)
	base, _, _ := strings.Cut(want, "-")
	var baseHit, anyHit *Percent
	for k, v := range c.Allowance {
		switch kk := canonicalTag(k); {
		case kk == want:
			return v, true
		case kk == base:
			baseHit = &v
		case k == AnyLanguage:
			anyHit = &v
		}
	}
	if baseHit != nil {
		return *baseHit, true
	}
	if anyHit != nil {
		return *anyHit, true
	}
	return 0, false
}

func canonicalTag(tag string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
}

// charsFor returns the character limit for a language after its allowance.
// An empty language, or AnyLanguage, asks for the limit on a language with
// no entry of its own.
func (c Constraint) charsFor(lang string) int {
	if c.MaxChars == 0 {
		return 0
	}
	var p Percent
	var ok bool
	if lang == AnyLanguage {
		p, ok = c.Allowance[AnyLanguage]
	} else {
		p, ok = c.allowanceFor(lang)
	}
	if !ok {
		return c.MaxChars
	}
	// The epsilon absorbs the rounding a recomputed allowance (Strictest)
	// carries, so 40 at the allowance that means 46 is 46 and never 45.
	extra := math.Floor(float64(c.MaxChars)*float64(p)/100 + 1e-9)
	return max(c.MaxChars+int(extra), 1)
}

// For resolves c for one language: the limits a text in that language is held
// to. An empty language is the source, which no allowance applies to.
func (c Constraint) For(lang string) Limit {
	l := Limit{
		Language:  lang,
		BaseChars: c.MaxChars,
		MaxLines:  c.MaxLines,
		Kind:      c.Kind,
		Modality:  c.Modality,
	}
	if lang == "" {
		l.MaxChars = c.MaxChars
		return l
	}
	l.MaxChars = c.charsFor(lang)
	if p, ok := c.allowanceFor(lang); ok && c.MaxChars > 0 {
		l.Allowance = p
	}
	return l
}

// Limit is a constraint resolved for one language: the numbers a text in that
// language is measured against.
type Limit struct {
	// Language is the language the limit was resolved for, empty for the
	// source.
	Language string `json:"language,omitempty"`
	// MaxChars is the character limit after the language's allowance. Zero is
	// unlimited.
	MaxChars int `json:"max_chars,omitempty"`
	// BaseChars is the source limit the allowance was applied to.
	BaseChars int `json:"base_chars,omitempty"`
	// Allowance is the allowance applied, zero when none was.
	Allowance Percent `json:"allowance,omitempty"`
	// MaxLines is the line limit. Zero is unlimited.
	MaxLines int `json:"max_lines,omitempty"`
	// Kind and Modality describe the slot.
	Kind     string `json:"kind,omitempty"`
	Modality string `json:"modality,omitempty"`
}

// IsZero reports whether the limit constrains nothing.
func (l Limit) IsZero() bool {
	return l.MaxChars == 0 && l.MaxLines == 0 && l.Kind == "" && l.Modality == ""
}

// Measures reports whether the limit has a number to measure text against.
func (l Limit) Measures() bool { return l.MaxChars > 0 || l.MaxLines > 0 }

// Fingerprint renders the limit as the canonical text a governance fingerprint
// folds in. Empty when the limit constrains nothing, so a point with no
// constraints keeps the fingerprint it had before constraints existed.
func (l Limit) Fingerprint() string {
	if l.IsZero() {
		return ""
	}
	return fmt.Sprintf("max_chars=%d;max_lines=%d;kind=%s;modality=%s", l.MaxChars, l.MaxLines, l.Kind, l.Modality)
}

// Describe renders the limit as one line a person or a model reads:
// "at most 46 characters (40 + 15% for nb), at most 2 lines; a button, on
// screen".
func (l Limit) Describe() string {
	var parts []string
	if l.MaxChars > 0 {
		s := fmt.Sprintf("at most %d characters", l.MaxChars)
		if note := l.AllowanceNote(); note != "" {
			s += " (" + note + ")"
		}
		parts = append(parts, s)
	}
	if l.MaxLines > 0 {
		parts = append(parts, fmt.Sprintf("at most %d %s", l.MaxLines, plural(l.MaxLines, "line")))
	}
	var slot []string
	if l.Kind != "" {
		slot = append(slot, "element: "+l.Kind)
	}
	if l.Modality != "" {
		slot = append(slot, "modality: "+l.Modality)
	}
	out := strings.Join(parts, ", ")
	if len(slot) > 0 {
		if out != "" {
			out += "; "
		}
		out += strings.Join(slot, ", ")
	}
	return out
}

// AllowanceNote renders how the character limit was reached from the source
// limit, "40 + 15% for nb", or "" when no allowance applied.
func (l Limit) AllowanceNote() string {
	if l.Allowance == 0 || l.BaseChars == 0 {
		return ""
	}
	return fmt.Sprintf("%d %s for %s", l.BaseChars, l.Allowance.signed(), l.Language)
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// Count measures text the way a limit does: Unicode code points, and lines as
// line breaks plus one, with a single trailing line break not opening a line.
func Count(text string) (chars, lines int) {
	chars = utf8.RuneCountInString(text)
	trimmed := strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	if trimmed == "" {
		return chars, 0
	}
	return chars, strings.Count(trimmed, "\n") + 1
}

// Violation is one limit a text exceeds.
type Violation struct {
	// Measure is "chars" or "lines".
	Measure string
	// Count is what the text holds; Max is the limit it exceeds.
	Count, Max int
}

// Exceeds returns the limits text exceeds, characters first.
func (l Limit) Exceeds(text string) []Violation {
	chars, lines := Count(text)
	var out []Violation
	if l.MaxChars > 0 && chars > l.MaxChars {
		out = append(out, Violation{Measure: "chars", Count: chars, Max: l.MaxChars})
	}
	if l.MaxLines > 0 && lines > l.MaxLines {
		out = append(out, Violation{Measure: "lines", Count: lines, Max: l.MaxLines})
	}
	return out
}

// Percent is an allowance in percent. A recipe writes it as `15%`, `+15%` or
// a bare number.
type Percent float64

// ParsePercent reads `15%`, `+15%`, `-10%` or a bare number.
func ParsePercent(s string) (Percent, error) {
	t := strings.TrimSpace(s)
	t = strings.TrimSuffix(t, "%")
	t = strings.TrimPrefix(strings.TrimSpace(t), "+")
	f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%q is not a percentage (want 15%%, +15%% or 15)", s)
	}
	return Percent(f), nil
}

// String renders the percentage as a recipe writes it: `15%`.
func (p Percent) String() string {
	return strconv.FormatFloat(float64(p), 'f', -1, 64) + "%"
}

func (p Percent) signed() string {
	if p >= 0 {
		return "+ " + p.String()
	}
	return "- " + (-p).String()
}

// UnmarshalYAML accepts a percentage string or a bare number.
func (p *Percent) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("allowance: want a percentage such as 15%%, got a %s", nodeKind(node))
	}
	v, err := ParsePercent(node.Value)
	if err != nil {
		return err
	}
	*p = v
	return nil
}

// MarshalYAML writes the percentage in the form a recipe authors.
func (p Percent) MarshalYAML() (any, error) { return p.String(), nil }

// UnmarshalJSON accepts a number or a percentage string.
func (p *Percent) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err == nil {
		*p = Percent(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return errors.New("allowance: want a number or a percentage string")
	}
	v, err := ParsePercent(s)
	if err != nil {
		return err
	}
	*p = v
	return nil
}

func nodeKind(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "mapping"
	case yaml.SequenceNode:
		return "list"
	default:
		return "value"
	}
}
