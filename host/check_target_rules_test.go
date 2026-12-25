//go:build !js

package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// A translation identical to its source fails `kapi check SOURCE --target
// TARGET` and check_file as it fails the ship gate, so a one-off check of an
// untranslated file does not pass it.
func TestCheckTarget_AnIdenticalTargetFailsAsTheShipGateDoes(t *testing.T) {
	isolateCheckExecution(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "en.json")
	tgt := filepath.Join(dir, "nb.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"title":"Book a video appointment","help":"Read the guide"}`), 0o644))
	require.NoError(t, os.WriteFile(tgt, []byte(`{"title":"Book a video appointment","help":"Les veiledningen"}`), 0o644))

	cmd := executionCommand(t)
	cmd.Flags().String("target", tgt, "")
	cmd.Flags().String("target-lang", "nb", "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(cmd, []string{src})
	require.NoError(t, err)
	_, mcp, err := (&App{SourceLang: "en"}).checkFileMCP(t.Context(), checkFileInput{File: src, Target: tgt, TargetLang: "nb"})
	require.NoError(t, err)
	for name, r := range map[string][]string{"cli": rulesOf(&report), "mcp": rulesOf(&mcp)} {
		assert.Equal(t, []string{"qa.target-same-as-source"}, r, "%s: the untranslated block, and only it", name)
	}
	assert.False(t, report.Pass)
	assert.Equal(t, 1, report.Summary.Failing)
	assert.Equal(t, "title", report.Findings[0].Location.Block)
}

// A text that is a term marked do-not-translate has one correct translation,
// itself, so `kapi check` and the ship gate pass it kept and fail it translated.
func TestCheckTarget_AKeptTermPassesAndATranslatedOneFails(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		pass         bool
	}{
		{"kept", `{"name": "kapi", "open": "Ouvrez kapi."}`, true},
		{"translated", `{"name": "capi", "open": "Ouvrez kapi."}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeDoNotTranslateProject(t, `{"name": "kapi", "open": "Open kapi."}`, tc.target)
			run, err := (&App{}).ComputeProjectCheck(t.Context(), ProjectCheckRequest{
				Recipe: filepath.Join(root, "kapi.yaml"),
				Files: []ProjectCheckFileRef{{
					Path:    filepath.Join(root, "en", "app.json"),
					Targets: []ProjectCheckTargetRef{{Locale: "fr", Path: filepath.Join(root, "fr", "app.json")}},
				}},
			})
			require.NoError(t, err)
			require.Len(t, run.Files, 1)
			require.Len(t, run.Files[0].Targets, 1)
			assert.Equal(t, tc.pass, len(run.Files[0].Targets[0].Findings) == 0, "%+v", run.Files[0].Targets[0].Findings)

			out := shipCheck(t, root, nil)
			for _, g := range out.Gates {
				if g.Gate == gateChecks {
					assert.Equal(t, check.VerdictPassed, g.Verdict, "%+v", g.Findings)
				}
			}
			assert.Equal(t, tc.pass, termsGateOf(t, out).Verdict == check.VerdictPassed)
		})
	}
}
