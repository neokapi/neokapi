package tools

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// errDraftInvalid says a model's reply failed draft validation twice, once as
// asked and once after being told what was wrong, or that the block can't take
// the translation. The reply is not kept: the
// unit stays without a new draft, and the reason is reported (FailedDrafts).
var errDraftInvalid = errors.New("the draft failed validation")

// FailedDraft is a unit whose reply failed draft validation after the
// corrective retry, or whose block can't take the translation. Nothing was
// written to its target.
type FailedDraft struct {
	BlockID string
	UnitKey string
	Reason  string
	// Place is where the unit stands in its document, set for a unit under a
	// redaction policy: its key can hold a value a rule withholds.
	Place redaction.Place
}

// Label names the unit in a message.
func (f FailedDraft) Label() string {
	if f.Place != (redaction.Place{}) {
		return f.Place.String()
	}
	return f.UnitKey
}

// draftRejection carries why a reply cannot be kept, for the corrective retry
// and for the report.
type draftRejection struct {
	reply  string
	reason string
}

func (r *draftRejection) Error() string { return r.reason }

// selfTalk matches the phrases a model uses when it reasons aloud: checking its
// own work, starting over, addressing the reader. Each is English, the language
// models reason in, and none belongs in a translation into another language.
var selfTalk = regexp.MustCompile(`(?i)(?:^|[^\pL])(` +
	`wait,|wait\.|hmm|let me|let's|i need to|i should|i will|i'll|i think|` +
	`re-?check|double-?check|re-?read|re-?examine|actually,|on second thought|` +
	`the user|the source text|the translation is|here is the translation|here's the translation|` +
	`translation:|note:` +
	`)(?:[^\pL]|$)`)

// lengthAllowance bounds a draft's length by its source's: three times the
// visible characters, plus a margin for short strings, whose translations
// vary most. A translation does not grow past that; a reply that holds the
// translation twice, or a paragraph about it, does.
func lengthAllowance(sourceRunes int) int { return 3*sourceRunes + 24 }

// validateDraft reports why reply cannot be kept as the translation of
// source, or nil. The arguments source and reply are the texts the model was
// given and returned, placeholder-tagged when the block has inline codes. The
// arguments sourceRuns and targetRuns are the block's runs and the runs the reply parses to, nil
// for a block without inline codes.
//
// A stored translation fails each of these checks anyway. None of them turns a
// usable translation away:
//
//   - Each placeholder and inline code of the source is carried exactly once,
//     with none added.
//   - The reply has no more lines than the source, so no remark or second
//     attempt is set beside the translation.
//   - Its length stays within lengthAllowance of the source.
//   - Into a language other than English, it holds no phrase of a model
//     reasoning aloud, unless the source holds that phrase.
func validateDraft(tgtLocale model.LocaleID, source, reply string, sourceRuns, targetRuns []model.Run, codes model.ModelCodes) error {
	reject := func(format string, a ...any) error {
		return &draftRejection{reply: reply, reason: fmt.Sprintf(format, a...)}
	}
	if strings.TrimSpace(reply) == "" {
		return reject("the reply is empty")
	}

	srcVisible, tgtVisible := source, reply
	if sourceRuns != nil {
		diff := model.DiffRunCodes(sourceRuns, targetRuns)
		if !diff.Balanced() {
			var parts []string
			// The reason goes back to the model, so it names each code as
			// the model was shown it.
			for _, c := range diff.MissingCodes() {
				parts = append(parts, fmt.Sprintf("%s dropped %d×", codes.Tag(c), diff.Missing[c]))
			}
			for _, c := range diff.ExtraCodes() {
				parts = append(parts, fmt.Sprintf("%s added %d×", codes.Tag(c), diff.Extra[c]))
			}
			return reject("the inline codes differ from the source: %s", strings.Join(parts, ", "))
		}
		srcVisible, tgtVisible = model.RunsText(sourceRuns), model.RunsText(targetRuns)
		if tag, ok := literalTagNotInSource(srcVisible, tgtVisible); ok {
			return reject("the reply holds a tag the source does not have: %s", tag)
		}
	}
	if problems := coretools.PlaceholderParityProblems(tgtLocale, srcVisible, tgtVisible); len(problems) > 0 {
		return reject("%s", strings.Join(problems, "; "))
	}

	if n, m := strings.Count(strings.TrimSpace(reply), "\n"), strings.Count(strings.TrimSpace(source), "\n"); n > m {
		return reject("the reply has %d line breaks where the source has %d: text outside the translation", n, m)
	}

	srcRunes, tgtRunes := utf8.RuneCountInString(srcVisible), utf8.RuneCountInString(tgtVisible)
	if limit := lengthAllowance(srcRunes); tgtRunes > limit {
		return reject("the reply is %d characters long against %d in the source", tgtRunes, srcRunes)
	}

	if !isEnglish(tgtLocale) {
		if m := selfTalk.FindStringSubmatch(tgtVisible); m != nil && !selfTalk.MatchString(srcVisible) {
			return reject("the reply holds the model's own remarks (%q), not only the translation", strings.TrimSpace(m[1]))
		}
	}
	return nil
}

// literalTagRe matches tag syntax in visible text, whole or cut short: what a
// reply holds when a tag it wrote did not parse as one of the source's codes.
var literalTagRe = regexp.MustCompile(`<x\s+id="(?:[^"]*")?`)

// literalTagNotInSource returns tag syntax the reply's visible text holds more
// often than the source's does. Documentation of the tag syntax holds it as
// text, and a reply that carries such a literal is a faithful translation. A
// tag the source does not hold as text is one the model made up or mangled.
func literalTagNotInSource(srcVisible, tgtVisible string) (string, bool) {
	if !strings.Contains(tgtVisible, "<x") {
		return "", false
	}
	held := map[string]int{}
	for _, tag := range literalTagRe.FindAllString(srcVisible, -1) {
		held[tag]++
	}
	for _, tag := range literalTagRe.FindAllString(tgtVisible, -1) {
		if held[tag] == 0 {
			return tag, true
		}
		held[tag]--
	}
	return "", false
}

// isEnglish reports whether a locale is English in any region.
func isEnglish(l model.LocaleID) bool {
	s := strings.ToLower(string(l))
	return s == "en" || strings.HasPrefix(s, "en-") || strings.HasPrefix(s, "en_")
}

// correctiveContext is bc with the rejected reply added as a rejected draft,
// so the second request says what was wrong with the first.
func correctiveContext(bc prompt.Context, r *draftRejection) prompt.Context {
	text := r.reply
	if utf8.RuneCountInString(text) > 400 {
		text = string([]rune(text)[:400]) + "…"
	}
	bc.Rejections = append(append([]prompt.Rejection(nil), bc.Rejections...), prompt.Rejection{
		Text:    text,
		Reasons: []string{r.reason, "reply with the translation alone, carrying each tag and placeholder of the source exactly once"},
	})
	return bc
}
