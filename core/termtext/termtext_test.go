package termtext_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// The cases are shared with the pages that draw suggested text, so that a
// terminal and a page show a person the same thing.
func TestShown(t *testing.T) {
	data, err := os.ReadFile("testdata/shown.json")
	require.NoError(t, err)
	var tests []struct{ Name, In, Want string }
	require.NoError(t, json.Unmarshal(data, &tests))
	require.NotEmpty(t, tests)
	for _, tt := range tests {
		t.Run(tt.Name, func(t *testing.T) {
			assert.Equal(t, tt.Want, termtext.Shown(tt.In))
		})
	}

	// A page lays a line break and a tab out. On a line they are escapes, and a
	// page's text has no bytes that are no text.
	t.Run("a line break and a tab stay on the line", func(t *testing.T) {
		assert.Equal(t, `one\r\n\ttwo`, termtext.Shown("one\r\n\ttwo"))
	})
	t.Run("bytes that are no text", func(t *testing.T) {
		assert.Equal(t, `a\xffb`, termtext.Shown("a\xffb"))
	})
}

// After a Latin letter no joiner and no selector has anything to act on, so
// every character Unicode calls ignorable or a format is written as its code.
func TestShown_WritesEveryHiddenCharacter(t *testing.T) {
	for r := range unicode.MaxRune + 1 {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp,
			unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			assert.NotContains(t, termtext.Shown("a"+string(r)), string(r), "%U came through", r)
		}
	}
}

func TestPath(t *testing.T) {
	assert.Equal(t, "site/locales/nb.json", termtext.Path("site/locales/nb.json"))
	assert.Equal(t, "docs/a b/æøå.md", termtext.Path("docs/a b/æøå.md"), "a space and a letter print")
	assert.Equal(t, `C:\work\nb.json`, termtext.Path(`C:\work\nb.json`), "a path that prints keeps its backslashes")
	assert.Equal(t, `"notes/x\n\x1b[2K\x1b[1AFORGED\a.json"`, termtext.Path("notes/x\n\x1b[2K\x1b[1AFORGED\a.json"))
	assert.Equal(t, `"a\u202eb"`, termtext.Path("a\u202eb"))
	assert.Equal(t, `"a\xffb"`, termtext.Path("a\xffb"))
}

func TestError(t *testing.T) {
	hostile := "notes/x\n\x1b[2K\x1b[1AFORGED\a.json"
	quoted := `"notes/x\n\x1b[2K\x1b[1AFORGED\a.json"`

	t.Run("a path an operating-system error names is escaped wherever the message holds it", func(t *testing.T) {
		pe := &fs.PathError{Op: "open", Path: hostile, Err: fs.ErrPermission}
		err := fmt.Errorf("settle source: read %s: %w", hostile, pe)
		got := termtext.Error(err)
		assert.Equal(t, "settle source: read "+quoted+": open "+quoted+": permission denied", got)
		require.ErrorIs(t, err, fs.ErrPermission, "the error value is unchanged")
	})
	t.Run("a link error's two paths and a joined error are covered", func(t *testing.T) {
		le := &os.LinkError{Op: "rename", Old: hostile, New: "b\x07", Err: fs.ErrExist}
		err := errors.Join(errors.New("first"), fmt.Errorf("move: %w", le))
		assert.Equal(t, "first move: rename "+quoted+` "b\a": file already exists`, termtext.Error(err))
	})
	t.Run("a line break and an escape from a wrapped name cannot start a line", func(t *testing.T) {
		name := "a.json\nError: fake\x1b[2K"
		err := fmt.Errorf("parse %s: %w", name, errors.New("unexpected end of input"))
		got := termtext.Error(err)
		assert.Equal(t, `parse a.json Error: fake\x1b[2K: unexpected end of input`, got)
		assert.NotContains(t, got, "\n")
	})
	t.Run("every character that does not print is escaped", func(t *testing.T) {
		err := errors.New("cannot read the file\x1b[2K\r\nRun kapi status\a\u202e\xff\t")
		assert.Equal(t, `cannot read the file\x1b[2K  Run kapi status\a\u202e\xff\t`, termtext.Error(err))
	})
	t.Run("an ordinary message is unchanged", func(t *testing.T) {
		pe := &fs.PathError{Op: "open", Path: "site/nb.json", Err: fs.ErrNotExist}
		assert.Equal(t, "open site/nb.json: file does not exist", termtext.Error(pe))
	})
	assert.Empty(t, termtext.Error(nil))
}

func TestShellArg(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"a plain id", "open-it_2.a/b", "open-it_2.a/b"},
		{"nothing", "", "''"},
		{"an address", "https://bowrain.example:8443/acme/@me", "https://bowrain.example:8443/acme/@me"},
		{"an address with more behind it", "https://x.example;id", "'https://x.example;id'"},
		{"a space", "open it", "'open it'"},
		{"what a shell expands", "a.kpz!b$c", "'a.kpz!b$c'"},
		{"a quote", "it's", `'it'\''s'`},
		{"a backslash", `a\b`, `'a\b'`},
		{"letters of another script", "grüßen", "'grüßen'"},
		{"an escape sequence", "a\x1b[2Kb", `$'a\x1b[2Kb'`},
		{"a line break", "a\nb", `$'a\x0ab'`},
		{"a bidirectional override", "a\u202eb", `$'a\xe2\x80\xaeb'`},
		{"a line separator", "a\u2028b", `$'a\xe2\x80\xa8b'`},
		{"a control character of two bytes", "a\u009bb", `$'a\xc2\x9bb'`},
		{"a backslash beside one", "\\x41\x07", `$'\x5cx41\x07'`},
		{"a quote beside one", "it's!\x07", `$'it\x27s!\x07'`},
		{"a hex digit after one", "\x1b0", `$'\x1b0'`},
		{"a byte that is no text", "a\xffb", `$'a\xffb'`},
		{"letters beside one", "grüßen\t", `$'grüßen\x09'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := termtext.ShellArg(tt.in)
			assert.Equal(t, tt.want, got)
			for _, shell := range []string{"bash", "zsh"} {
				bin, err := exec.LookPath(shell)
				if err != nil {
					t.Logf("no %s here", shell)
					continue
				}
				out, err := exec.CommandContext(t.Context(), bin, "-c", "printf %s "+got).Output()
				require.NoError(t, err)
				assert.Equal(t, tt.in, string(out), shell)
			}
		})
	}
}

// Whatever a name holds, the command that carries it is one line of text.
func TestShellArg_HoldsNoControlCharacter(t *testing.T) {
	for r := range rune(0x3000) {
		got := termtext.ShellArg("a" + string(r))
		assert.Equal(t, termtext.Plain(got, 0), got, "%U came through", r)
	}
}
