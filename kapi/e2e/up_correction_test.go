//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A correction is outdated once its original changes, whether somebody typed it
// into the translated file or wrote it with `kapi apply`: `kapi check --ship`
// fails, and the runs leave the wording for a person. The project has no ship
// gate. A new draft that somebody asks for replaces the correction, and so does
// other wording in the file. A changed original that arrives with its
// translation passes.
func TestUpKeepsACorrectionOnceItsOriginalChanged(t *testing.T) {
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

	ships := func(want int) string {
		t.Helper()
		out, code := kapi("check", "--ship")
		assert.Equal(t, want, code, "%s", out)
		return out
	}

	writeFile(t, dir, "src/app_en.json", `{"fleet": "Fleet", "save": "Save"}`)
	up()
	for _, tt := range []struct {
		name, correction, changed string
		corrects                  func(text string)
	}{
		{"typed", "Toute la flotte", "Our fleet", func(text string) {
			writeFile(t, dir, "src/app_fr.json", `{"fleet": "`+text+`", "save": "Enregistrer"}`)
			up()
		}},
		{"applied", "Notre flotte entière", "The whole fleet", func(text string) {
			out, code := kapi("inspect", "src/app_en.json", "--json")
			require.Zero(t, code, "%s", out)
			var blocks []struct {
				Ref      map[string]string
				Rev      string
				Editions map[string]struct{ Rev string }
			}
			require.NoError(t, json.Unmarshal([]byte(out), &blocks), out)
			at := blocks[0].Ref
			require.Equal(t, "fleet", at["block"])
			at["edition"] = "fr"
			edits, err := json.Marshal(map[string]any{"ops": []any{map[string]any{"op": "set_content", "at": at,
				"if_match": blocks[0].Editions["fr"].Rev, "basis": blocks[0].Rev, "text": text}}})
			require.NoError(t, err)
			writeFile(t, dir, "edits.json", string(edits))
			out, code = kapi("apply", "edits.json")
			require.Zero(t, code, "%s", out)
		}},
	} {
		tt.corrects(tt.correction)
		require.Contains(t, file(), tt.correction, tt.name)
		ships(0)

		writeFile(t, dir, "src/app_en.json", `{"fleet": "`+tt.changed+`", "save": "Save"}`)
		assert.Contains(t, ships(3), "1 block(s) stale")
		out, code := kapi("up", "--plan")
		assert.Zero(t, code, "%s", out)
		assert.Contains(t, out, "1 block(s) wait for a person")
		for range 2 {
			up()
			assert.Contains(t, file(), tt.correction, tt.name)
			assert.Contains(t, file(), "Enregistrer")
			assert.Contains(t, ships(3), "1 block(s) stale")
		}
		out, code = kapi("status", "--review")
		assert.Zero(t, code, "%s", out)
		assert.Contains(t, out, "1 of them wait for a person")

		out, code = kapi("context", "redraft", "decision:src/app_en.json|fleet|fr")
		require.Zero(t, code, "%s", out)
		up()
		assert.NotContains(t, file(), tt.correction, tt.name)
		assert.Contains(t, file(), "⟦fr⟧")
	}

	writeFile(t, dir, "src/app_en.json", `{"fleet": "All ships", "save": "Save"}`)
	writeFile(t, dir, "src/app_fr.json", `{"fleet": "Tous les navires", "save": "Enregistrer"}`)
	pulled := file()
	for range 2 {
		ships(0)
		up()
		assert.Equal(t, pulled, file())
	}
}
