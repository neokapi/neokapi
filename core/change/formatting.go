package change

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// RuleFormattingRemoved is the rule of the finding for a code that an edit
// leaves out: bold, a link, an image or any other code that may be deleted.
const RuleFormattingRemoved = "formatting.removed"

// formattingTextLimit is the most characters of the formatted words that a
// finding quotes.
const formattingTextLimit = 60

// droppedCode is a code that an operation left out of an edition.
type droppedCode struct {
	op  int
	key codeKey
}

// noteDropped records the codes that the operation being applied leaves out:
// next holds fewer of them than cur. The findings wait for the last operation
// (formattingFindings), since a later one may put a code back.
func (w *workset) noteDropped(st *edState, cur, next []model.Run) {
	if w.env.Guards == Report || sameCodeKeys(cur, next) {
		return
	}
	had, has := countCodes(cur), countCodes(next)
	for _, k := range sortedCodeKeys(had) {
		if k.kind != model.RunKindPcClose && has[k] < had[k] {
			st.dropped = append(st.dropped, droppedCode{op: w.at, key: k})
		}
	}
}

// formattingFindings adds to each result the codes that its operation left out
// of an edition and that the edition lacks after the last operation. A new code
// of the same type replaces one that is gone, so formatting that moved to
// other words, or a link to another page, is no loss. The findings report and
// never fail.
//
// A character reference is left out as text is and has no finding.
func (w *workset) formattingFindings(results []OpResult) {
	for _, st := range w.states {
		if len(st.dropped) == 0 || st.removed {
			continue
		}
		start, end := map[codeKey]model.Run{}, map[codeKey]model.Run{}
		indexCodes(st.startRuns, start)
		indexCodes(st.ed.Runs, end)
		had, has := countCodes(st.startRuns), countCodes(st.ed.Runs)
		added := map[string]int{}
		for k, r := range end {
			if _, old := start[k]; !old && k.kind != model.RunKindPcClose {
				added[codeType(r)]++
			}
		}
		seen := map[codeKey]bool{}
		var lost []droppedCode
		// The operation that left a code out last is the one that lost it.
		for _, d := range slices.Backward(st.dropped) {
			code, ok := start[d.key]
			if !ok || seen[d.key] || has[d.key] >= had[d.key] {
				continue
			}
			seen[d.key] = true
			if code.Ph != nil && isCharacterReference(code.Ph) {
				continue
			}
			if typ := codeType(code); added[typ] > 0 {
				added[typ]--
				continue
			}
			lost = append(lost, d)
		}
		for _, d := range slices.Backward(lost) {
			results[d.op].Findings = append(results[d.op].Findings, Finding{
				Rule:    RuleFormattingRemoved,
				Message: w.droppedMessage(d.key, start[d.key], st.startRuns),
			})
		}
	}
}

// droppedMessage describes a code that is gone: its label, the words it was on
// and the code as a read shows it.
func (w *workset) droppedMessage(k codeKey, code model.Run, runs []model.Run) string {
	vocab := w.env.Vocabulary
	if vocab == nil {
		vocab = model.DefaultVocabulary()
	}
	name := codeKindName(code)
	if info := vocab.Lookup(name); info != nil && info.Label != "" {
		name = strings.ToLower(info.Label)
	}
	if words := pairedWords(runs, k.id); k.kind == model.RunKindPcOpen && words != "" {
		return fmt.Sprintf("%s on %q is no longer in the text (%s)", name, words, k)
	}
	return fmt.Sprintf("%s is no longer in the text (%s)", name, k)
}

// pairedWords is the text inside the paired code id, on one line and cut to
// formattingTextLimit characters.
func pairedWords(runs []model.Run, id string) string {
	from := -1
	for i, r := range runs {
		switch {
		case from < 0 && r.PcOpen != nil && r.PcOpen.ID == id:
			from = i + 1
		case from >= 0 && r.PcClose != nil && r.PcClose.ID == id:
			words := []rune(strings.Join(strings.Fields(model.RunsText(runs[from:i])), " "))
			if len(words) > formattingTextLimit {
				words = append(words[:formattingTextLimit:formattingTextLimit], '…')
			}
			return string(words)
		}
	}
	words := ""
	for _, r := range runs {
		forEachBranch(r, func(branch []model.Run) {
			if words == "" {
				words = pairedWords(branch, id)
			}
		})
	}
	return words
}
