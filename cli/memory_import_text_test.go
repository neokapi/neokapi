package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host"
)

// The text output of an import states the store in words, and a store in a file
// with its path from the current folder.
func TestMemoryImport_StatesTheStore(t *testing.T) {
	const tmx = `<?xml version="1.0"?><tmx version="1.4"><header srclang="en" datatype="plaintext" segtype="sentence" adminlang="en" o-tmf="x" creationtool="x" creationtoolversion="1"/>` +
		`<body><tu><tuv xml:lang="en"><seg>Harbour</seg></tuv><tuv xml:lang="fr"><seg>Port</seg></tuv></tu></body></tmx>`
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"the project's own", nil, "Imported 1 entries into the project's content memory (total: 1)\n"},
		{"by name", []string{"--name", "harbour"}, "Imported 1 entries into the content memory \"harbour\" (total: 1)\n"},
		{"in a file", []string{"--file", "store/harbour.db"}, "Imported 1 entries into " + filepath.Join("store", "harbour.db") + " (total: 1)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte("version: v1\nname: import-text\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(root, "words.tmx"), []byte(tmx), 0o644))
			require.NoError(t, os.Mkdir(filepath.Join(root, "store"), 0o755))
			t.Chdir(root)
			t.Setenv(host.EnvDataDir, t.TempDir())
			t.Setenv("KAPI_NO_PROJECT", "")

			a := &App{}
			defer a.Shutdown()
			cmd := NewMemoryCmd(a)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"import", "words.tmx", "-s", "en", "-t", "fr"}, tc.args...))
			require.NoError(t, cmd.Execute(), out.String())
			assert.Equal(t, tc.want, out.String())
		})
	}
}
