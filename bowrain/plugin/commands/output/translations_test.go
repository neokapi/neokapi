package output

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue/connector"
)

func TestPushOutput_Translations(t *testing.T) {
	for name, tc := range map[string]struct {
		in   connector.PushedTranslations
		dry  bool
		want string
	}{
		"sent": {
			in:   connector.PushedTranslations{Sent: map[string]int{"fr": 410, "de": 402}},
			want: "Sent 812 translations your files already had (de 402, fr 410)\n",
		},
		"a dry run": {
			in: connector.PushedTranslations{Sent: map[string]int{"fr": 1}, Refused: map[string]int{"nb": 1}}, dry: true,
			want: "Would send 1 translation your files already have (fr 1)\n" +
				"Would leave out 1 translation in your files (nb 1), because you may not translate into that language in this project\n",
		},
		"corrections": {
			in: connector.PushedTranslations{Corrected: map[string]int{"fr": 2, "nb": 1}, Kept: map[string]int{"nb": 1}},
			want: "Sent 3 corrections made in your files (fr 2, nb 1)\n" +
				"Not replaced on the server: 1 correction made in your files (nb 1), because somebody changed or approved that translation there. `kapi pull --all` lists both wordings\n",
		},
		"refused": {
			in:   connector.PushedTranslations{Refused: map[string]int{"fr": 2, "nb": 1}},
			want: "Left out 3 translations in your files (fr 2, nb 1), because you may not translate into those languages in this project\n",
		},
		"files": {
			in: connector.PushedTranslations{UnpairedFiles: []string{"fr/guide.md"}, UnreadableFiles: []string{"fr/a.json", "fr/b.json"}},
			want: "Left out translations in 1 file, because it contains more or fewer blocks than its original and no record shows which belong together: fr/guide.md\n" +
				"Could not read the translations in 2 files: fr/a.json, fr/b.json\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			require.NoError(t, PushOutput{DryRun: tc.dry, Ingest: "applied", Translations: &tc.in}.FormatText(&out))
			_, after, _ := strings.Cut(out.String(), "\n")
			assert.Equal(t, tc.want, after)
		})
	}
	raw, err := json.Marshal(PushOutput{Translations: &connector.PushedTranslations{Sent: map[string]int{"fr": 1}}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"translations":{"sent":{"fr":1}}`)
	raw, err = json.Marshal(PushOutput{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "translations")
}
