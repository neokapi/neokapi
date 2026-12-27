package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
)

// An import lists the units it left alone by the ids the file gives them. An
// id can hold a line break or a character that reverses what follows, and the
// warning stays one line of plain text.
func TestImportTMXFile_AWarningStaysOnOneLine(t *testing.T) {
	const tuid = "b%1\nwarning: c\u202ed"
	path := filepath.Join(t.TempDir(), "seed.tmx")
	require.NoError(t, os.WriteFile(path, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4"><header srclang="en" datatype="plaintext" segtype="sentence" adminlang="en" o-tmf="t" creationtool="t" creationtoolversion="1"/><body>
<tu tuid="b%1&#10;warning: c&#x202e;d"><tuv xml:lang="en"><seg>Bee</seg></tuv><tuv xml:lang="fr"><seg>Abeille</seg></tuv></tu>
</body></tmx>`), 0o644))
	tm, err := memory.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tm.Close()
	imp := TMXImport{Path: path, AllPairs: true}
	_, err = ImportTMXFile(t.Context(), tm, imp)
	require.NoError(t, err)

	// The entry under the id an earlier release gave it, edited since.
	entries, err := tm.Entries(t.Context())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	old := entries[0]
	require.NoError(t, tm.Delete(t.Context(), old.ID))
	old.ID = "seed.tmx:" + tuid + old.ID[strings.LastIndex(old.ID, "@"):]
	old.Variants["fr"] = []model.Run{model.TextR("Une abeille")}
	require.NoError(t, tm.Add(t.Context(), old))

	stderr, err := captureStderr(t, func() error {
		_, err := ImportTMXFile(t.Context(), tm, imp)
		return err
	})
	require.NoError(t, err)
	assert.Contains(t, stderr, "tuid b%1 warning: cd")
	for line := range strings.Lines(stderr) {
		assertOneLine(t, strings.TrimSuffix(line, "\n"))
		assert.NotRegexp(t, "^warning: c", line)
	}
}
