package formats_test

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/safeio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Some programs give each folder of a package an entry of its own, with an
// empty compressed stream in it. Each writer of a package format has to write
// such a file back.
func TestPackageWithFolderEntriesIsWritten(t *testing.T) {
	for _, tc := range []sourceEditCase{
		{format: "openxml", inputFile: "openxml/testdata/simple.docx", from: "normal", to: "plain"},
		{format: "epub", inputFile: "epub/testdata/minimal.epub", from: "paragraph", to: "section"},
		{format: "odf", inputFile: "odf/testdata/simple.odt", from: "a", to: "o"},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			plain, err := os.ReadFile(tc.inputFile)
			require.NoError(t, err)
			input := withFolderEntry(t, plain)
			for _, wired := range []bool{true, false} {
				out, edits := runSourceEdit(t, tc, input, wired)
				require.Positive(t, edits)
				got := zipMembers(t, out)
				assert.Contains(t, got, folderEntry)
				assert.Len(t, got, len(zipMembers(t, input)))
			}
		})
	}
}

const folderEntry = "folder/"

// withFolderEntry returns the package data with a folder's entry that holds an
// empty compressed stream. The writer of archive/zip gives a folder no data, so
// the entry is written under another name of the same length.
func withFolderEntry(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		require.NoError(t, safeio.CopyEntry(zw, f))
	}
	_, err = zw.CreateHeader(&zip.FileHeader{Name: "folder_", Method: zip.Deflate})
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return bytes.ReplaceAll(buf.Bytes(), []byte("folder_"), []byte(folderEntry))
}
