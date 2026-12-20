package model

import (
	"strconv"
	"strings"
)

// RestoreNonTranslatable puts back, in target, the text that source marked
// NoTranslate — the contents of a code span, a <kbd>, a <samp>.
//
// Marking a run is only half the job on a machine-translation round trip. The
// runs are handed to the provider as semantic HTML, and whether a provider
// honours `<code>` or `translate="no"` is that provider's business: some
// translate the contents anyway, and a translated command is worse than an
// untranslated sentence. So rather than ask, this restores the source bytes
// afterwards, which holds for every provider including the ones that ignore
// every hint.
//
// Matching is by paired-code ID. ParseRunsSemanticHTML reuses the source's
// PcOpen and PcClose runs, so the brackets on both sides carry the same ids,
// and the text between them is what gets replaced.
func RestoreNonTranslatable(target, source []Run) []Run {
	protected := protectedByCode(source)
	if len(protected) == 0 {
		return target
	}

	out := make([]Run, 0, len(target))
	for i := 0; i < len(target); i++ {
		r := target[i]
		out = append(out, r)
		if r.PcOpen == nil {
			continue
		}
		text, ok := protected[r.PcOpen.ID]
		if !ok {
			continue
		}
		// Skip the text the provider put between the brackets and write the
		// source bytes instead. A code there is kept: the bracket held none in
		// the source, and dropping one the reply moved in would lose it.
		j := i + 1
		for j < len(target) && target[j].Text != nil {
			j++
		}
		out = append(out, Run{Text: &TextRun{Text: text, NoTranslate: true}})
		i = j - 1
	}
	return out
}

// protectedByCode maps a paired code's id to the do-not-translate text it
// encloses. Only codes whose entire content is protected text are listed: a
// bracket holding a mix is left to the ordinary path, because replacing all of
// it would drop the part that was translatable, and a bracket around another
// code (a link around a code span) is left too, because the inner code is
// listed itself.
func protectedByCode(runs []Run) map[string]string {
	var out map[string]string
	for i, r := range runs {
		if r.PcOpen == nil {
			continue
		}
		var text strings.Builder
		allProtected := true
		sawText := false
		j := i + 1
		for ; j < len(runs) && runs[j].PcClose == nil; j++ {
			if runs[j].Text == nil {
				allProtected = false
				break
			}
			sawText = true
			if !runs[j].Text.NoTranslate {
				allProtected = false
				break
			}
			text.WriteString(runs[j].Text.Text)
		}
		if !sawText || !allProtected {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[r.PcOpen.ID] = text.String()
	}
	return out
}

// keepBracketID prefixes the id of a paired code BracketNoTranslate adds. No
// reader writes a NUL in a code id, so the brackets cannot collide with a code
// the content holds.
const keepBracketID = "\x00keep:"

// RunsHaveProtectedText reports whether any top-level text run is marked
// NoTranslate.
func RunsHaveProtectedText(runs []Run) bool { return hasNoTranslate(runs) }

// BracketNoTranslate returns runs with each stretch of NoTranslate text that
// no paired code encloses by itself wrapped in a paired code of its own: the
// text of a task checkbox, or a code span that a reader keeps in a verbatim
// segment with its backticks. RestoreNonTranslatable restores text by the
// code around it, so a sequence passed through BracketNoTranslate before a
// translation round trip gets every protected byte back, whatever the
// provider wrote. UnbracketNoTranslate removes the codes again. Runs with no
// such stretch come back unchanged.
func BracketNoTranslate(runs []Run) []Run {
	if !hasNoTranslate(runs) {
		return runs
	}
	out := make([]Run, 0, len(runs)+2)
	n := 0
	for i := 0; i < len(runs); {
		if runs[i].Text == nil || !runs[i].Text.NoTranslate {
			out = append(out, runs[i])
			i++
			continue
		}
		j := i
		for j < len(runs) && runs[j].Text != nil && runs[j].Text.NoTranslate {
			j++
		}
		if enclosedByOwnCode(runs, i, j) {
			out = append(out, runs[i:j]...)
			i = j
			continue
		}
		n++
		id := keepBracketID + strconv.Itoa(n)
		out = append(out, Run{PcOpen: &PcOpenRun{ID: id, Type: TypeInlineCode}})
		out = append(out, runs[i:j]...)
		out = append(out, Run{PcClose: &PcCloseRun{ID: id, Type: TypeInlineCode}})
		i = j
	}
	return out
}

// enclosedByOwnCode reports whether runs[i:j] is the whole content of one
// paired code.
func enclosedByOwnCode(runs []Run, i, j int) bool {
	if i == 0 || j >= len(runs) {
		return false
	}
	open, closing := runs[i-1].PcOpen, runs[j].PcClose
	return open != nil && closing != nil && open.ID == closing.ID
}

// UnbracketNoTranslate removes the paired codes BracketNoTranslate added.
func UnbracketNoTranslate(runs []Run) []Run {
	out := make([]Run, 0, len(runs))
	for _, r := range runs {
		if r.PcOpen != nil && strings.HasPrefix(r.PcOpen.ID, keepBracketID) ||
			r.PcClose != nil && strings.HasPrefix(r.PcClose.ID, keepBracketID) {
			continue
		}
		out = append(out, r)
	}
	return out
}
