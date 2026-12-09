// Package surface holds surface profiles: descriptions of the environment a
// text is rendered in, such as a phone screen, a watch face, a notification or
// a voice assistant.
//
// A recipe declares surface profiles under its top-level `surfaces:` key and
// binds one at a point by id: a channel's `surface:`, a profile's `surface:`
// or `defaults.surface` (core/project). A profile states the form factor and
// the modality, and per slot kind (button, heading, notification-title, ...)
// how much text such a slot typically holds. That guidance reports when a text
// runs past it and fails only when a person marks the slot `fails: true`, the
// same strength rule a tone rule follows. Hard limits come from the slot
// itself, never from here (core/constraint).
//
// No surface profile ships with kapi, and none of its numbers have defaults: a
// project writes the numbers its own design holds.
package surface

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The modalities a text reaches its reader through.
const (
	ModalityScreen       = "screen"
	ModalityNotification = "notification"
	ModalitySpeech       = "speech"
)

// Modalities lists the modalities a surface or a channel may name.
func Modalities() []string {
	return []string{ModalityScreen, ModalityNotification, ModalitySpeech}
}

// FormFactors lists the conventional form factors. The category is open: a
// project may name another slug, and these are what a reader expects to find.
func FormFactors() []string {
	return []string{"phone", "tablet", "desktop", "watch", "tv"}
}

// SlotKinds lists the conventional slot kinds. The category is open, like
// FormFactors: a surface profile may give guidance for any slug.
func SlotKinds() []string {
	return []string{"button", "tab", "label", "heading", "title", "toast", "notification-title", "body"}
}

// slugPattern is the shape of an id, a form factor and a slot kind.
var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// IsSlug reports whether s has the shape of a surface id, a form factor or a
// slot kind: lowercase letters, digits and hyphens, starting with a letter.
func IsSlug(s string) bool { return slugPattern.MatchString(s) }

// Profile describes one rendering environment.
type Profile struct {
	// ID is the name the profile is bound by: its key under `surfaces:`.
	ID string `yaml:"-" json:"id"`
	// Name is an optional display name.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	// FormFactor is the device class the surface renders on: phone, tablet,
	// desktop, watch, tv, or another slug.
	FormFactor string `yaml:"form_factor,omitempty" json:"form_factor,omitempty"`
	// Modality is how text reaches its reader on this surface: screen,
	// notification or speech.
	Modality string `yaml:"modality,omitempty" json:"modality,omitempty"`
	// WordsPerMinute is the speaking rate a speech surface reads at. It turns
	// a slot's MaxSeconds into a word count the check can measure; zero
	// leaves MaxSeconds to the translate prompt alone.
	WordsPerMinute int `yaml:"words_per_minute,omitempty" json:"words_per_minute,omitempty"`
	// Slots is the guidance per slot kind.
	Slots map[string]Slot `yaml:"slots,omitempty" json:"slots,omitempty"`
	// Measure describes how the surface renders text, for a measurement of
	// rendered fit. nil when the profile states no rendering.
	Measure *Measure `yaml:"measure,omitempty" json:"measure,omitempty"`
}

// Slot is the guidance for one slot kind on a surface: how much text such a
// slot typically holds. A screen counts characters and lines; a speech surface
// counts words or seconds.
type Slot struct {
	// MaxChars is the typical most characters, as Unicode code points.
	MaxChars int `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	// MaxLines is the typical most lines.
	MaxLines int `yaml:"max_lines,omitempty" json:"max_lines,omitempty"`
	// MaxWords is the typical most words, for speech.
	MaxWords int `yaml:"max_words,omitempty" json:"max_words,omitempty"`
	// MaxSeconds is the typical longest spoken duration, for speech.
	MaxSeconds float64 `yaml:"max_seconds,omitempty" json:"max_seconds,omitempty"`
	// Fails makes a text over this guidance fail the check. Unset, it
	// reports.
	Fails bool `yaml:"fails,omitempty" json:"fails,omitempty"`
	// Advisory keeps the guidance reporting even when Fails is set.
	Advisory bool `yaml:"advisory,omitempty" json:"advisory,omitempty"`
}

// FailsCheck reports whether a text over this guidance fails the check: a
// person marked it `fails: true` and did not also mark it `advisory: true`.
func (s Slot) FailsCheck() bool { return s.Fails && !s.Advisory }

// IsZero reports whether the slot gives no guidance.
func (s Slot) IsZero() bool {
	return s.MaxChars == 0 && s.MaxLines == 0 && s.MaxWords == 0 && s.MaxSeconds == 0
}

// Measure is how a surface renders text: the width a line has and the font it
// is set in. It is the input to a measurement of rendered fit, which a
// Measurer performs.
type Measure struct {
	// WidthPx is the width a line of text has, in CSS pixels.
	WidthPx int `yaml:"width_px,omitempty" json:"width_px,omitempty"`
	// FontFamily names the font text is set in.
	FontFamily string `yaml:"font_family,omitempty" json:"font_family,omitempty"`
	// FontSize is the font size, in CSS pixels.
	FontSize float64 `yaml:"font_size,omitempty" json:"font_size,omitempty"`
}

// Measurer measures how text renders on a surface: the lines it wraps to at
// the surface's width and font. It is the extension point for rendered-fit
// checks. core/surface/fit registers one; without it, a line limit is
// counted in line breaks.
type Measurer interface {
	// Lines returns how many lines text wraps to under m.
	Lines(text string, m Measure) (int, error)
}

var measurer Measurer

// RegisterMeasurer installs the measurer rendered-fit checks use. A later
// call replaces an earlier one.
func RegisterMeasurer(m Measurer) { measurer = m }

// RegisteredMeasurer returns the installed measurer, nil when none is.
func RegisteredMeasurer() Measurer { return measurer }

// Slot returns the guidance for a slot kind, and whether the profile gives
// any. A nil profile gives none.
func (p *Profile) Slot(kind string) (Slot, bool) {
	if p == nil || kind == "" {
		return Slot{}, false
	}
	s, ok := p.Slots[kind]
	return s, ok && !s.IsZero()
}

// Kinds returns the slot kinds the profile gives guidance for, sorted.
func (p *Profile) Kinds() []string {
	if p == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(p.Slots))
}

// Clone returns a deep copy of p.
func (p *Profile) Clone() *Profile {
	if p == nil {
		return nil
	}
	c := *p
	c.Slots = maps.Clone(p.Slots)
	if p.Measure != nil {
		m := *p.Measure
		c.Measure = &m
	}
	return &c
}

// Digest renders the profile's guidance as canonical text, for a
// fingerprint: the same guidance gives the same text, and any change to a
// number, a strength, the modality, the speaking rate or the measure changes
// it. Empty for a nil profile.
func (p *Profile) Digest() string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|%d", p.ID, p.FormFactor, p.Modality, p.WordsPerMinute)
	for _, kind := range p.Kinds() {
		s := p.Slots[kind]
		fmt.Fprintf(&b, "|%s=%d/%d/%d/%g/%t", kind, s.MaxChars, s.MaxLines, s.MaxWords, s.MaxSeconds, s.FailsCheck())
	}
	if m := p.Measure; m != nil {
		fmt.Fprintf(&b, "|measure=%d/%s/%g", m.WidthPx, m.FontFamily, m.FontSize)
	}
	return b.String()
}

// Validate reports the first value in p a recipe may not write. field names
// the recipe key (`surfaces.phone`), so the error points at the line to fix.
func (p *Profile) Validate(field string) error {
	if p == nil {
		return nil
	}
	if p.FormFactor != "" && !IsSlug(p.FormFactor) {
		return fmt.Errorf("%s.form_factor: %q is not a slug (such as %s)", field, p.FormFactor, strings.Join(FormFactors(), ", "))
	}
	if p.Modality != "" && !slices.Contains(Modalities(), p.Modality) {
		return fmt.Errorf("%s.modality: %q is not one of %s", field, p.Modality, strings.Join(Modalities(), ", "))
	}
	if p.WordsPerMinute < 0 {
		return fmt.Errorf("%s.words_per_minute: %d is negative", field, p.WordsPerMinute)
	}
	for _, kind := range p.Kinds() {
		s := p.Slots[kind]
		at := fmt.Sprintf("%s.slots.%s", field, kind)
		switch {
		case !IsSlug(kind):
			return fmt.Errorf("%s.slots: %q is not a slot kind (a slug such as %s)", field, kind, strings.Join(SlotKinds(), ", "))
		case s.MaxChars < 0, s.MaxLines < 0, s.MaxWords < 0, s.MaxSeconds < 0:
			return fmt.Errorf("%s: a limit is negative", at)
		case s.IsZero():
			return fmt.Errorf("%s: give at least one of max_chars, max_lines, max_words or max_seconds", at)
		}
	}
	if m := p.Measure; m != nil && (m.WidthPx < 0 || m.FontSize < 0) {
		return fmt.Errorf("%s.measure: a size is negative", field)
	}
	return nil
}

// KindFromKey reads a slot kind from a block's key, for a format that names
// its messages by kind (`button.save`, `buttons/save`, `heading_intro`). Only
// a kind the profile gives guidance for is read, so a key whose first segment
// happens to be a word is not taken for a kind nobody declared. A plural first
// segment reads as its singular. Empty when the key names no declared kind.
func (p *Profile) KindFromKey(key string) string {
	if p == nil || key == "" {
		return ""
	}
	i := strings.IndexAny(key, "./_:")
	if i <= 0 {
		return ""
	}
	head := strings.ToLower(key[:i])
	for _, cand := range []string{head, strings.TrimSuffix(head, "s")} {
		if _, ok := p.Slot(cand); ok {
			return cand
		}
	}
	return ""
}
