package redaction

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// referenceBlank is what a reference text shows where a value is withheld.
const referenceBlank = "[…]"

// ReferenceText returns the text of runs as a request about another block shows
// it beside that block. runs are the source or a translation of the block that
// a belongs to, and a may be nil. It is redacted under the policy of its own
// block, and [Egress] then redacts it with the rest of the request.
//
// A withheld value is drawn as a blank and not as its token: beside another
// block the token can be that of another value, and an answer that repeats it
// would restore the wrong one. ok is false for a block that the request leaves
// out, because kapi would not send it for the block itself either.
func ReferenceText(ctx context.Context, a *SecretAnnotation, runs []model.Run) (text string, ok bool) {
	text = model.RunsDisplayTextWith(runs, referenceWord)
	if a == nil || a.Policy == nil {
		return text, true
	}
	// The entry keeps the tokens of its own block's requests alone.
	egressMu.Lock()
	own := &SecretAnnotation{Values: maps.Clone(a.Values), Policy: a.Policy, Place: a.Place, Hold: a.Hold}
	egressMu.Unlock()
	e := NewEgress(own.Policy, own)
	asked, codes := model.RunsModelText(runs)
	if _, err := e.Redact(WithPhTags(ctx, codes.PhTag), []string{asked}); err != nil {
		return "", false
	}
	shown, err := e.Redact(ctx, []string{text})
	if err != nil {
		return "", false
	}
	text = shown[0]
	// The longest token first, since one can be the start of another.
	tokens := make([]string, 0, len(own.Values))
	for _, v := range own.Values {
		if v.Disp != "" {
			tokens = append(tokens, v.Disp)
		}
	}
	slices.SortFunc(tokens, func(x, y string) int { return len(y) - len(x) })
	for _, tok := range tokens {
		text = strings.ReplaceAll(text, tok, referenceBlank)
	}
	if held, err := e.Holds(ctx, text); err != nil || held {
		return "", false
	}
	return text, true
}

// referenceWord is how a reference text shows a placeholder: a blank for a
// withheld value, and for another one its name in braces, as in "{count}".
func referenceWord(ph *model.PlaceholderRun) string {
	if isRedactionPh(ph) {
		return referenceBlank
	}
	word := model.PlaceholderWord(ph)
	if word == model.CodeKindWords[model.CodeKindElement] {
		word = "…"
	}
	return "{" + word + "}"
}
