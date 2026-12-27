// Package constraint holds what a text is held to in the slot it fills: the
// hard limits the slot sets, how much longer a translation into each language
// may run, the kind of slot, and the surface it renders on with that
// surface's guidance.
//
// A limit has one of two strengths. A hard limit comes only from the slot: a
// format's facts on one block (FromBlock) and an exact `max_chars` or
// `max_lines` a context file states beside the content (core/project). A text
// over it fails. The
// guidance comes from the surface profile bound at the point (core/surface)
// for the slot's kind, and a text over it reports, unless a person marked the
// slot `fails: true`. The per-language allowance applies to both.
//
// A channel names the surface at a point, and the context store holds the
// surface profile and the allowance (core/project.ResolveGovernanceFor). The
// check holds source and target to the result, the translate prompt carries
// it, and review shows it.
//
// Three operations combine constraints. Over layers a finer declaration over
// a coarser one along one point's resolution path. Resolve holds a point's
// constraint together with one block's facts. Strictest combines constraints
// that all hold at once (a block at several points), so the tightest hard
// limit wins.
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

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/surface"
	"gopkg.in/yaml.v3"
)

// The modalities a slot's text reaches its reader through.
const (
	ModalityScreen       = surface.ModalityScreen
	ModalityNotification = surface.ModalityNotification
	ModalitySpeech       = surface.ModalitySpeech
)

// Modalities lists the modalities a channel or a surface may name.
func Modalities() []string { return surface.Modalities() }

// AnyLanguage is the allowance key that applies to every target language the
// allowance names no entry for.
const AnyLanguage = "*"

// Constraint is what a slot's text is held to. The zero value constrains
// nothing.
//
// Context files beside the content state Kind, MaxChars, MaxLines, Note and
// Translate (core/project). Allowance and Profile come from the context
// store, and Surface and Modality from the point's channel.
type Constraint struct {
	// MaxChars is the hard character limit on the source, counted as Unicode
	// code points. A translation may run longer by its language's Allowance.
	// Zero is unlimited.
	MaxChars int `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	// MaxLines is the hard line limit, counted as line breaks plus one. It
	// applies to source and target alike. Zero is unlimited.
	MaxLines int `yaml:"max_lines,omitempty" json:"max_lines,omitempty"`
	// Allowance is how much longer than a character limit, hard or guidance,
	// a translation into a language may run, in percent, keyed by language
	// (`nb`, `pt-BR`) or by AnyLanguage. A regional tag falls back to its
	// language, then to AnyLanguage. A negative allowance tightens the limit.
	Allowance map[string]Percent `yaml:"allowance,omitempty" json:"allowance,omitempty"`
	// Kind is the slot kind the text fills: button, label, heading, and so
	// on. It selects the surface profile's guidance.
	Kind string `yaml:"kind,omitempty" json:"kind,omitempty"`
	// Surface is the id of the surface the text renders on, as the point's
	// channel or binding names it.
	Surface string `yaml:"-" json:"surface,omitempty"`
	// Modality is how the text reaches its reader: screen, notification or
	// speech. The channel's own modality, else the surface profile's.
	Modality string `yaml:"-" json:"modality,omitempty"`
	// Profile is the surface profile Surface names, nil when the recipe
	// declares none by that id.
	Profile *surface.Profile `yaml:"-" json:"surface_profile,omitempty"`
	// Note is the note for the translator a context file states for the
	// slot. It travels with the text to whoever drafts it.
	Note string `yaml:"-" json:"note,omitempty"`
	// Translate is false when a context file says the text stays as written
	// in every language. Nil is the default: the text is translated.
	Translate *bool `yaml:"-" json:"translate,omitempty"`
	// Blocks are the block entries of the file's context file, which set the
	// slot facts of the blocks they match (AtBlock).
	Blocks []BlockRule `yaml:"-" json:"blocks,omitempty"`
}

// BlockRule is one block entry of a file's context file: the blocks of the
// file it matches fill the slot its constraints describe. It is the block
// layer of a point's resolution, below the file's own context file.
//
// A block matches when its key matches one of Keys, if Keys names any, and
// every signal in Signals matches the block's property of that name.
type BlockRule struct {
	// Keys are globs over a block's key, its name in the file: `*` matches
	// any run of characters and `?` one character, so `tabs.*` matches
	// `tabs.home` and `tabs.home.badge`.
	Keys []string `yaml:"keys,omitempty" json:"keys,omitempty"`
	// Signals are globs over block properties a reader or connector records
	// to say where a string ships, keyed by property name, such as Android's
	// `androidxml.product` or XLIFF's `restype`. A block without the property
	// does not match.
	Signals map[string]string `yaml:"signals,omitempty" json:"signals,omitempty"`
	// Constraints are the slot facts of the matching blocks, layered over the
	// file's (Slot.Over).
	Constraints Slot `yaml:"constraints" json:"constraints"`
}

// Slot is the set of facts a context file states for a slot: its kind, its
// hard limits, a note for the translator, and whether the text is translated
// at all. The allowance per language applies to every slot and lives in the
// context store.
type Slot struct {
	Kind      string `yaml:"kind,omitempty" json:"kind,omitempty"`
	MaxChars  int    `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	MaxLines  int    `yaml:"max_lines,omitempty" json:"max_lines,omitempty"`
	Note      string `yaml:"note,omitempty" json:"note,omitempty"`
	Translate *bool  `yaml:"translate,omitempty" json:"translate,omitempty"`
}

// Over layers s over a coarser constraint, as a narrower scope's facts go
// over a wider one's. The kind, the note and translate are replaced when s
// sets them. A limit is kept at every scope and the strictest applies, so s
// can tighten a limit and never loosen one.
func (s Slot) Over(coarser Constraint) Constraint {
	out := coarser.clone()
	if s.Kind != "" {
		out.Kind = s.Kind
	}
	if s.Note != "" {
		out.Note = s.Note
	}
	if s.Translate != nil {
		t := *s.Translate
		out.Translate = &t
	}
	out.MaxChars = minPositive(out.MaxChars, s.MaxChars)
	out.MaxLines = minPositive(out.MaxLines, s.MaxLines)
	return out
}

// BlockRef is what a selector matches a block by: its key, the name it has in
// its file, and its properties, which hold the signals its reader recorded.
type BlockRef struct {
	Key   string
	Props map[string]string
}

// Matches reports whether the rule matches the block: its key matches one of
// the rule's globs, when the rule names any, and each of the rule's signals
// matches the block's property of that name. A rule naming neither matches
// nothing.
func (r BlockRule) Matches(b BlockRef) bool {
	if len(r.Keys) == 0 && len(r.Signals) == 0 {
		return false
	}
	if len(r.Keys) > 0 && !slices.ContainsFunc(r.Keys, func(g string) bool { return globMatch(g, b.Key) }) {
		return false
	}
	for name, g := range r.Signals {
		v, ok := b.Props[name]
		if !ok || !globMatch(g, v) {
			return false
		}
	}
	return true
}

// Describe is the rule's matcher as one stable string: its key globs and its
// signals in name order. It names the rule in a fingerprint.
func (r BlockRule) Describe() string {
	var b strings.Builder
	b.WriteString(strings.Join(r.Keys, ","))
	for _, name := range slices.Sorted(maps.Keys(r.Signals)) {
		fmt.Fprintf(&b, ";%s=%s", name, r.Signals[name])
	}
	return b.String()
}

// globMatch matches s against a glob whose `*` matches any run of
// characters, separators included, and whose `?` matches one character.
func globMatch(glob, s string) bool {
	g, t := []rune(glob), []rune(s)
	gi, ti, star, mark := 0, 0, -1, 0
	for ti < len(t) {
		switch {
		case gi < len(g) && (g[gi] == '?' || g[gi] == t[ti]):
			gi++
			ti++
		case gi < len(g) && g[gi] == '*':
			star, mark = gi, ti
			gi++
		case star >= 0:
			gi = star + 1
			mark++
			ti = mark
		default:
			return false
		}
	}
	for gi < len(g) && g[gi] == '*' {
		gi++
	}
	return gi == len(g)
}

// Validate checks the facts s states: limits are not negative, and a kind is
// a slug.
func (s Slot) Validate(field string) error {
	return Constraint{Kind: s.Kind, MaxChars: s.MaxChars, MaxLines: s.MaxLines}.validate(field)
}

// IsZero reports whether s sets nothing.
func (s Slot) IsZero() bool {
	return s.Kind == "" && s.MaxChars == 0 && s.MaxLines == 0 && s.Note == "" && s.Translate == nil
}

// Translates reports whether the text is translated: true unless a context
// file said `translate: false`.
func (c Constraint) Translates() bool { return c.Translate == nil || *c.Translate }

// AtBlock returns the constraint a block is held to at the point, before its
// own facts join (Resolve): each selector that matches the block layers its
// constraints over the point's, and a block several selectors match is held
// to all of them at once (Strictest).
func (c Constraint) AtBlock(b BlockRef) Constraint {
	var hits []Constraint
	for _, r := range c.Blocks {
		if r.Matches(b) {
			hits = append(hits, c.AtBlockRule(r))
		}
	}
	switch len(hits) {
	case 0:
		base := c.clone()
		base.Blocks = nil
		return base
	case 1:
		return hits[0]
	}
	return Strictest(hits...)
}

// recipeKeys are the keys a recipe may write in a `constraints:` mapping.
var recipeKeys = []string{"allowance", "kind", "max_chars", "max_lines"}

// UnmarshalYAML reads a recipe's `constraints:` mapping and rejects a key it
// does not hold, so a recipe written for another shape fails on load rather
// than loading with the key ignored.
func (c *Constraint) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("constraints: expected a mapping, got a %s", nodeKind(node))
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if slices.Contains(recipeKeys, key) {
			continue
		}
		line := node.Content[i].Line
		switch key {
		case "modality":
			return fmt.Errorf("line %d: constraints.modality: modality is a channel coordinate, so write it on the channel (`modality: %s`)", line, node.Content[i+1].Value)
		case "surface":
			return fmt.Errorf("line %d: constraints.surface: set the surface of a channel with `surface: <id>`", line)
		}
		return fmt.Errorf("line %d: constraints: unknown key %q (expected one of %s)", line, key, strings.Join(recipeKeys, ", "))
	}
	type plain Constraint
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*c = Constraint(p)
	return nil
}

// IsZero reports whether c constrains nothing.
func (c Constraint) IsZero() bool {
	return c.MaxChars == 0 && c.MaxLines == 0 && len(c.Allowance) == 0 && c.Kind == "" &&
		c.Surface == "" && c.Modality == "" && c.Profile == nil && len(c.Blocks) == 0 &&
		c.Note == "" && c.Translate == nil
}

// HasHardLimit reports whether c sets a hard limit.
func (c Constraint) HasHardLimit() bool { return c.MaxChars > 0 || c.MaxLines > 0 }

// HasGuidance reports whether c carries a surface profile with guidance for
// at least one slot kind.
func (c Constraint) HasGuidance() bool { return c.Profile != nil && len(c.Profile.Slots) > 0 }

// Measures reports whether c has anything to measure a text against: a hard
// limit or surface guidance, at the point or on a block one of its selectors
// places.
func (c Constraint) Measures() bool {
	if c.HasHardLimit() || c.HasGuidance() {
		return true
	}
	for _, r := range c.Blocks {
		if r.Constraints.MaxChars > 0 || r.Constraints.MaxLines > 0 {
			return true
		}
	}
	return false
}

// ValidateAllowance checks an allowance on its own, as the context store
// holds it.
func (c Constraint) ValidateAllowance(field string) error {
	if c.MaxChars != 0 || c.MaxLines != 0 || c.Kind != "" {
		return fmt.Errorf("%s: an allowance carries no limit and no kind", field)
	}
	return c.validate(field)
}

// ValidateSlot checks a constraint that states a slot: its kind and its hard
// limits. The allowance per language lives in the context store and applies
// to every slot.
func (c Constraint) ValidateSlot(field string) error {
	if len(c.Allowance) > 0 {
		return fmt.Errorf("%s.allowance: the allowance per language lives in the context store; set it with `kapi context surface allowance <lang> <percent>`", field)
	}
	return c.validate(field)
}

// validate reports the first value in c a recipe may not write.
func (c Constraint) validate(field string) error {
	if c.MaxChars < 0 {
		return fmt.Errorf("%s.max_chars: %d is negative", field, c.MaxChars)
	}
	if c.MaxLines < 0 {
		return fmt.Errorf("%s.max_lines: %d is negative", field, c.MaxLines)
	}
	for _, lang := range slices.Sorted(maps.Keys(c.Allowance)) {
		if lang != AnyLanguage && !languagePattern.MatchString(lang) {
			return fmt.Errorf("%s.allowance: %q is not a language tag (expected `nb`, `pt-BR` or `*`)", field, lang)
		}
		if p := c.Allowance[lang]; float64(p) <= -100 {
			return fmt.Errorf("%s.allowance.%s: %s leaves no room for any text", field, lang, p)
		}
	}
	if c.Kind != "" && !surface.IsSlug(c.Kind) {
		return fmt.Errorf("%s.kind: %q is not a slug (lowercase letters, digits and hyphens, such as button or notification-title)", field, c.Kind)
	}
	return nil
}

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}([-_][A-Za-z0-9]{1,8})*$`)

// Over layers c over coarser, field by field: each field c sets replaces
// coarser's, and an allowance entry c names replaces coarser's entry for that
// language. It is the rule along one point's resolution path, where a finer
// declaration narrows or widens what a coarser one said.
func (c Constraint) Over(coarser Constraint) Constraint {
	out := coarser.clone()
	if c.MaxChars != 0 {
		out.MaxChars = c.MaxChars
	}
	if c.MaxLines != 0 {
		out.MaxLines = c.MaxLines
	}
	if c.Kind != "" {
		out.Kind = c.Kind
	}
	if c.Surface != "" {
		out.Surface = c.Surface
		out.Profile = c.Profile.Clone()
	}
	if c.Modality != "" {
		out.Modality = c.Modality
	}
	if c.Note != "" {
		out.Note = c.Note
	}
	if c.Translate != nil {
		t := *c.Translate
		out.Translate = &t
	}
	if len(c.Blocks) > 0 {
		out.Blocks = slices.Clone(c.Blocks)
	}
	if len(c.Allowance) > 0 {
		merged := make(map[string]Percent, len(coarser.Allowance)+len(c.Allowance))
		maps.Copy(merged, coarser.Allowance)
		maps.Copy(merged, c.Allowance)
		out.Allowance = merged
	}
	return out
}

// Resolve holds a point's constraint together with one block's facts
// (FromFacts) and returns what that block is held to. The block entries of
// the file's context file that match the block apply first (AtBlock).
//
// The hard limits combine strictest-wins, and the point's allowance applies to
// the result, a format's limit included. The slot kind is the narrowest one
// stated: the one the format records on the element, else the one the
// context files state (a block entry, the file, then its folders), else the
// one the block's key names among the kinds the surface profile gives
// guidance for (surface.Profile.KindFromKey).
func Resolve(point, facts Constraint, b BlockRef) Constraint {
	key := b.Key
	point = point.AtBlock(b)
	out := point.clone()
	out.MaxChars = minPositive(point.MaxChars, facts.MaxChars)
	out.MaxLines = minPositive(point.MaxLines, facts.MaxLines)
	switch {
	case facts.Kind != "":
		out.Kind = facts.Kind
	case point.Kind != "":
	default:
		out.Kind = point.Profile.KindFromKey(key)
	}
	return out
}

func minPositive(a, b int) int {
	switch {
	case a <= 0:
		return max(b, 0)
	case b <= 0:
		return a
	}
	return min(a, b)
}

// Strictest combines constraints that all hold at once, such as a block at
// several points: the result admits only text every input admits.
//
// The hard character limit is compared per language, after each input's
// allowance, so the strictest limit for Norwegian is the smallest Norwegian
// limit, which need not come from the input with the smallest source limit.
// Line limits take the smallest. Kinds, surfaces and modalities that differ
// are all kept, sorted and joined with ", ", because a text that fills a
// button on one surface and a label on another has to work as both. The
// guidance is the first input's surface profile: guidance stays guidance, and
// a joined kind selects none.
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
		Surface:  joinDistinct(set, func(c Constraint) string { return c.Surface }),
		Modality: joinDistinct(set, func(c Constraint) string { return c.Modality }),
	}
	// The first note stands, and a text any point keeps as written is kept
	// as written.
	for _, c := range set {
		if out.Note == "" {
			out.Note = c.Note
		}
		if c.Translate != nil && (out.Translate == nil || !*c.Translate) {
			t := *c.Translate
			out.Translate = &t
		}
	}
	for _, c := range set {
		if c.Profile != nil {
			out.Profile = c.Profile.Clone()
			break
		}
	}
	for _, c := range set {
		out.Blocks = append(out.Blocks, c.Blocks...)
	}
	if out.MaxChars == 0 {
		// No hard character limit: keep each language's first allowance,
		// which still widens the guidance.
		for _, c := range set {
			for lang, p := range c.Allowance {
				if out.Allowance == nil {
					out.Allowance = map[string]Percent{}
				}
				if _, ok := out.Allowance[lang]; !ok {
					out.Allowance[lang] = p
				}
			}
		}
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
			if l := c.charsFor(c.MaxChars, lang); l > 0 && (limit == 0 || l < limit) {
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
	if c.Translate != nil {
		t := *c.Translate
		c.Translate = &t
	}
	c.Allowance = maps.Clone(c.Allowance)
	c.Profile = c.Profile.Clone()
	c.Blocks = slices.Clone(c.Blocks)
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

// charsFor returns a character limit for a language after its allowance. An
// empty language, or AnyLanguage, asks for the limit on a language with no
// entry of its own.
func (c Constraint) charsFor(base int, lang string) int {
	if base == 0 {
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
		return base
	}
	// The epsilon absorbs the rounding a recomputed allowance (Strictest)
	// carries, so 40 at the allowance that means 46 is 46 and never 45.
	extra := math.Floor(float64(base)*float64(p)/100 + 1e-9)
	return max(base+int(extra), 1)
}

// For resolves c for one language: the limits a text in that language is held
// to. An empty language is the source, which no allowance applies to.
func (c Constraint) For(lang string) Limit {
	l := Limit{
		Language:     lang,
		BaseChars:    c.MaxChars,
		MaxChars:     c.MaxChars,
		MaxLines:     c.MaxLines,
		Kind:         c.Kind,
		Surface:      c.Surface,
		Modality:     c.Modality,
		Note:         c.Note,
		Untranslated: !c.Translates(),
	}
	if c.Profile != nil {
		l.FormFactor = c.Profile.FormFactor
		if l.Modality == "" {
			l.Modality = c.Profile.Modality
		}
		l.surfaceDigest = c.Profile.Digest()
	}
	p, hasAllowance := c.allowanceFor(lang)
	if lang != "" {
		l.MaxChars = c.charsFor(c.MaxChars, lang)
		if hasAllowance {
			l.Allowance = p
		}
	}
	if slot, ok := c.Profile.Slot(c.Kind); ok {
		g := &Guide{
			BaseChars:      slot.MaxChars,
			MaxChars:       slot.MaxChars,
			MaxLines:       slot.MaxLines,
			MaxWords:       slot.MaxWords,
			MaxSeconds:     slot.MaxSeconds,
			WordsPerMinute: c.Profile.WordsPerMinute,
			Fails:          slot.FailsCheck(),
		}
		if m := c.Profile.Measure; m != nil && slot.MaxLines > 0 && m.WidthPx > 0 && m.FontSize > 0 {
			mm := *m
			g.Measure = &mm
		}
		if lang != "" && slot.MaxChars > 0 {
			g.MaxChars = c.charsFor(slot.MaxChars, lang)
			if hasAllowance {
				g.Allowance = p
			}
		}
		l.Guide = g
	}
	if len(c.Blocks) > 0 {
		// A block entry is governance, so what it holds a block to folds into
		// the point's fingerprint.
		var b strings.Builder
		for _, r := range c.Blocks {
			fmt.Fprintf(&b, "[%s]%s", r.Describe(), c.AtBlockRule(r).For(lang).Fingerprint())
		}
		l.blocksDigest = b.String()
	}
	return l
}

// AtBlockRule is what one block entry holds its blocks to, layered over the
// point's constraint (Slot.Over).
func (c Constraint) AtBlockRule(r BlockRule) Constraint {
	base := c.clone()
	base.Blocks = nil
	return r.Constraints.Over(base)
}

// Limit is a constraint resolved for one language: the numbers a text in that
// language is measured against.
type Limit struct {
	// Language is the language the limit was resolved for, empty for the
	// source.
	Language string `json:"language,omitempty"`
	// MaxChars is the hard character limit after the language's allowance.
	// Zero is unlimited.
	MaxChars int `json:"max_chars,omitempty"`
	// BaseChars is the source limit the allowance was applied to.
	BaseChars int `json:"base_chars,omitempty"`
	// Allowance is the language's allowance, zero when none applies.
	Allowance Percent `json:"allowance,omitempty"`
	// MaxLines is the hard line limit. Zero is unlimited.
	MaxLines int `json:"max_lines,omitempty"`
	// Kind, Surface, FormFactor and Modality describe the slot.
	Kind       string `json:"kind,omitempty"`
	Surface    string `json:"surface,omitempty"`
	FormFactor string `json:"form_factor,omitempty"`
	Modality   string `json:"modality,omitempty"`
	// Guide is the surface profile's guidance for the slot's kind, nil when
	// the surface gives none.
	Guide *Guide `json:"guide,omitempty"`
	// Note is the note for the translator a context file states.
	Note string `json:"note,omitempty"`
	// Untranslated reports that a context file keeps the text as written in
	// every language (`translate: false`).
	Untranslated bool `json:"untranslated,omitempty"`

	// surfaceDigest is the canonical text of the surface profile's whole
	// guidance table, so a point whose slot kind is not known yet still
	// fingerprints the guidance it carries.
	surfaceDigest string
	// blocksDigest is the canonical text of what each of the point's
	// selectors holds its blocks to.
	blocksDigest string
}

// Guide is a surface profile's guidance for one slot, resolved for one
// language.
type Guide struct {
	// MaxChars is the typical most characters after the language's
	// allowance; BaseChars is the profile's number before it.
	MaxChars  int     `json:"max_chars,omitempty"`
	BaseChars int     `json:"base_chars,omitempty"`
	Allowance Percent `json:"allowance,omitempty"`
	MaxLines  int     `json:"max_lines,omitempty"`
	// MaxWords and MaxSeconds are the speech measures.
	MaxWords   int     `json:"max_words,omitempty"`
	MaxSeconds float64 `json:"max_seconds,omitempty"`
	// WordsPerMinute is the surface's speaking rate, which turns a word count
	// into seconds. Zero leaves MaxSeconds unmeasured.
	WordsPerMinute int `json:"words_per_minute,omitempty"`
	// Fails reports whether a text over the guidance fails the check.
	Fails bool `json:"fails,omitempty"`
	// Measure is how the surface renders text. With a registered
	// surface.Measurer, MaxLines is held to the lines the text wraps to at
	// this width and font rather than to its line breaks.
	Measure *surface.Measure `json:"measure,omitempty"`
}

// IsZero reports whether the limit constrains nothing.
func (l Limit) IsZero() bool {
	return l.MaxChars == 0 && l.MaxLines == 0 && l.Kind == "" && l.Surface == "" && l.Modality == "" && l.Guide == nil &&
		l.blocksDigest == "" && l.Note == "" && !l.Untranslated
}

// Measures reports whether the limit has a number to measure text against.
func (l Limit) Measures() bool { return l.MaxChars > 0 || l.MaxLines > 0 || l.Guide != nil }

// Fingerprint renders the limit as the canonical text a governance fingerprint
// folds in. Empty when the limit constrains nothing, so a point with no
// constraints keeps the fingerprint it had before constraints existed.
func (l Limit) Fingerprint() string {
	if l.IsZero() {
		return ""
	}
	s := fmt.Sprintf("max_chars=%d;max_lines=%d;kind=%s;surface=%s;modality=%s", l.MaxChars, l.MaxLines, l.Kind, l.Surface, l.Modality)
	if l.Allowance != 0 {
		// The allowance widens guidance the point's kind does not select yet.
		s += ";allowance=" + l.Allowance.String()
	}
	if g := l.Guide; g != nil {
		s += fmt.Sprintf(";guide=%d/%d/%d/%s/%d/%t", g.MaxChars, g.MaxLines, g.MaxWords,
			strconv.FormatFloat(g.MaxSeconds, 'f', -1, 64), g.WordsPerMinute, g.Fails)
	}
	if l.surfaceDigest != "" {
		s += ";surface_profile=" + l.surfaceDigest
	}
	if l.Note != "" {
		s += ";note=" + strconv.Quote(l.Note)
	}
	if l.Untranslated {
		s += ";translate=false"
	}
	if l.blocksDigest != "" {
		s += ";blocks=" + l.blocksDigest
	}
	return s
}

// SurfaceGuidance renders the surface profile's guidance for every slot kind,
// resolved for one language: "button: about 23 characters (20 + 15% for nb),
// 1 line; heading: about 40 characters, fails". Empty when c carries no
// surface profile with guidance.
func (c Constraint) SurfaceGuidance(lang string) string {
	if !c.HasGuidance() {
		return ""
	}
	var parts []string
	for _, kind := range c.Profile.Kinds() {
		cc := c
		cc.Kind = kind
		g := cc.For(lang)
		if g.Guide == nil {
			continue
		}
		text := strings.TrimPrefix(g.GuideText(), "guidance for a "+kind+" on this surface: ")
		if g.Guide.Fails {
			text += ", fails"
		}
		parts = append(parts, kind+": "+text)
	}
	return strings.Join(parts, "; ")
}

// Describe renders the limit as one line a person or a model reads:
// "at most 23 characters (20 + 15% for nb); element: button, surface: phone,
// modality: screen; guidance for a button on this surface: about 25
// characters, 1 line".
func (l Limit) Describe() string {
	var parts []string
	for _, s := range []string{l.HardText(), l.SlotText(), l.GuideText()} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "; ")
}

// HardText renders the hard limits, "at most 23 characters (20 + 15% for
// nb), at most 1 line", or "" when there are none.
func (l Limit) HardText() string {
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
	return strings.Join(parts, ", ")
}

// SlotText renders what the slot is, "element: button, surface: phone,
// modality: screen", or "" when nothing is known.
func (l Limit) SlotText() string {
	var slot []string
	if l.Kind != "" {
		slot = append(slot, "element: "+l.Kind)
	}
	if l.Surface != "" {
		s := "surface: " + l.Surface
		if l.FormFactor != "" && l.FormFactor != l.Surface {
			s += " (" + l.FormFactor + ")"
		}
		slot = append(slot, s)
	}
	if l.Modality != "" {
		slot = append(slot, "modality: "+l.Modality)
	}
	return strings.Join(slot, ", ")
}

// GuideText renders the surface guidance, "guidance for a button on this
// surface: about 25 characters (22 + 15% for nb), 1 line", or "" when the
// surface gives none.
func (l Limit) GuideText() string {
	g := l.Guide
	if g == nil {
		return ""
	}
	var parts []string
	if g.MaxChars > 0 {
		s := fmt.Sprintf("about %d characters", g.MaxChars)
		if g.Allowance != 0 && g.BaseChars > 0 {
			s += fmt.Sprintf(" (%d %s for %s)", g.BaseChars, g.Allowance.signed(), l.Language)
		}
		parts = append(parts, s)
	}
	if g.MaxLines > 0 {
		s := fmt.Sprintf("%d %s", g.MaxLines, plural(g.MaxLines, "line"))
		if at := g.MeasureText(); at != "" {
			s += " " + at
		}
		parts = append(parts, s)
	}
	if g.MaxWords > 0 {
		parts = append(parts, fmt.Sprintf("about %d words", g.MaxWords))
	}
	if g.MaxSeconds > 0 {
		parts = append(parts, fmt.Sprintf("about %s seconds spoken", strconv.FormatFloat(g.MaxSeconds, 'f', -1, 64)))
	}
	what := "this slot"
	if l.Kind != "" {
		what = "a " + l.Kind
	}
	return fmt.Sprintf("guidance for %s on this surface: %s", what, strings.Join(parts, ", "))
}

// AllowanceNote renders how the hard character limit was reached from the
// source limit, "40 + 15% for nb", or "" when no allowance applied.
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

// The measures a violation names.
const (
	MeasureChars   = "chars"
	MeasureLines   = "lines"
	MeasureWords   = "words"
	MeasureSeconds = "seconds"
)

// Violation is one limit a text exceeds.
type Violation struct {
	// Measure is MeasureChars, MeasureLines, MeasureWords or MeasureSeconds.
	Measure string
	// Count is what the text holds; Max is the limit it exceeds.
	Count, Max int
	// Guidance marks a violation of the surface guidance rather than of a
	// hard limit.
	Guidance bool
	// Fails reports whether the violation fails the check: always for a hard
	// limit, and for guidance a person marked `fails: true`.
	Fails bool
	// Rendered marks a line count measured at the surface's width and font
	// (Guide.Measure) rather than counted from line breaks.
	Rendered bool
}

// Exceeds returns the limits text exceeds: the hard limits first, then the
// guidance. A guidance measure the text also exceeds as a hard limit is left
// out, so one overrun yields one violation.
func (l Limit) Exceeds(text string) []Violation {
	chars, lines := Count(text)
	var out []Violation
	hard := map[string]bool{}
	if l.MaxChars > 0 && chars > l.MaxChars {
		out = append(out, Violation{Measure: MeasureChars, Count: chars, Max: l.MaxChars, Fails: true})
		hard[MeasureChars] = true
	}
	if l.MaxLines > 0 && lines > l.MaxLines {
		out = append(out, Violation{Measure: MeasureLines, Count: lines, Max: l.MaxLines, Fails: true})
		hard[MeasureLines] = true
	}
	g := l.Guide
	if g == nil {
		return out
	}
	guide := func(measure string, count, limit int) *Violation {
		if limit > 0 && count > limit && !hard[measure] {
			out = append(out, Violation{Measure: measure, Count: count, Max: limit, Guidance: true, Fails: g.Fails})
			return &out[len(out)-1]
		}
		return nil
	}
	guide(MeasureChars, chars, g.MaxChars)
	if rendered, ok := g.renderedLines(text); ok {
		if v := guide(MeasureLines, rendered, g.MaxLines); v != nil {
			v.Rendered = true
		}
	} else {
		guide(MeasureLines, lines, g.MaxLines)
	}
	words := model.CountWords(text)
	guide(MeasureWords, words, g.MaxWords)
	if g.MaxSeconds > 0 && g.WordsPerMinute > 0 {
		secs := int(math.Ceil(float64(words) * 60 / float64(g.WordsPerMinute)))
		guide(MeasureSeconds, secs, int(math.Floor(g.MaxSeconds)))
	}
	return out
}

// MeasureText names the width and font a line limit is measured at, "at
// 320px in Inter 16px", or "" when the guide states no measure.
func (g *Guide) MeasureText() string {
	if g == nil || g.Measure == nil {
		return ""
	}
	m := g.Measure
	s := fmt.Sprintf("at %dpx", m.WidthPx)
	if m.FontFamily != "" {
		s += " in " + m.FontFamily
	}
	return s + fmt.Sprintf(" %gpx", m.FontSize)
}

// renderedLines measures the lines text wraps to at the guide's measure,
// with the registered measurer. ok is false when the guide states no line
// limit or measure, no measurer is registered, or the measurer fails, and the
// line limit is then held to line breaks.
func (g *Guide) renderedLines(text string) (lines int, ok bool) {
	if g.MaxLines == 0 || g.Measure == nil {
		return 0, false
	}
	m := surface.RegisteredMeasurer()
	if m == nil {
		return 0, false
	}
	n, err := m.Lines(text, *g.Measure)
	return n, err == nil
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
		return 0, fmt.Errorf("%q is not a percentage (expected 15%%, +15%% or 15)", s)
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
		return fmt.Errorf("allowance: expected a percentage such as 15%%, got a %s", nodeKind(node))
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
		return errors.New("allowance: expected a number or a percentage string")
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
