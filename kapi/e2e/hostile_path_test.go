//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A project can name a file with a line break and an escape sequence. Every
// line kapi prints about such a file, an error, a warning or a listing, shows
// the name escaped: no control character reaches the terminal, and the name
// cannot start a line of its own.
func TestAFileNameCannotForgeOutput(t *testing.T) {
	const forged = "FORGED"
	hostile := "x\n\x1b[2K\x1b[1A" + forged + "\a.json"

	for _, tc := range []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{"a file that does not parse", func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte(`{"a": `), 0o644))
		}},
		{"a file that cannot be opened", func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root opens a file whatever its mode")
			}
			require.NoError(t, os.WriteFile(path, []byte(`{"a": "b"}`), 0o000))
			t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "kapi.yaml"), []byte(`version: v1
name: hostile
defaults:
  source_language: en
  target_languages: [nb]
collections:
  - name: notes
    base: notes
    content:
      - path: "*.json"
        format:
          name: json
`), 0o644))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "notes"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "notes", "ok.json"), []byte(`{"title": "Hello"}`), 0o644))
			tc.write(t, filepath.Join(dir, "notes", hostile))

			for _, args := range [][]string{
				{"ls", "-p", dir},
				{"check", "-p", dir},
				{"status", "-p", dir},
				{"inspect", filepath.Join(dir, "notes", hostile)},
			} {
				t.Run(args[0], func(t *testing.T) {
					cmd := exec.Command(kapiBin, args...)
					cmd.Env = append(os.Environ(), isoEnv...)
					out, _ := cmd.CombinedOutput()
					assert.Contains(t, string(out), `\x1b[2K\x1b[1AFORGED\a.json`, "the name is shown escaped:\n%s", out)
					for _, r := range string(out) {
						if r == '\n' {
							continue
						}
						assert.False(t, r < 0x20 || (r >= 0x7f && r < 0xa0), "control character %U in:\n%q", r, out)
					}
					for line := range strings.SplitSeq(string(out), "\n") {
						assert.False(t, strings.HasPrefix(strings.TrimSpace(line), forged), "the name started a line:\n%s", out)
					}
				})
			}
		})
	}
}
