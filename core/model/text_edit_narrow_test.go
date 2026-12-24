package model

import (
	"fmt"
	"math/rand/v2"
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
