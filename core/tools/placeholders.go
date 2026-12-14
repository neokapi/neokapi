package tools

import (
	"fmt"
	"regexp"
	"sort"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/icu"
	"github.com/neokapi/neokapi/core/model"
)

// placeholderDelta is one placeholder whose presence differs between a source
// string and its translation.
//
// SourceCount and TargetCount carry occurrence counts when the comparison was
// by count. Counted is false where the comparison was by presence: inside an
// ICU plural or select, how many times a placeholder occurs is a property of
// the language (Norwegian writes two branches where Polish writes four), so
// only whether it survived at all can be asked.
type placeholderDelta struct {
	Token       string
	SourceCount int
	TargetCount int
	Counted     bool
}

// missingMessage is the finding text for a placeholder the translation dropped.
func (d placeholderDelta) missingMessage(locale model.LocaleID) string {
	if d.Counted {
		return fmt.Sprintf("Placeholder %s is missing from the %s target (source %d×, target %d×)",
			d.Token, locale, d.SourceCount, d.TargetCount)
	}
	return fmt.Sprintf("Placeholder %s is missing from the %s target", d.Token, locale)
}

// extraMessage is the finding text for a placeholder the translation invented.
func (d placeholderDelta) extraMessage(locale model.LocaleID) string {
	if d.Counted {
		return fmt.Sprintf("Placeholder %s appears more often in the %s target than in the source (source %d×, target %d×)",
			d.Token, locale, d.SourceCount, d.TargetCount)
	}
	return fmt.Sprintf("Placeholder %s appears in the %s target but not the source", d.Token, locale)
}

// comparePlaceholders reports the interpolation placeholders a translation
// dropped and, when flag_extra is set, the ones it invented.
//
// When either side is an ICU message that chooses between sub-messages (a
// plural, select or selectordinal), the comparison is structural: what a
// translation owes is the argument name, the picker keyword and offset, the #
// a plural formats, and every simple argument. The sub-message text is what a
// translator writes, and the set of categories is what the target language
// requires, so neither is compared. A translation may open a picker on an
// argument its flat source holds as a plain placeholder (see madePickers),
// and still owes every other token. Every other string keeps the literal
// comparison, which is the right one for the interpolation styles ICU does not
// describe.
func comparePlaceholders(source, target string, flagExtra bool) (missing, extra []placeholderDelta) {
	if src, tgt, ok := icuPickerTokens(source, target); ok {
		return compareICUPlaceholders(src, tgt, source, target, flagExtra)
	}
	return compareLiteralPlaceholders(source, target, flagExtra)
}

// icuPickerTokens parses both sides as ICU MessageFormat, and reports ok only
// when both parse and at least one of them carries a picker. A message with no
// picker gains nothing from the structural comparison and would lose the
// non-ICU styles the literal comparison covers.
func icuPickerTokens(source, target string) (src, tgt icu.Tokens, ok bool) {
	src, err := icu.PlaceholderTokens(source)
	if err != nil {
		return src, tgt, false
	}
	tgt, err = icu.PlaceholderTokens(target)
	if err != nil {
		return src, tgt, false
	}
	return src, tgt, src.Picker || tgt.Picker
}

func compareICUPlaceholders(src, tgt icu.Tokens, source, target string, flagExtra bool) (missing, extra []placeholderDelta) {
	made, picked, counts := madePickers(src, tgt)
	// The frame the picker sits in is compared by count: an occurrence dropped
	// there is an occurrence lost. The argument a translation made a picker on
	// is carried by the picker's head, and the picker's branches carry the
	// rest of the flat source, so there each other token is owed by presence.
	for _, tok := range sortedKeys(src.Frame) {
		if picked[tok] || (len(made) > 0 && tgt.Inner[tok]) {
			continue
		}
		if n := tgt.Frame[tok]; n < src.Frame[tok] {
			missing = append(missing, placeholderDelta{
				Token: tok, SourceCount: src.Frame[tok], TargetCount: n, Counted: true,
			})
		}
	}
	// What appears inside a sub-message is compared by presence, and a token
	// that moved between the frame and a sub-message has not been lost.
	for _, tok := range sortedKeys(src.Inner) {
		if !tgt.Inner[tok] && tgt.Frame[tok] == 0 {
			missing = append(missing, placeholderDelta{Token: tok})
		}
	}
	// Placeholders from other interpolation styles are text as far as ICU is
	// concerned, and a sub-message may hold one. They are compared by presence
	// for the same reason the inner tokens are.
	srcOther := countMatches(check.NonBracePlaceholderToken, source)
	tgtOther := countMatches(check.NonBracePlaceholderToken, target)
	for _, tok := range sortedKeys(srcOther) {
		if tgtOther[tok] == 0 {
			missing = append(missing, placeholderDelta{Token: tok})
		}
	}

	if !flagExtra {
		return missing, nil
	}
	known := func(tok string) bool {
		return src.Frame[tok] > 0 || src.Inner[tok] || made[tok] || (tok == "#" && counts)
	}
	for _, tok := range sortedKeys(tgt.Frame) {
		if !known(tok) {
			extra = append(extra, placeholderDelta{Token: tok})
		}
	}
	for _, tok := range sortedKeys(tgt.Inner) {
		if !known(tok) {
			extra = append(extra, placeholderDelta{Token: tok})
		}
	}
	for _, tok := range sortedKeys(tgtOther) {
		if srcOther[tok] == 0 {
			extra = append(extra, placeholderDelta{Token: tok})
		}
	}
	return missing, extra
}

// madePickers finds the pickers a translation opened on an argument its flat
// source holds as a plain placeholder. A flat `{count} files` may be
// translated as `{count, plural, one {# fil} other {# filer}}` when the
// translation's language needs categories the source's did not: the editor's
// Make plural writes exactly that. made holds the head tokens, picked the
// `{arg}` tokens they carry, and counts is true when one of them formats a #.
//
// Only a flat source makes one: a source picker's head is owed as it stands.
// The same rule packages/i18n-react compile, scripts/check-derived-content.mjs
// and the pull gate's code comparison apply.
func madePickers(src, tgt icu.Tokens) (made, picked map[string]bool, counts bool) {
	made, picked = map[string]bool{}, map[string]bool{}
	if src.Picker {
		return made, picked, false
	}
	for tok, head := range tgt.Heads {
		arg := "{" + head.Arg + "}"
		if src.Frame[arg] == 0 {
			continue
		}
		made[tok] = true
		picked[arg] = true
		counts = counts || head.Counts()
	}
	return made, picked, counts
}

// compareLiteralPlaceholders compares by the narrow reading of a placeholder:
// what a program interpolates into, rather than everything that looks like
// program syntax. A braced run of prose or quoted JSON is text both sides are
// free to translate, and reporting one as dropped names a loss that did not
// happen. check.PlaceholderToken keeps the greedy reading for masking.
func compareLiteralPlaceholders(source, target string, flagExtra bool) (missing, extra []placeholderDelta) {
	srcCounts := countMatches(check.InterpolationToken, source)
	tgtCounts := countMatches(check.InterpolationToken, target)
	for _, tok := range sortedKeys(srcCounts) {
		if tgtCounts[tok] < srcCounts[tok] {
			missing = append(missing, placeholderDelta{
				Token: tok, SourceCount: srcCounts[tok], TargetCount: tgtCounts[tok], Counted: true,
			})
		}
	}
	if !flagExtra {
		return missing, nil
	}
	// A placeholder the source carries once and the target twice is an extra
	// as much as one the source never had: the program fills one slot, and the
	// second copy is a duplicated sentence or a stray token around it.
	for _, tok := range sortedKeys(tgtCounts) {
		switch n := srcCounts[tok]; {
		case n == 0:
			extra = append(extra, placeholderDelta{Token: tok})
		case tgtCounts[tok] > n:
			extra = append(extra, placeholderDelta{
				Token: tok, SourceCount: n, TargetCount: tgtCounts[tok], Counted: true,
			})
		}
	}
	return missing, extra
}

// PlaceholdersCarried reports whether a translation still carries every
// interpolation placeholder its source carries.
//
// The read-side counterpart of the check: a caller deciding whether a
// source→target pairing is worth keeping asks this rather than assembling
// findings for a reader. Only what the target *dropped* is asked about. An
// invented placeholder is a defect a check reports, but it does not make the
// pairing a translation of some other sentence.
func PlaceholdersCarried(source, target string) bool {
	missing, _ := comparePlaceholders(source, target, false)
	return len(missing) == 0
}

// PlaceholderParityProblems describes each interpolation placeholder a
// translation dropped, invented or repeated, in the words the placeholder
// check reports them in. It is empty when the translation carries exactly the
// source's placeholders. The translate tool asks it of a draft before keeping
// it, so a draft the check would fail is never stored.
func PlaceholderParityProblems(locale model.LocaleID, source, target string) []string {
	missing, extra := comparePlaceholders(source, target, true)
	var out []string
	for _, d := range missing {
		out = append(out, d.missingMessage(locale))
	}
	for _, d := range extra {
		out = append(out, d.extraMessage(locale))
	}
	return out
}

// placeholderFindings reports the placeholder integrity of one translation as
// check findings: dropped placeholders are critical, because a program that
// interpolates into a string that lost its slot breaks where the reader is
// looking; invented ones are major.
func placeholderFindings(locale model.LocaleID, source, target string) []check.Finding {
	missing, extra := comparePlaceholders(source, target, true)
	var findings []check.Finding
	for _, d := range missing {
		findings = append(findings, check.Finding{
			Category:     "placeholder",
			Fails:        true,
			Message:      d.missingMessage(locale),
			Suggestion:   fmt.Sprintf("Keep %s in the target", d.Token),
			OriginalText: d.Token,
		})
	}
	for _, d := range extra {
		findings = append(findings, check.Finding{
			Category:     "placeholder",
			Fails:        true,
			Message:      d.extraMessage(locale),
			OriginalText: d.Token,
		})
	}
	return findings
}

func countMatches(re *regexp.Regexp, s string) map[string]int {
	counts := map[string]int{}
	for _, m := range re.FindAllString(s, -1) {
		counts[m]++
	}
	return counts
}

// sortedKeys returns a map's keys in deterministic order, so findings arrive in
// the same order on every run.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
