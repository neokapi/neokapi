//go:build e2e

package e2e

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A correction typed into the translated file is outdated once its original
// changes: `kapi check --ship` fails, and the next run translates the text again.
// The project has no ship gate. A changed original that arrives with its
// translation passes, and the run leaves it.
func TestUpTranslatesACorrectionAgainOnceItsOriginalChanged(t *testing.T) {
	dir, dataRoot, _ := newUpProject(t, `version: v1
name: up-correction-e2e
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: app
    path: src/app_en.json
    target: src/app_{lang}.json
`)
	kapi := func(args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(kapiBin, append(args, "-p", "kapi.yaml")...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), isoEnv...), "KAPI_ACTOR=agent",
			"KAPI_DATA_DIR="+dataRoot, "KAPI_AI_PROVIDER=demo", "ANTHROPIC_API_KEY=", "OPENAI_API_KEY=")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			require.NoError(t, err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	up := func() {
		t.Helper()
		out, code := kapi("up")
		require.Zero(t, code, "%s", out)
	}
	file := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "src", "app_fr.json"))
		require.NoError(t, err)
		return string(data)
	}

	writeFile(t, dir, "src/app_en.json", `{"fleet": "Fleet", "save": "Save"}`)
	up()
	writeFile(t, dir, "src/app_fr.json", `{"fleet": "Toute la flotte", "save": "Enregistrer"}`)
	up()
	out, code := kapi("check", "--ship")
	assert.Zero(t, code, "%s", out)

	writeFile(t, dir, "src/app_en.json", `{"fleet": "Our fleet", "save": "Save"}`)
	out, code = kapi("check", "--ship")
	assert.Equal(t, 3, code, "%s", out)
	assert.Contains(t, out, "1 block(s) stale")
	up()
	assert.NotContains(t, file(), "Toute la flotte")
	assert.Contains(t, file(), "⟦fr⟧ Our")
	assert.Contains(t, file(), "Enregistrer")
	out, code = kapi("check", "--ship")
	assert.Zero(t, code, "%s", out)

	writeFile(t, dir, "src/app_en.json", `{"fleet": "All ships", "save": "Save"}`)
	writeFile(t, dir, "src/app_fr.json", `{"fleet": "Tous les navires", "save": "Enregistrer"}`)
	pulled := file()
	for range 2 {
		out, code = kapi("check", "--ship")
		assert.Zero(t, code, "%s", out)
		up()
		assert.Equal(t, pulled, file())
	}
}
