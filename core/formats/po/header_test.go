package po

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The header of a catalog is the entry with an empty msgid that opens it; a
// catalog whose first entry has a msgid continued on the next lines has none.
func TestHeaderField(t *testing.T) {
	for name, tc := range map[string]struct{ po, want string }{
		"one line per field":    {"msgid \"\"\nmsgstr \"\"\n\"Project-Id-Version: x\\n\"\n\"Language: nb\\n\"\n", "nb"},
		"after comments":        {"# Norwegian\n#, fuzzy\nmsgid \"\"\nmsgstr \"\"\n\"Language: nb_NO\\n\"\n", "nb_NO"},
		"after many comments":   {strings.Repeat("# A translator <a@example.com>, 2026.\n", 4000) + "msgid \"\"\nmsgstr \"\"\n\"Language: de\\n\"\n", "de"},
		"after a mark":          {"\ufeffmsgid \"\"\nmsgstr \"\"\n\"Language: de\\n\"\n", "de"},
		"the msgstr's own line": {"msgid \"\"\nmsgstr \"Language: de\\n\"\n\nmsgid \"a\"\nmsgstr \"b\"\n", "de"},
		"no Language field":     {"msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain\\n\"\n", ""},
		"no header":             {"msgid \"Book\"\nmsgstr \"Bok\"\n", ""},
		"a continued msgid":     {"msgid \"\"\n\"Language: nb\"\nmsgstr \"x\"\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := headerField(strings.NewReader(tc.po), "Language")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
