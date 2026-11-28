package termtext_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/termtext"
)

func TestPlain(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		limit int
		want  string
	}{
		{name: "ordinary text is kept", in: "site/nb.json: blokk «tittel»", want: "site/nb.json: blokk «tittel»"},
		{name: "an escape sequence loses its escape", in: "ok\x1b[2K\x1b[1Aforged", want: "ok [2K [1Aforged"},
		{name: "a line break does not start a line", in: "one\r\ntwo\nthree", want: "one  two three"},
		{name: "a tab is a space", in: "a\tb", want: "a b"},
		{name: "a C1 control is a space", in: "a\u009bb", want: "a b"},
		{name: "a line separator is a space", in: "a\u2028b\u2029c", want: "a b c"},
		{name: "a bidirectional override is removed", in: "abc\u202edef\u2066g", want: "abcdefg"},
		{name: "bytes that are no text are a space", in: "a\xffb", want: "a b"},
		{name: "long text is cut and marked", in: "abcdefgh", limit: 5, want: "abcde…"},
		{name: "text at the limit is whole", in: "abcde", limit: 5, want: "abcde"},
		{name: "the limit counts runes", in: "åøæåøæ", limit: 3, want: "åøæ…"},
		{name: "a removed character does not count", in: "\u202eabcdef", limit: 3, want: "abc…"},
		{name: "empty text stays empty", in: "", limit: 5, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, termtext.Plain(tt.in, tt.limit))
		})
	}
}

// Whatever goes in, nothing that comes out can move the cursor or leave the
// line.
func TestPlain_NeverLeavesTheLine(t *testing.T) {
	var all strings.Builder
	for r := range rune(0x3000) {
		all.WriteRune(r)
	}
	for _, r := range termtext.Plain(all.String(), 0) {
		assert.False(t, r < 0x20 || (r >= 0x7f && r < 0xa0), "control character %U came through", r)
		assert.NotContains(t, []rune{0x2028, 0x2029, 0x202a, 0x202b, 0x202c, 0x202d, 0x202e, 0x2066, 0x2067, 0x2068, 0x2069, 0x200e, 0x200f, 0x061c}, r)
	}
}

func TestQuoted(t *testing.T) {
	assert.Equal(t, `"settle_source"`, termtext.Quoted("settle_source", 40))
	assert.Equal(t, `"a \"b\" \\ c"`, termtext.Quoted(`a "b" \ c`, 40))
	assert.Equal(t, `"x [31mred"`, termtext.Quoted("x\x1b[31mred", 40))
	assert.Equal(t, `"abc…"`, termtext.Quoted("abcdef", 3))
}
