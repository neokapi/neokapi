package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// In a project with the grammar check, `kapi voice check` has the verdict of
// `kapi check`: a rule with a part of speech reports and never fails.
func TestVoiceCheck_APartOfSpeechFollowsTheProject(t *testing.T) {
	isolateEgress(t)
	voice := filepath.Join(t.TempDir(), "voice.yaml")
	require.NoError(t, os.WriteFile(voice, []byte("name: Words\nterms:\n  - {term: leverage, replacement: use, part_of_speech: verb}\n"), 0o600))
	run := func(extra ...string) error {
		cmd := newVoiceCheckCmd(&App{SourceLang: "en"})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"--profile-file", voice, "--input-text", "This gives us leverage."}, extra...))
		return cmd.Execute()
	}
	recipe := func(wording string) string {
		path := filepath.Join(t.TempDir(), "kapi.yaml")
		require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: words\ndefaults:\n  source_language: en\n"+wording), 0o600))
		return path
	}
	require.ErrorIs(t, run(), ErrQualityGate)
	require.ErrorIs(t, run("-p", recipe("")), ErrQualityGate)
	require.NoError(t, run("-p", recipe("  wording:\n    grammar: true\n")))
}
