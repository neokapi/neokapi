package profile

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
)

// Span rules.
//
// A span fact (model.SpanFact) records the language or the role of some words
// inside a block. A keep_span constraint on the voice profile bound at the
// block's point names which of those spans a translation keeps as the source
// writes them: a legal passage, a product name, a quotation in another
// language. The constraint resolves with the profile, at the point, and its
// scope and exceptions narrow it to a language, a channel or a persona like
// any other constraint.

// SpanLanguageOther is the language selector for a span in any language other
// than the block's source language.
const SpanLanguageOther = "other"

// CategorySpanChanged is the finding category for a translation that does not
// keep a span a keep_span constraint holds.
const CategorySpanChanged = "span-changed"

// SpanSelector picks spans by their facts. Exactly one of Role and Language
// is set.
type SpanSelector struct {
	// Role picks the spans that play this role (model.SpanRoles).
	Role model.SpanRole `json:"role,omitempty" yaml:"role,omitempty"`
	// Language picks the spans written in this language: a BCP 47 tag, which
	// also picks its regional variants ("fr" picks "fr-CA"), or "other" for
	// any language but the block's source language.
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
}

// problem says what is wrong with a keep_span constraint's selector, "" when
// nothing is.
func (s *SpanSelector) problem() string {
	switch {
	case s == nil:
		return "keep_span requires a span with a role or a language"
	case s.Role != "" && s.Language != "":
		return "span names a role or a language, not both"
	case s.Role != "":
		if !model.ValidSpanRole(s.Role) {
			roles := make([]string, len(model.SpanRoles))
			for i, r := range model.SpanRoles {
				roles[i] = string(r)
			}
			return fmt.Sprintf("span.role %q is not one of %s", s.Role, strings.Join(roles, ", "))
		}
	case s.Language == SpanLanguageOther:
	case s.Language != "":
		if _, err := locale.Canonical(s.Language); err != nil {
			return "span.language: " + err.Error()
		}
	default:
		return "keep_span requires a span with a role or a language"
	}
	return ""
}

// String names the spans the selector picks, for a guide line or a message.
func (s *SpanSelector) String() string {
	switch {
	case s == nil:
		return "no spans"
	case s.Role != "":
		return strings.ReplaceAll(string(s.Role), "_", " ") + " spans"
	case s.Language == SpanLanguageOther:
		return "spans in another language"
	default:
		return "spans in " + s.Language
	}
}

// Picks reports whether the selector picks a span fact on a block whose source
// language is source.
func (s *SpanSelector) Picks(f model.SpanFact, source model.LocaleID) bool {
	switch {
	case s == nil:
		return false
	case s.Role != "":
		return f.Role == s.Role
	case f.Language == "":
		return false
	case s.Language == SpanLanguageOther:
		return primaryLanguage(f.Language) != primaryLanguage(string(source))
	default:
		want := strings.ToLower(string(locale.Normalize(model.LocaleID(s.Language))))
		got := strings.ToLower(string(locale.Normalize(model.LocaleID(f.Language))))
		return got == want || strings.HasPrefix(got, want+"-")
	}
}

// primaryLanguage is a tag's language subtag, lower case.
func primaryLanguage(tag string) string {
	norm := strings.ToLower(string(locale.Normalize(model.LocaleID(tag))))
	lang, _, _ := strings.Cut(norm, "-")
	return lang
}

// AtLocale returns the profile with its constraints resolved for a text in
// loc, keeping the channel and persona it was resolved for. A check of a
// translation reads a profile resolved at the source through it, so a
// constraint scoped to the target language applies.
func (p *VoiceProfile) AtLocale(loc model.LocaleID) *VoiceProfile {
	if p == nil {
		return nil
	}
	cp := *p
	cp.constraintScope.Locale = loc
	return &cp
}

// KeepSpanRules returns the keep_span constraints that apply at the point the
// profile was resolved for.
func KeepSpanRules(p *VoiceProfile) []Constraint {
	var out []Constraint
	for _, r := range ConstraintResolutions(p) {
		if r.Status == "applicable" && r.Constraint.Kind == ConstraintKeepSpan && r.Constraint.Span.problem() == "" {
			out = append(out, r.Constraint)
		}
	}
	return out
}

// SpanRuleFindings holds a block's translation in loc to the keep_span rules
// in force: every span a rule picks must appear in the translation as the
// source writes it. p is the profile resolved for the translation
// (AtLocale). A block with no translation in loc, no span facts or no rule
// owes nothing. Each finding fails: a constraint holds for every audience.
func SpanRuleFindings(p *VoiceProfile, b *model.Block, source, loc model.LocaleID) []check.Finding {
	if b == nil || !b.HasTarget(loc) {
		return nil
	}
	rules := KeepSpanRules(p)
	if len(rules) == 0 {
		return nil
	}
	facts := b.SpanFacts()
	if len(facts) == 0 {
		return nil
	}
	runs := b.SourceRuns()
	target := b.TargetText(loc)
	// Where a span is found in the translation (inside the paired code of the
	// same id, or as its own words), the words found there are what it kept.
	targetRuns := b.TargetRuns(loc)
	found := map[[2]model.RunPos]string{}
	for _, a := range b.AlignSpanFacts(loc) {
		found[[2]model.RunPos{a.Source.Range.Start, a.Source.Range.End}] = strings.TrimSpace(model.RunsText(a.Target.ExtractRuns(targetRuns)))
	}
	var out []check.Finding
	// A language fact and a role fact can cover the same words: report them once.
	reported := map[[2]model.RunPos]bool{}
	for _, f := range facts {
		text := strings.TrimSpace(f.Text(runs))
		at := [2]model.RunPos{f.Range.Start, f.Range.End}
		if text == "" || reported[at] {
			continue
		}
		for _, c := range rules {
			if !c.Span.Picks(f, source) {
				continue
			}
			kept := strings.Contains(target, text)
			if got, ok := found[at]; ok {
				kept = got == text
			}
			if kept {
				continue
			}
			reported[at] = true
			out = append(out, check.Finding{
				Category:     CategorySpanChanged,
				Fails:        true,
				Message:      fmt.Sprintf("The translation does not keep %q as written. %s", text, c.Statement),
				Suggestion:   text,
				Position:     f.Range,
				OriginalText: text,
				Metadata: map[string]string{
					"constraint_id":      c.ID,
					"constraint_version": strconv.Itoa(c.Version),
					"constraint_source":  c.Source,
					"span":               c.Span.String(),
				},
			})
			break
		}
	}
	return out
}

// SpanRuleCanary is a block the first keep_span rule in force picks a span on,
// with a translation in loc that drops the span's words, so a check can prove
// it reports what the rule holds. nil when no rule is in force.
func SpanRuleCanary(p *VoiceProfile, source, loc model.LocaleID) *model.Block {
	rules := KeepSpanRules(p)
	if len(rules) == 0 {
		return nil
	}
	b := check.CanaryBlock("")
	b.SetSourceRuns([]model.Run{
		{Text: &model.TextRun{Text: "See "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt", Data: "<span>"}},
		{Text: &model.TextRun{Text: "Qzxv Wplk"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt", Data: "</span>"}},
	})
	inner := model.SpanAnchor(model.RunPos{Run: 2}, model.RunPos{Run: 3})
	switch sel := rules[0].Span; {
	case sel.Role != "":
		b.MarkSpanRole(inner, sel.Role)
	case sel.Language != SpanLanguageOther:
		b.MarkSpanLanguage(inner, sel.Language)
	case primaryLanguage(string(source)) == "la":
		b.MarkSpanLanguage(inner, "fr")
	default:
		b.MarkSpanLanguage(inner, "la")
	}
	b.SetTargetText(loc, "See it")
	return b
}

// InOtherLanguage reports the language of the span fact on b's source that
// holds pos wholly and is written in a language other than source (a
// different primary language), or false when no such span holds it. A rule
// written for the source language does not apply to those words: an English
// voice pattern says nothing about a French quotation. A position that covers
// no range (a finding about the whole block) is never inside a span.
func InOtherLanguage(b *model.Block, pos model.Anchor, source model.LocaleID) (string, bool) {
	if b == nil || pos.Kind != model.AnchorRange || len(pos.Path) > 0 {
		return "", false
	}
	runs := b.SourceRuns()
	start, end := pos.TextSpan(runs)
	if end <= start {
		return "", false
	}
	want := primaryLanguage(string(source))
	for _, f := range b.SpanFacts() {
		if f.Language == "" || len(f.Range.Path) > 0 || primaryLanguage(f.Language) == want {
			continue
		}
		if s, e := f.Range.TextSpan(runs); s <= start && end <= e {
			return f.Language, true
		}
	}
	return "", false
}
