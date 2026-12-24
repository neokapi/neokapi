package model

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runsOf reads what sig writes: <1>…</1> is a bold pair, which may go with its
// text, and {1} a line break, which may not.
func runsOf(s string) []Run {
	var out []Run
	for s != "" {
		end := strings.IndexAny(s, "<{")
		switch {
		case end > 0:
			out = append(out, TextR(s[:end]))
			s = s[end:]
			continue
		case end < 0:
			return append(out, TextR(s))
		}
		end = strings.IndexAny(s, ">}")
		switch id := s[1:end]; {
		case s[0] == '{':
			out = append(out, Run{Ph: &PlaceholderRun{ID: id, Type: "struct:break"}})
		case id[0] == '/':
			out = append(out, Run{PcClose: &PcCloseRun{ID: id[1:], Type: "fmt:bold"}})
		default:
			out = append(out, Run{PcOpen: &PcOpenRun{ID: id, Type: "fmt:bold"}})
		}
		s = s[end+1:]
	}
	return out
}

// A replacement of the whole text leaves the words both sides start and end
// with, and the new text stands where the first replaced character stood.
func TestApplyTextEdits_KeepsTheWordsThatStay(t *testing.T) {
	const (
		acute = "\u0301"
		zwj   = "\u200D"
	)
	for _, tc := range []struct{ name, old, text, want string }{
		{"a word behind a bold one", "<1>Save</1> now", "Save immediately", "<1>Save</1> immediately"},
		{"a word in front of a bold one", "Press <1>Save</1>", "Choose Save", "Choose <1>Save</1>"},
		{"the bold word", "<1>Save</1> now", "Keep now", "<1>Keep</1> now"},
		{"a word between two that stay", "<1>One</1> two <2>three</2>", "One 2 three", "<1>One</1> 2 <2>three</2>"},
		{"two texts without a word in common", "<1>Save</1> now", "Go", "<1>Go</1>"},
		{"over the start of a pair", "Press <1>Save</1> now", "Go", "Go"},
		{"over a line break", "Schedule,{1} break, product", "New product line", "New product line{1}"},
		{"over a line break, the last word stays", "Schedule,{1} break, product", "New product", "New{1} product"},
		{"the same text", "<1>Save</1> it{1} now", "Save it now", "<1>Save</1> it{1} now"},

		{"a repeated word, the first is bold", "<1>the</1> the", "the", "<1>the</1>"},
		{"a repeated word, the second is bold", "the <1>the</1>", "the", "the"},
		{"a repeated word in a sentence", "in <1>the</1> the box", "in the box", "in <1>the</1> box"},
		{"a word repeated", "<1>the</1> box", "the the box", "<1>the</1> the box"},

		{"a word added in front", "<1>Desktop</1>", "Kapi Desktop", "<1>Kapi Desktop</1>"},
		{"a word added behind", "<1>Save</1>", "Save it", "<1>Save it</1>"},
		{"a word added in front of the second word", "Save <1>now</1>", "Save it now", "Save it <1>now</1>"},
		{"a word added behind a line break", "One{1} two", "One and two", "One{1} and two"},
		{"a sentence added behind a pair", "See the <1>guide</1>", "See the guide. It covers setup.", "See the <1>guide</1>. It covers setup."},
		{"words added behind a pair", "Press <1>Save</1>", "Press Save to finish", "Press <1>Save</1> to finish"},
		{"a word added in front of a pair", "<1>Save</1> your work", "First, Save your work", "First, <1>Save</1> your work"},
		{"words added between a pair and a period", "See the <1>guide</1>.", "See the guide and the list.", "See the <1>guide</1> and the list."},
		{"a word added behind the second pair", "Click <1>OK</1> or <2>Cancel</2>", "Click OK or Cancel now", "Click <1>OK</1> or <2>Cancel</2> now"},
		{"a word added between two pairs", "<1>One</1><2> two</2>", "One and two", "<1>One</1> and<2> two</2>"},
		{"a word added in front of a pair that starts with its space", "Press<1> Save</1>", "Press the Save", "Press the<1> Save</1>"},
		{"a word added inside a pair", "<1>Save now</1> please", "Save it now please", "<1>Save it now</1> please"},
		{"a word added behind a pair in a pair", "<1>See <2>this</2></1>", "See this now", "<1>See <2>this</2> now</1>"},
		{"a word added in front of a pair in a pair", "<1><2>See</2> this</1>", "Now See this", "<1>Now <2>See</2> this</1>"},
		{"words added in front of a line break at the end", "Press <1>Save</1>{2}", "Press Save to finish", "Press <1>Save</1> to finish{2}"},
		{"a word added behind a line break at the start", "{1}Save it", "First, Save it", "{1}First, Save it"},
		{"a word removed", "<1>Save</1> it now", "Save now", "<1>Save</1> now"},
		{"the text removed", "<1>Save</1>{1} now", "", "{1}"},

		{"a part of a word", "<1>over</1>all", "over", "<1>over</1>"},
		{"a longer word", "<1>over</1> it", "overall it", "<1>overall</1> it"},
		{"a word with an apostrophe", "<1>don</1>'t go", "don go", "<1>don</1> go"},
		{"a line break between two sentences", "Read this.{1}<1>Then</1> go on", "Read this.Now go on", "Read this.{1}<1>Now</1> go on"},
		{"punctuation", "<1>Save</1>, now.", "Save now!", "<1>Save</1> now!"},

		{"no spaces, no word to compare", "<1>保存</1>文件", "保存图片", "<1>保存图片</1>"},
		{"no spaces, beside a clause that stays", "<1>黑茶</1>、绿茶、<2>白茶</2>", "黑茶、红茶、白茶", "<1>黑茶</1>、红茶、<2>白茶</2>"},
		{"no spaces, beside a word that stays", "<1>保存</1>文件 Kapi", "保存图片 Kapi", "<1>保存图片</1> Kapi"},
		{"no spaces, the whole of one side in front", "<1>保存</1>", "保存文件", "<1>保存文件</1>"},
		{"no spaces, the whole of the other side", "<1>保存</1>文件", "保存", "<1>保存</1>"},
		{"no spaces, the whole of one side at the end", "请{1}保存", "保存", "{1}保存"},
		{"Thai", "<1>บันทึก</1>ไฟล์", "บันทึกภาพ", "<1>บันทึกภาพ</1>"},
		{"Korean has spaces", "<1>지금</1> 저장", "지금 닫기", "<1>지금</1> 닫기"},

		{"a combining mark", "<1>cafe" + acute + "</1> now", "cafe now", "<1>cafe</1> now"},
		{"a combining mark added", "<1>か</1>", "か\u3099", "<1>か\u3099</1>"},
		{"an emoji sequence", "👩" + zwj + "💻{1} now", "👩 now", "👩{1} now"},
		{"a skin tone", "👍🏽{1} now", "👍 now", "👍{1} now"},
		{"a flag", "🇳🇴{1} now", "🇳🇱 now", "🇳🇱{1} now"},
		{"an emoji that stays", "👍{1} now", "👍 later", "👍{1} later"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := runsOf(tc.old)
			require.Equal(t, tc.old, sig(runs))
			text := []rune(SequenceText(runs))
			assert.Equal(t, tc.want, sig(ApplyTextEdits(runs, []TextEdit{{End: len(text), Replacement: tc.text}})))
		})
	}
}

// Added words go into the codes that all of the range the edit names lies in.
func TestApplyTextEdits_AddedWordsGoIntoTheCodeTheRangeLiesIn(t *testing.T) {
	const in = "See <1>the <2>guide</2></1>{3} first"
	for _, tc := range []struct{ name, find, with, want string }{
		{"the words of the inner pair", "guide", "guide book", "See <1>the <2>guide book</2></1>{3} first"},
		{"the words of the outer pair", "the guide", "the guide book", "See <1>the <2>guide</2> book</1>{3} first"},
		{"words around both", "See the guide", "See the guide book", "See <1>the <2>guide</2></1> book{3} first"},
		{"words behind the pairs too", "guide first", "guide book first", "See <1>the <2>guide</2></1>{3} book first"},
		{"in front, the inner pair", "guide", "user guide", "See <1>the <2>user guide</2></1>{3} first"},
		{"in front, the outer pair", "the guide", "all the guide", "See <1>all the <2>guide</2></1>{3} first"},
		{"in front, words around both", "See the guide", "See all the guide", "See all <1>the <2>guide</2></1>{3} first"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := runsOf(in)
			start := strings.Index(SequenceText(runs), tc.find)
			assert.Equal(t, tc.want, sig(ApplyTextEdits(runs, []TextEdit{{Start: start, End: start + len(tc.find), Replacement: tc.with}})))
		})
	}

	t.Run("a space that the pair ends with", func(t *testing.T) {
		got := ApplyTextEdits(runsOf("Press <1>Save </1>now"), []TextEdit{{End: 10, Replacement: "Press Save quickly"}})
		assert.Equal(t, "Press <1>Save </1>quickly now", sig(got))
	})
	t.Run("a space that the pair starts with", func(t *testing.T) {
		got := ApplyTextEdits(runsOf("Press<1> Save</1> now"), []TextEdit{{Start: 6, End: 14, Replacement: "the Save now"}})
		assert.Equal(t, "Press the<1> Save</1> now", sig(got))
	})
	t.Run("two edits that meet", func(t *testing.T) {
		got := ApplyTextEdits(runsOf("<1>One</1>{3}<2>two</2>"), []TextEdit{{End: 3, Replacement: "One a"}, {Start: 3, End: 6, Replacement: "b two"}})
		assert.Equal(t, "<1>One a</1>{3}<2>b two</2>", sig(got))
	})
	t.Run("an insertion goes in front of the codes there", func(t *testing.T) {
		got := ApplyTextEdits(runsOf("<1>One</1> two"), []TextEdit{{Start: 3, End: 3, Replacement: " a"}})
		assert.Equal(t, "<1>One a</1> two", sig(got))
	})
	t.Run("do not translate", func(t *testing.T) {
		runs := []Run{TextR("the "), {Text: &TextRun{Text: "kapi", NoTranslate: true}}}
		got := ApplyTextEdits(runs, []TextEdit{{End: 8, Replacement: "the kapi tool"}})
		assert.Equal(t, []Run{TextR("the "), {Text: &TextRun{Text: "kapi", NoTranslate: true}}, TextR(" tool")}, got)
		got = ApplyTextEdits(runs, []TextEdit{{Start: 4, End: 8, Replacement: "kapi check"}})
		assert.Equal(t, []Run{TextR("the "), {Text: &TextRun{Text: "kapi check", NoTranslate: true}}}, got)
	})
}

// A marker over the words of a pair follows an edit as the pair does, in the
// flattened text, where a plural has the width of its branch.
func TestTextRunEdits_AMarkerFollowsThePair(t *testing.T) {
	plural := Run{Plural: &PluralRun{Pivot: "n", Forms: map[PluralForm][]Run{PluralOther: {TextR("many")}}}}
	for _, tc := range []struct{ name, find, with, want string }{
		{"added behind, in the pair", "guide", "guide book", "guide book"},
		{"added behind, beside the pair", "the guide", "the guide book", "guide"},
		{"added in front, in the pair", "guide", "user guide", "user guide"},
		{"added in front, beside the pair", "the guide", "the user guide", "guide"},
		{"replaced in the pair", "the guide", "the book", "book"},
		{"replaced from in front", "the guide", "a guide", "guide"},
	} {
		for _, front := range []string{"", "a plural in front", "a plural behind"} {
			t.Run(strings.TrimSpace(tc.name+" "+front), func(t *testing.T) {
				runs := runsOf("the <1>guide</1> here")
				switch front {
				case "a plural in front":
					runs = append([]Run{plural}, runs...)
				case "a plural behind":
					runs = slices.Insert(runs, 4, plural)
				}
				start := strings.Index(SequenceText(runs), tc.find)
				edits := []TextEdit{{Start: start, End: start + len(tc.find), Replacement: tc.with}}

				b := NewRunsBlock("b", runs)
				flat := strings.Index(RunsText(runs), "guide")
				span := Span{ID: "m", Range: RangeAnchor(runs, flat, flat+5)}
				b.AddOverlaySpan(OverlayTerm, span)
				b.AddOverlaySpan(OverlayCheck, span)
				got := ApplyTextEdits(runs, edits)
				RemapOverlays(b, EditionKey{}, runs, got, TextRunEdits(runs, edits))

				m := b.OverlaySpan(OverlayTerm, "m")
				require.NotNil(t, m)
				assert.Equal(t, tc.want, RunsText(m.Range.ExtractRuns(got)))
				_, link, _ := strings.Cut(sig(got), "<1>")
				link, _, _ = strings.Cut(link, "</1>")
				assert.Equal(t, tc.want, link)
				assert.Equal(t, tc.want == "guide", b.OverlaySpan(OverlayCheck, "m") != nil, "a finding holds while its text does")
			})
		}
	}
}

// The parts of one character stay on one side of the cut.
func TestNarrowTextEdit_CutsNoCharacter(t *testing.T) {
	for _, tc := range []struct{ name, old, text, want string }{
		{"a combining mark", "a cafe\u0301", "a cafe", "cafe\u0301"},
		{"a combining mark in a script without spaces", "か", "か\u3099", "か"},
		{"an emoji sequence", "ok 👩\u200D💻", "ok 👩", "👩\u200D💻"},
		{"a skin tone", "ok 👍🏽", "ok 👍", "👍🏽"},
		{"a keycap", "ok 1\uFE0F\u20E3", "ok 1", "1\uFE0F\u20E3"},
		{"a flag of letters", "ok 🏴\U000E0067\U000E007F", "ok 🏴", "🏴\U000E0067\U000E007F"},
		{"two flags", "🇳🇴🇸🇪", "🇳🇴🇩🇰", "🇳🇴🇸🇪"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := []rune(tc.old)
			e := NarrowTextEdit(text, TextEdit{End: len(text), Replacement: tc.text})
			assert.Equal(t, tc.want, string(text[e.Start:e.End]))
		})
	}
}

// Random edits of random texts with codes: the text is the one the edits
// describe, no code is lost that may not go, the codes keep their order and
// every pair stays a pair.
func TestApplyTextEdits_KeepsTextAndCodes(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	words := []string{"the", "the", "Save", "now", " ", " ", " ", ", ", "don't", "3.5", "保存", "文件", "cafe\u0301", "👩\u200D💻", "🇳🇴"}
	some := func(n int) string {
		var b strings.Builder
		for range rng.IntN(n) {
			b.WriteString(words[rng.IntN(len(words))])
		}
		return b.String()
	}
	for range 20000 {
		var markup strings.Builder
		for id := range 1 + rng.IntN(5) {
			markup.WriteString(some(3))
			if rng.IntN(2) == 0 {
				fmt.Fprintf(&markup, "{%d}", id)
			} else {
				fmt.Fprintf(&markup, "<%d>%s</%d>", id, some(3), id)
			}
		}
		runs := runsOf(markup.String() + some(3))
		text := []rune(SequenceText(runs))

		var edits []TextEdit
		var want strings.Builder
		at := 0
		for range 1 + rng.IntN(3) {
			start := at + rng.IntN(len(text)-at+1)
			end := start + rng.IntN(len(text)-start+1)
			e := TextEdit{Start: start, End: end, Replacement: some(4)}
			if rng.IntN(2) == 0 {
				e.Replacement = string(text[start:start+(end-start)/2]) + e.Replacement + string(text[end-(end-start)/3:end])
			}
			edits = append(edits, e)
			want.WriteString(string(text[at:start]) + e.Replacement)
			at = end
			n := NarrowTextEdit(text, e)
			require.Equal(t, n, NarrowTextEdit(text, n), "%+v narrowed twice", e)
			require.True(t, e.Start <= n.Start && n.Start <= n.End && n.End <= e.End, "%v from %v", n, e)
		}
		want.WriteString(string(text[at:]))

		got := ApplyTextEdits(runs, edits)
		msg := fmt.Sprintf("%q with %+v gives %q", sig(runs), edits, sig(got))
		require.Equal(t, want.String(), SequenceText(got), msg)

		var before, after, open []string
		for _, r := range runs {
			if r.Text == nil {
				before = append(before, sig([]Run{r}))
			}
		}
		for _, r := range got {
			switch {
			case r.PcOpen != nil:
				open = append(open, r.PcOpen.ID)
			case r.PcClose != nil:
				require.NotEmpty(t, open, msg)
				require.Equal(t, open[len(open)-1], r.PcClose.ID, msg)
				open = open[:len(open)-1]
			}
			if r.Text == nil {
				after = append(after, sig([]Run{r}))
			}
		}
		require.Empty(t, open, msg)
		for _, code := range before {
			if len(after) > 0 && after[0] == code {
				after = after[1:]
				continue
			}
			require.NotContains(t, code, "{", msg)
		}
		require.Empty(t, after, msg)
	}
}

// Words that an edit only adds never land in a pair that the edit's range does
// not lie in, unless they stand between two words of it. They always land in a
// pair the range does lie in. A marker over the words of a pair ends up over the
// same text as the pair.
func TestApplyTextEdits_AddedWordsStayOutOfOtherPairs(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	words := []string{"the", "Save", "now", "don't", ".", " ", " ", " ", " ", "cafe\u0301", "保存"}
	added := []string{"zz", "zz ", " zz", " zz ", "! Zz", "zz, zz"}
	var write func(b *strings.Builder, id *int, depth int)
	write = func(b *strings.Builder, id *int, depth int) {
		for range 1 + rng.IntN(4) {
			switch k := rng.IntN(5); {
			case k == 0:
				*id++
				fmt.Fprintf(b, "{%d}", *id)
			case k == 1 && depth < 3:
				*id++
				n := *id
				fmt.Fprintf(b, "<%d>", n)
				write(b, id, depth+1)
				fmt.Fprintf(b, "</%d>", n)
			default:
				b.WriteString(words[rng.IntN(len(words))])
			}
		}
	}
	inserted := 0
	for range 20000 {
		var b strings.Builder
		id := 0
		write(&b, &id, 0)
		runs := runsOf(b.String())
		text := []rune(SequenceText(runs))
		if len(text) == 0 {
			continue
		}
		start := rng.IntN(len(text))
		end := start + 1 + rng.IntN(len(text)-start)
		at := []int{start, end, start + rng.IntN(end-start+1)}[rng.IntN(3)]
		e := TextEdit{Start: start, End: end, Replacement: string(text[start:at]) + added[rng.IntN(len(added))] + string(text[at:end])}
		if n := NarrowTextEdit(text, e); n.Start != n.End {
			continue // the text joins a word, which is replaced
		}
		inserted++

		block := NewRunsBlock("b", runs)
		pairs := textOfPairs(runs)
		for id, p := range pairs {
			block.AddOverlaySpan(OverlayTerm, Span{ID: id, Range: RangeAnchor(runs, p.start, p.start+len([]rune(p.text)))})
		}
		got := ApplyTextEdits(runs, []TextEdit{e})
		RemapOverlays(block, EditionKey{}, runs, got, TextRunEdits(runs, []TextEdit{e}))
		after := textOfPairs(got)
		msg := fmt.Sprintf("%q with %+v gives %q", b.String(), e, sig(got))
		require.Equal(t, string(text[:start])+e.Replacement+string(text[end:]), SequenceText(got), msg)
		for id, p := range pairs {
			was, is := p.text, after[id].text
			grew := len([]rune(is)) - len([]rune(was))
			switch {
			case p.start <= start && end <= p.start+len([]rune(was)):
				require.Equal(t, len([]rune(e.Replacement))-(end-start), grew, "pair %s, %s", id, msg)
			case grew > 0:
				require.False(t, strings.HasPrefix(is, was) || strings.HasSuffix(is, was), "pair %s, %s", id, msg)
			}
			m := block.OverlaySpan(OverlayTerm, id)
			require.NotNil(t, m, "mark %s, %s", id, msg)
			require.Equal(t, is, RunsText(m.Range.ExtractRuns(got)), "mark %s, %s", id, msg)
		}
	}
	require.Greater(t, inserted, 10000)
}

type pairText struct {
	start int
	text  string
}

// textOfPairs returns the text in each pair of runs that holds some, by id.
func textOfPairs(runs []Run) map[string]pairText {
	out, open := map[string]pairText{}, map[string]int{}
	var text []rune
	for _, r := range runs {
		switch {
		case r.Text != nil:
			text = append(text, []rune(r.Text.Text)...)
		case r.PcOpen != nil:
			open[r.PcOpen.ID] = len(text)
		case r.PcClose != nil:
			if at := open[r.PcClose.ID]; at < len(text) {
				out[r.PcClose.ID] = pairText{at, string(text[at:])}
			}
		}
	}
	return out
}
