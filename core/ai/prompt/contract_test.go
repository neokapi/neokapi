package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// contractGolden holds the translate prompt as it renders for fixed inputs,
// under the contract version it was written for.
var contractGolden = filepath.Join("testdata", "translate_contract.golden")

// contractGoldenEnv names how a change to the rendered prompt is recorded:
// "wording" keeps TranslateContract, "contract" requires that it was raised.
const contractGoldenEnv = "PROMPT_GOLDEN"

// contractInputs exercises every section the translate prompt can carry.
func contractInputs() Translate {
	return Translate{
		SourceLocale:   "en",
		TargetLocale:   "nb",
		Instruction:    "Keep product names in English.",
		VoiceGuide:     "Plain, precise, second person.",
		PreferredTerms: map[string]string{"content memory": "innholdsminne", "terms store": "termlager"},
		DoNotTranslate: []string{"kapi", "Bowrain"},
	}
}

// renderContractGolden is the golden file's content: the contract version on
// the first line, then every turn of the three prompt shapes.
func renderContractGolden(p Translate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "contract: %d\n", TranslateContract)
	shapes := []struct {
		name  string
		turns []Turn
	}{
		{"single", p.Single("", false)},
		{"single with inline codes", p.Single("", true)},
		{"batch", p.Batch(nil)},
	}
	for _, shape := range shapes {
		for i, turn := range shape.turns {
			fmt.Fprintf(&b, "\n=== %s, turn %d, %s ===\n%s\n", shape.name, i+1, turn.Role, turn.Text)
		}
	}
	return b.String()
}

// goldenContract reads the contract version the golden file was written for.
func goldenContract(t *testing.T, golden string) int {
	t.Helper()
	first, _, _ := strings.Cut(golden, "\n")
	v, err := strconv.Atoi(strings.TrimPrefix(first, "contract: "))
	require.NoError(t, err, "the golden file starts with its contract version")
	return v
}

// TestTranslatePromptContract holds the rendered translate prompt to a golden
// file, so an edit to the prompt fails here until its author says what kind of
// edit it is. A stored AI translation is reused under the contract version,
// not the wording (Translate.Fingerprint), so the choice decides whether stored
// translations are offered for re-translation:
//
//	PROMPT_GOLDEN=wording go test ./core/ai/prompt/ -run TestTranslatePromptContract
//
// records a rewording that asks the model for the same thing, and
//
//	PROMPT_GOLDEN=contract go test ./core/ai/prompt/ -run TestTranslatePromptContract
//
// records a change to what is asked, after TranslateContract was raised.
func TestTranslatePromptContract(t *testing.T) {
	got := renderContractGolden(contractInputs())
	data, err := os.ReadFile(contractGolden)
	require.NoError(t, err)
	want := string(data)
	recorded := goldenContract(t, want)

	switch mode := os.Getenv(contractGoldenEnv); mode {
	case "":
		require.Equal(t, TranslateContract, recorded,
			"TranslateContract changed without the golden file: run with %s=contract to record it", contractGoldenEnv)
		if got != want {
			t.Fatalf("the translate prompt's text changed. Record what kind of change it is:\n"+
				"  %[1]s=wording go test ./core/ai/prompt/ -run TestTranslatePromptContract\n"+
				"    when it asks the model for the same thing in other words (stored AI translations serve again);\n"+
				"  raise TranslateContract, then %[1]s=contract go test ./core/ai/prompt/ -run TestTranslatePromptContract\n"+
				"    when it changes what is asked (stored AI translations are offered for re-translation).",
				contractGoldenEnv)
		}
	case "wording":
		require.Equal(t, TranslateContract, recorded,
			"a wording change keeps the contract version: TranslateContract is %d and the golden file says %d", TranslateContract, recorded)
		require.NoError(t, os.WriteFile(contractGolden, []byte(got), 0o644))
	case "contract":
		require.Greater(t, TranslateContract, recorded,
			"a contract change raises TranslateContract above %d first", recorded)
		require.NoError(t, os.WriteFile(contractGolden, []byte(got), 0o644))
	default:
		t.Fatalf("%s=%q: use wording or contract", contractGoldenEnv, mode)
	}
}
