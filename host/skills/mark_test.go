package skills

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStamp(t *testing.T) {
	const text = "---\nname: kapi\n---\n\n# kapi\n\nFour habits.\n"
	written := string(Stamp([]byte(text), "1.6.0"))
	assert.Regexp(t, `\A(?s:.*)Four habits\.\n\n<!-- kapi:owned 1\.6\.0 sha256:[0-9a-f]{16} -->\n\z`, written)
	assert.Equal(t, written, string(Stamp([]byte(strings.ReplaceAll(text, "\n", "\r\n")), "1.6.0")), "the line endings of the source make no difference")

	tests := []struct {
		name    string
		body    string
		version string
		owned   bool
		same    bool
	}{
		{"as written", written, "1.6.0", true, true},
		{"checked out with other line endings", strings.ReplaceAll(written, "\n", "\r\n"), "1.6.0", true, true},
		{"no line break at the end", strings.TrimRight(written, "\n"), "1.6.0", true, true},
		{"another version", string(Stamp([]byte(text), "1.5.9")), "1.5.9", true, true},
		{"another text", string(Stamp([]byte("other\n"), "1.5.9")), "1.5.9", true, false},
		{"no mark", text, "", false, true},
		{"a word changed", strings.Replace(written, "Four", "Five", 1), "1.6.0", false, false},
		{"a line added above the mark", strings.Replace(written, "\n<!--", "\nAsk Kim.\n\n<!--", 1), "1.6.0", false, false},
		{"a line added below the mark", written + "\nAsk Kim.\n", "", false, false},
		{"empty", "", "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, version, owned := Unstamp([]byte(tt.body))
			assert.Equal(t, tt.version, version)
			assert.Equal(t, tt.owned, owned)
			assert.Equal(t, tt.same, SameText([]byte(text), []byte(tt.body)))
		})
	}
}
