//go:build e2e && onnx

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGrammarCheckWithItsModel uses the grammar rule the way a person does: it
// installs the kapi-check plugin, downloads the model and checks a text.
//
// scripts/test-grammar-model.sh runs it. KAPI_CHECK_TARBALL is the archive that
// scripts/package-check-plugin.sh writes, and the test serves it with a registry
// index of its own. The model comes from its publisher. With KAPI_MODELS_CACHE
// set, the files stay in that directory, and a later run uses them.
//
// The tag onnx leaves the test out of `make test-e2e-kapi`, which has no such
// archive. There is no skip: without the archive or the model the test fails.
func TestGrammarCheckWithItsModel(t *testing.T) {
	tarball := os.Getenv("KAPI_CHECK_TARBALL")
	require.NotEmpty(t, tarball, "set KAPI_CHECK_TARBALL to the archive of scripts/package-check-plugin.sh")
	archive, err := os.ReadFile(tarball)
	require.NoError(t, err)

	dir := t.TempDir()
	models := os.Getenv("KAPI_MODELS_CACHE")
	if models == "" {
		models = filepath.Join(dir, "models")
	}
	run := func(models string, args ...string) (stdout, stderr string, exit int) {
		t.Helper()
		cmd := exec.Command(kapiBin, args...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), isoEnv...),
			"KAPI_PLUGINS_DIR="+filepath.Join(dir, "plugins"), "KAPI_MODELS_CACHE="+models)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			var failed *exec.ExitError
			require.ErrorAs(t, err, &failed)
		}
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	mux.HandleFunc("/kapi-check.tar.gz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })
	mux.HandleFunc("/plugins.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"schema":2,"plugins":{"check":{"versions":{"0.0.0":{"channel":"stable",
			"platforms":{"%s/%s":{"url":"%s/kapi-check.tar.gz","sha256":"%x"}}}}}}}`,
			runtime.GOOS, runtime.GOARCH, server.URL, sha256.Sum256(archive))
	})
	_, stderr, exit := run(models, "plugins", "install", "check", "--index", server.URL+"/plugins.json", "--unsafe")
	require.Zero(t, exit, stderr)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "schedules.md"), []byte(`# Schedules

The schedule decided that the job runs at night. The report was written by the server.

You decide when the job runs. The server returns a list of jobs, and a check reports each error.

A plugin that reads the file knows the language of each block.
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "words.yaml"), []byte("name: Words\nterms:\n  - {term: sign up, replacement: register}\n  - {term: company}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "signup.md"), []byte("Nobody signs up twice, and he founded two companies.\n"), 0o600))
	check := []string{"check", "--grammar", "--json", "schedules.md"}

	_, stderr, exit = run(filepath.Join(dir, "no-models"), check...)
	assert.Equal(t, 1, exit)
	assert.Contains(t, stderr, "kapi models pull check/kniv-v8-small-en")

	_, stderr, exit = run(models, "models", "pull", "check/kniv-v8-small-en")
	require.Zero(t, exit, stderr)

	type report struct {
		Findings []struct {
			Rule     string
			Location struct {
				Block   string
				Snippet string
				Anchor  struct{ Start, End struct{ Run, Offset int } }
			}
		}
	}
	findings := func(args ...string) (got []string) {
		t.Helper()
		stdout, stderr, exit := run(models, args...)
		require.Zero(t, exit, stderr)
		var r report
		require.NoError(t, json.Unmarshal([]byte(stdout), &r), stdout)
		for _, f := range r.Findings {
			at := f.Location.Anchor
			got = append(got, fmt.Sprintf("%s %s %d:%d-%d:%d %s", f.Rule, f.Location.Block,
				at.Start.Run, at.Start.Offset, at.End.Run, at.End.Offset, f.Location.Snippet))
		}
		return got
	}
	assert.Equal(t, []string{
		"grammar.thing-as-person schedules/p 0:13-0:20 decided",
		"grammar.thing-as-person schedules/p#3 0:29-0:34 knows",
	}, findings(check...))
	assert.Equal(t, []string{
		"grammar.unlisted-form p 0:7-0:15 signs up",
		"grammar.unlisted-form p 0:42-0:51 companies",
	}, findings("check", "--grammar", "--json", "--profile-file", "words.yaml", "signup.md"))
}
