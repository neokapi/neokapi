package format

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// codeBoundary stands for a run that is not text in the string the code
// finder patterns match, so a match never spans a code and a line anchor
// never matches just after one.
const codeBoundary = "￼"

// FindCodes returns runs with each span a pattern matches inside text
// replaced by a placeholder run of type "code" holding the span. Runs that
// are not text are kept as they are, and the forms of a plural or select are
// searched one at a time. A match that would cross a code, or that overlaps
// an earlier or longer match, is not taken. The new codes are numbered c1,
// c2 and so on, skipping any id the runs already use.
func FindCodes(runs []model.Run, patterns []*regexp.Regexp) []model.Run {
	if len(runs) == 0 || len(patterns) == 0 {
		return runs
	}
	f := &codeFinder{patterns: patterns, used: map[string]bool{}}
	f.collectIDs(runs)
	return f.find(runs)
}

// FindCodesInBlock applies FindCodes to a block's source and to each of its
// targets.
func FindCodesInBlock(block *model.Block, patterns []*regexp.Regexp) {
	if len(patterns) == 0 {
		return
	}
	block.SetSourceRuns(FindCodes(block.SourceRuns(), patterns))
	for _, loc := range block.TargetLocales() {
		block.SetTargetRuns(loc, FindCodes(block.TargetRuns(loc), patterns))
	}
}

type codeFinder struct {
	patterns []*regexp.Regexp
	used     map[string]bool
	next     int
}

func (f *codeFinder) collectIDs(runs []model.Run) {
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
		case model.RunKindPh:
			f.used[r.Ph.ID] = true
		case model.RunKindPcOpen:
			f.used[r.PcOpen.ID] = true
		case model.RunKindPcClose:
			f.used[r.PcClose.ID] = true
		case model.RunKindSub:
			f.used[r.Sub.ID] = true
		case model.RunKindPlural:
			for _, form := range r.Plural.Forms {
				f.collectIDs(form)
			}
		case model.RunKindSelect:
			for _, c := range r.Select.Cases {
				f.collectIDs(c)
			}
		}
	}
}

func (f *codeFinder) newID() string {
	for {
		f.next++
		id := "c" + strconv.Itoa(f.next)
		if !f.used[id] {
			f.used[id] = true
			return id
		}
	}
}

type codeSpan struct{ start, end int }

func (f *codeFinder) find(runs []model.Run) []model.Run {
	var flat strings.Builder
	offsets := make([]codeSpan, len(runs))
	for i, r := range runs {
		start := flat.Len()
		if r.Kind() == model.RunKindText {
			flat.WriteString(r.Text.Text)
		} else {
			flat.WriteString(codeBoundary)
		}
		offsets[i] = codeSpan{start, flat.Len()}
	}
	matches := f.matches(flat.String(), runs, offsets)

	out := make([]model.Run, 0, len(runs))
	m := 0
	for i, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			at := offsets[i].start
			for ; m < len(matches) && matches[m].end <= offsets[i].end; m++ {
				out = appendText(out, r.Text, flat.String()[at:matches[m].start])
				out = append(out, model.Run{Ph: &model.PlaceholderRun{
					ID: f.newID(), Type: "code", Data: flat.String()[matches[m].start:matches[m].end],
				}})
				at = matches[m].end
			}
			if at == offsets[i].start {
				out = append(out, r)
			} else {
				out = appendText(out, r.Text, flat.String()[at:offsets[i].end])
			}
		case model.RunKindPlural:
			p := *r.Plural
			p.Forms = make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for _, k := range slices.Sorted(maps.Keys(r.Plural.Forms)) {
				p.Forms[k] = f.find(r.Plural.Forms[k])
			}
			out = append(out, model.Run{Plural: &p})
		case model.RunKindSelect:
			s := *r.Select
			s.Cases = make(map[string][]model.Run, len(r.Select.Cases))
			for _, k := range slices.Sorted(maps.Keys(r.Select.Cases)) {
				s.Cases[k] = f.find(r.Select.Cases[k])
			}
			out = append(out, model.Run{Select: &s})
		case model.RunKindPh, model.RunKindPcOpen, model.RunKindPcClose, model.RunKindSub:
			out = append(out, r)
		}
	}
	return out
}

// matches returns the spans the patterns match in flat that lie wholly inside
// one text run, earliest first, keeping the longer of two that start together and
// dropping any that overlaps one already kept.
func (f *codeFinder) matches(flat string, runs []model.Run, offsets []codeSpan) []codeSpan {
	var all []codeSpan
	for _, re := range f.patterns {
		for _, loc := range re.FindAllStringIndex(flat, -1) {
			m := codeSpan{loc[0], loc[1]}
			if m.start == m.end || !insideOneTextRun(m, runs, offsets) {
				continue
			}
			all = append(all, m)
		}
	}
	slices.SortFunc(all, func(a, b codeSpan) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})
	var kept []codeSpan
	for _, s := range all {
		if len(kept) > 0 && s.start < kept[len(kept)-1].end {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

// appendText appends a text run holding text, carrying the other fields of
// the run it was cut from. An empty text adds nothing.
func appendText(out []model.Run, from *model.TextRun, text string) []model.Run {
	if text == "" {
		return out
	}
	t := *from
	t.Text = text
	return append(out, model.Run{Text: &t})
}

// insideOneTextRun reports whether m lies wholly inside one text run. A
// match across a code is refused this way, and so is one that starts in a
// text run and ends in the next, since two adjacent text runs share no
// boundary in the matched string.
func insideOneTextRun(m codeSpan, runs []model.Run, offsets []codeSpan) bool {
	i := sort.Search(len(offsets), func(i int) bool { return offsets[i].end > m.start })
	return i < len(runs) && runs[i].Kind() == model.RunKindText && m.end <= offsets[i].end
}
