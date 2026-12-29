package profile

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// ProfileProblem is one structural problem found while validating a voice profile
// profile. Field is a dotted path into the profile (e.g.
// "style.prohibited_patterns[0].regex"); Message explains the problem. Field is
// empty for whole-profile problems (e.g. an empty document).
type ProfileProblem struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	// Warning marks a problem that does not make the profile unusable.
	//
	// Everything here used to be fatal, which forced a choice between refusing
	// a profile and saying nothing about it. Tone needs the third answer: an
	// unfamiliar register is a description the guide passes through, worth
	// mentioning and never worth refusing over.
	Warning bool `json:"warning,omitempty"`
	// Code names the kind of warning, one of the Code constants, so a program
	// can tell one warning from another without reading Message. A problem that
	// blocks the profile carries none.
	Code string `json:"code,omitempty"`
}

// Blocking returns the problems that make a profile unusable, dropping the
// advisory ones. A gate calls this; a report shows everything.
func Blocking(probs []ProfileProblem) []ProfileProblem {
	out := make([]ProfileProblem, 0, len(probs))
	for _, p := range probs {
		if !p.Warning {
			out = append(out, p)
		}
	}
	return out
}

// Advisory returns the problems that leave a profile usable, dropping the ones
// that block it. A check reports these as warnings.
func Advisory(probs []ProfileProblem) []ProfileProblem {
	out := make([]ProfileProblem, 0, len(probs))
	for _, p := range probs {
		if p.Warning {
			out = append(out, p)
		}
	}
	return out
}

// The codes a warning carries. A check passes them on in its report, where a
// program branches on them.
const (
	// CodeUnknownKey is a key the profile model does not define, which the
	// lenient load ignores. See UnknownKeys.
	CodeUnknownKey = "voice.unknown_key"
	// CodeUnfamiliarValue is a tone value outside the usual set, kept and
	// rendered into the voice guide as written.
	CodeUnfamiliarValue = "voice.unfamiliar_value"
	// CodeOverrideDropsPattern is a base style pattern that stops applying where
	// a channel or persona supplies its own style.
	CodeOverrideDropsPattern = "voice.override_drops_pattern"
	// CodeOverrideDropsCommentRules is the profile's comment limits stopping
	// where a channel or persona supplies its own style without them.
	CodeOverrideDropsCommentRules = "voice.override_drops_comment_rules"
)

// Valid enum value sets for the constrained string fields. These mirror the
// documented values on the VoiceProfile sub-structs; validation only flags a
// non-empty value that is not in the set, so an omitted field is always allowed.
var (
	validFormality      = []string{"casual", "neutral", "formal", "technical"}
	validEmotion        = []string{"warm", "neutral", "authoritative"}
	validHumor          = []string{"none", "light", "frequent"}
	validSentenceLength = []string{"short", "medium", "varied"}
	validPersonPOV      = []string{"first_plural", "second", "third"}
	validContractions   = []string{"always", "sometimes", "never"}
	validCategory       = []string{"tone", "style", "vocabulary"}
)

// ValidateProfile checks a VoiceProfile for structural problems and returns one
// ProfileProblem per issue (empty when the profile is structurally sound). It is
// the semantic half of `kapi voice validate`: the loader catches YAML syntax and
// unknown-field errors, ValidateProfile catches missing required fields, invalid
// enum values, uncompilable regex patterns, and empty term/example entries.
//
// Only `name` is required; every other field is optional, so an otherwise empty
// profile with just a name validates. The same rules govern standalone
// profile.yaml files, the embedded starter packs, and store-backed profiles.
func ValidateProfile(p *VoiceProfile) []ProfileProblem {
	var probs []ProfileProblem
	add := func(field, msg string) {
		probs = append(probs, ProfileProblem{Field: field, Message: msg})
	}
	warn := func(code, field, msg string) {
		probs = append(probs, ProfileProblem{Field: field, Message: msg, Warning: true, Code: code})
	}

	if p == nil {
		add("", "profile is empty")
		return probs
	}

	if strings.TrimSpace(p.Name) == "" {
		add("name", "name is required")
	}

	probs = append(probs, validateConstraints(p)...)
	probs = append(probs, validatePresentationOverrides(p)...)
	probs = append(probs, validateCommentOverrides(p)...)
	validateAllCommentRules(add, p)

	// MinScore is an optional 0–100 bar; 0 means "use the default".
	if p.MinScore < 0 || p.MinScore > 100 {
		add("min_score", fmt.Sprintf("min_score must be between 0 and 100 (got %d)", p.MinScore))
	}

	// Tone enums (each optional; a non-empty value must be in range).
	// Tone is described, not enumerated.
	//
	// These were closed sets, and a profile naming a register outside them was
	// REFUSED. kapi inferred "calm and matter-of-fact; enthusiasm reserved for
	// genuinely good news" from ripgrep's own documentation, and the profile
	// would not load until that was squashed to `neutral` — discarding exactly
	// what distinguished the voice. Moved into free-text guidelines it worked,
	// which shows the enum carried nothing the prose could not.
	//
	// The research agrees from the other side: Wikipedia lists formality among
	// the INEFFECTIVE indicators of machine writing, and register instruction
	// has been measured not to move a model's output. A longer list of labels
	// makes the description longer without making it a demonstration. See #2242.
	noteEnum(warn, "tone.formality", p.Tone.Formality, validFormality)
	noteEnum(warn, "tone.emotion", p.Tone.Emotion, validEmotion)
	noteEnum(warn, "tone.humor", p.Tone.Humor, validHumor)

	// Style enums stay closed. Unlike tone these are read by code — active_voice
	// and person_pov are what the offline check evaluates — so an unrecognised
	// value is a rule that silently does nothing rather than a description that
	// reaches the model.
	checkEnum(add, "style.sentence_length", p.Style.SentenceLength, validSentenceLength)
	checkEnum(add, "style.person_pov", p.Style.PersonPOV, validPersonPOV)
	checkEnum(add, "style.contractions", p.Style.Contractions, validContractions)

	// Style patterns: regex must compile, severity must be in range.
	validatePatterns(add, "style.prohibited_patterns", p.Style.ProhibitedPatterns)
	validatePatterns(add, "style.required_patterns", p.Style.RequiredPatterns)

	// What the profile sets for a language has the values of the fields it
	// replaces there.
	for _, loc := range slices.Sorted(maps.Keys(p.Locales)) {
		o, base := p.Locales[loc], "locales."+string(loc)
		noteEnum(warn, base+".formality", o.Formality, validFormality)
		noteEnum(warn, base+".humor", o.Humor, validHumor)
		noteEnum(warn, base+".person_pov", o.PersonPOV, validPersonPOV)
		checkEnum(add, base+".sentence_length", o.SentenceLength, validSentenceLength)
		checkEnum(add, base+".contractions", o.Contractions, validContractions)
		validatePatterns(add, base+".prohibited_patterns", o.ProhibitedPatterns)
		validatePatterns(add, base+".required_patterns", o.RequiredPatterns)
	}

	// The word rules a voice file carries: each names a term, a preferred
	// form, or both.
	validateTerms(add, "terms", p.CarriedTerms().Rules)
	for i, t := range p.CarriedTerms().Rules {
		if t.PartOfSpeech != "" && check.ComparedPartOfSpeech(t.PartOfSpeech) == "" {
			warn(CodeUnfamiliarValue, fmt.Sprintf("terms[%d].part_of_speech", i), fmt.Sprintf("%q is not compared by the grammar check (%s), "+
				"so the rule is applied to every part of speech.", t.PartOfSpeech, strings.Join(check.PartsOfSpeech, ", ")))
		}
	}

	// Examples: before/after carry the transformation; category is optional.
	for i, ex := range p.Examples {
		base := fmt.Sprintf("examples[%d]", i)
		if strings.TrimSpace(ex.Before) == "" {
			add(base+".before", "example before text is empty")
		}
		if strings.TrimSpace(ex.After) == "" {
			add(base+".after", "example after text is empty")
		}
		checkEnum(add, base+".category", ex.Category, validCategory)
	}

	return probs
}

// checkEnum adds a problem when value is non-empty and not one of allowed. An
// empty value is always accepted (the field is optional and falls back to a
// profile-wide default).
func checkEnum(add func(field, msg string), field, value string, allowed []string) {
	if value == "" {
		return
	}
	if slices.Contains(allowed, value) {
		return
	}
	add(field, fmt.Sprintf("unknown value %q (expected one of: %s)", value, strings.Join(allowed, ", ")))
}

// noteEnum mentions a value outside the known set without refusing it.
//
// The known values still mean what they meant, and anything else is prose the
// guide renders as written.
func noteEnum(warn func(code, field, msg string), field, value string, valid []string) {
	if value == "" || slices.Contains(valid, value) {
		return
	}
	warn(CodeUnfamiliarValue, field, fmt.Sprintf("%q is not one of the usual values (%s). It is kept and rendered "+
		"into the voice guide as written.", value, strings.Join(valid, ", ")))
}

// validatePatterns checks a list of regex-based style patterns: the regex must
// be non-empty and compilable, and any severity must be a known level.
// validatePatternRule checks what a rate and a scope have to mean to be worth
// writing down.
func validatePatternRule(add func(field, msg string), base string, pat Pattern) {
	if r := pat.Rate; r != nil {
		if r.Max <= 0 {
			add(base+".rate.max", "a rate of zero is the same as having no rate: "+
				"leave `rate` out to forbid the pattern outright")
		}
		if r.Per < 0 {
			add(base+".rate.per_words", "per_words cannot be negative")
		}
	}
	switch pat.Scope {
	case "", ScopeProse, ScopeCode, ScopeHeading:
	default:
		add(base+".scope", fmt.Sprintf("unknown scope %q (expected one of: %s, %s, %s, "+
			"or omit it to match everywhere)", pat.Scope, ScopeProse, ScopeCode, ScopeHeading))
	}
}

func validatePatterns(add func(field, msg string), base string, patterns []Pattern) {
	for i, pat := range patterns {
		f := fmt.Sprintf("%s[%d]", base, i)
		switch {
		case strings.TrimSpace(pat.Regex) == "":
			add(f+".regex", "pattern regex is empty")
		default:
			if _, err := regexp.Compile(pat.Regex); err != nil {
				add(f+".regex", fmt.Sprintf("invalid regex %q: %v", pat.Regex, err))
			}
		}
		validatePatternRule(add, f, pat)
		if src := strings.TrimSpace(pat.NotAfter); src != "" {
			if _, err := regexp.Compile(src); err != nil {
				add(f+".not_after", fmt.Sprintf("invalid regex %q: %v", pat.NotAfter, err))
			}
		}
	}
}

// validateTerms checks a list of word rules: each names the term it rejects,
// the form to use, or both. A rule may reject a term and name no replacement
// ("avoid this word").
func validateTerms(add func(field, msg string), base string, terms []TermRule) {
	for i, t := range terms {
		f := fmt.Sprintf("%s[%d]", base, i)
		if strings.TrimSpace(t.Term) == "" && strings.TrimSpace(t.Replacement) == "" {
			add(f+".term", "the rule has neither a term to avoid nor a replacement to use")
		}
	}
}

// FieldValueSet is the values a constrained field accepts, and what happens to
// one outside them.
type FieldValueSet struct {
	Values []string `json:"values"`
	// Open is true when a value outside Values is kept and rendered rather than
	// refused. Tone is described, not enumerated: a register the list does not
	// name is what distinguishes one voice from another, and squashing it to the
	// nearest label discards exactly that.
	Open bool `json:"open"`
}

// FieldValues returns the value sets ValidateProfile applies, keyed by the field
// path a ProfileProblem names.
//
// An editor offering these cannot drift from what validation accepts, because
// both read the same slices. `severity`, `scope` and `part_of_speech` are keyed
// bare: they apply to every rule and pattern rather than to one path.
func FieldValues() map[string]FieldValueSet {
	return map[string]FieldValueSet{
		"tone.formality":        {Values: slices.Clone(validFormality), Open: true},
		"tone.emotion":          {Values: slices.Clone(validEmotion), Open: true},
		"tone.humor":            {Values: slices.Clone(validHumor), Open: true},
		"style.sentence_length": {Values: slices.Clone(validSentenceLength)},
		"style.person_pov":      {Values: slices.Clone(validPersonPOV)},
		"style.contractions":    {Values: slices.Clone(validContractions)},
		"examples.category":     {Values: slices.Clone(validCategory)},
		"scope":                 {Values: []string{ScopeProse, ScopeCode, ScopeHeading}},
		"part_of_speech":        {Values: slices.Clone(check.PartsOfSpeech), Open: true},
	}
}

// validatePresentationOverrides warns where a channel or persona supplies its
// own style and drops one of the base profile's patterns, or the patterns of a
// language, with it.
//
// The replacement itself is deliberate. Tone and style are presentation, and an
// audience is entitled to set its own, which is why ResolveProfile assigns the
// whole struct. A rule that must hold whatever the audience belongs under
// constraints:, which resolution never replaces and which carries a scope, a
// source and its exceptions. Every constraint finding fails, though, so the
// warning also names the route that lets a pattern report: restating it in
// each override's style, where it fails only when marked `fails: true`.
//
// What has no signal today is the mistake in between: an author states a
// mandatory rule as a style pattern, declares an audience, and never learns
// that the rule stopped applying there. The audience sample lost a safety rule
// exactly that way, and a coverage lab found it rather than a check. A pattern
// the profile also states as a constraint is not reported, because that author
// has already done the right thing.
func validatePresentationOverrides(p *VoiceProfile) []ProfileProblem {
	base := map[string]Pattern{}
	for _, pat := range p.Style.ProhibitedPatterns {
		base[pat.Regex] = pat
	}
	for _, pat := range p.Style.RequiredPatterns {
		base[pat.Regex] = pat
	}
	// A language's patterns stop applying with the base ones.
	var languages []model.LocaleID
	for _, loc := range slices.Sorted(maps.Keys(p.Locales)) {
		if o := p.Locales[loc]; len(o.ProhibitedPatterns)+len(o.RequiredPatterns) > 0 {
			languages = append(languages, loc)
		}
	}
	if len(base) == 0 && len(languages) == 0 {
		return nil
	}

	constrained := map[string]bool{}
	for _, c := range p.Constraints {
		if c.Regex != "" {
			constrained[c.Regex] = true
		}
	}

	var probs []ProfileProblem
	report := func(field, kind, name string, style *StyleRules) {
		if style == nil {
			return
		}
		kept := map[string]bool{}
		for _, pat := range style.ProhibitedPatterns {
			kept[pat.Regex] = true
		}
		for _, pat := range style.RequiredPatterns {
			kept[pat.Regex] = true
		}
		for _, regex := range sortedKeys(base) {
			if kept[regex] || constrained[regex] {
				continue
			}
			probs = append(probs, ProfileProblem{
				Field: field,
				Message: fmt.Sprintf(
					"%s %q supplies its own style, so the base pattern %q does not apply there. "+
						"Either state it under constraints: if it must apply to every audience "+
						"(a constraint's pattern always fails a check), or restate it in the style of each %s "+
						"that sets one, where it reports unless it is marked `fails: true`.",
					kind, name, regex, kind,
				),
				Warning: true,
				Code:    CodeOverrideDropsPattern,
			})
		}
		for _, loc := range languages {
			probs = append(probs, ProfileProblem{
				Field: field,
				Message: fmt.Sprintf(
					"%s %q supplies its own style, so the patterns of locales.%s do not apply there. "+
						"State one under constraints:, with the language in its scope, if it must apply to every audience "+
						"(a constraint's pattern always fails a check).",
					kind, name, loc,
				),
				Warning: true,
				Code:    CodeOverrideDropsPattern,
			})
		}
	}

	for _, name := range sortedKeys(p.Channels) {
		o := p.Channels[name]
		report("channels."+name+".style", "channel", name, o.Style)
	}
	for _, name := range sortedKeys(p.Personas) {
		o := p.Personas[name]
		report("personas."+name+".style", "persona", name, o.Style)
	}
	return probs
}

// sortedKeys keeps the reported problems in a stable order whatever the map
// iteration gives.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
