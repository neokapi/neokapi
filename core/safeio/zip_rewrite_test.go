package safeio_test

import (
	"archive/zip"
	"bytes"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/safeio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rewriteArchive copies every entry of src through RewriteHeader, the way a
// format writer rewrites the entries it changed.
func rewriteArchive(t *testing.T, src []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		data, err := safeio.DefaultZipLimits.ReadEntry(f)
		require.NoError(t, err)
		w, err := zw.CreateHeader(safeio.RewriteHeader(&f.FileHeader))
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// TestRewriteHeaderIsAFixedPoint checks that rewriting an archive written the
// same way changes nothing. A copied header keeps the extended-timestamp field
// CreateHeader added, and CreateHeader adds another after it, so a plain copy
// grows each entry by one field on every rewrite.
func TestRewriteHeaderIsAFixedPoint(t *testing.T) {
	t.Parallel()
	modified := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	// An unrelated extra field, which must survive.
	other := []byte{0x0a, 0x00, 0x02, 0x00, 0xab, 0xcd}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{
		Name:     "word/document.xml",
		Method:   zip.Deflate,
		Modified: modified,
		Extra:    other,
	})
	require.NoError(t, err)
	_, err = w.Write([]byte("<w:document/>"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	once := rewriteArchive(t, buf.Bytes())
	twice := rewriteArchive(t, once)
	assert.Equal(t, once, twice)

	zr, err := zip.NewReader(bytes.NewReader(twice), int64(len(twice)))
	require.NoError(t, err)
	require.Len(t, zr.File, 1)
	assert.True(t, bytes.HasPrefix(zr.File[0].Extra, other), "the unrelated extra field is kept")
	assert.True(t, zr.File[0].Modified.Equal(modified), "the modification time is kept")
}

// archiveWithFolder returns an archive with a folder's entry that holds an
// empty compressed stream, as Java's ZipOutputStream writes it, and one file.
// The writer of archive/zip gives a folder no data, so the entry is written
// under another name of the same length.
func archiveWithFolder(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_, err := zw.CreateHeader(&zip.FileHeader{Name: "word_", Method: zip.Deflate})
	require.NoError(t, err)
	w, err := zw.Create("word/document.xml")
	require.NoError(t, err)
	_, err = w.Write([]byte("<w:document/>"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return bytes.ReplaceAll(buf.Bytes(), []byte("word_"), []byte("word/"))
}

func TestCopyEntryWritesAFolderWithoutData(t *testing.T) {
	t.Parallel()
	src := archiveWithFolder(t)
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	require.NoError(t, err)
	require.NotZero(t, zr.File[0].CompressedSize64, "the folder's entry holds an empty compressed stream")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		require.NoError(t, safeio.CopyEntry(zw, f))
	}
	require.NoError(t, zw.Close())

	got, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	require.Len(t, got.File, 2)
	assert.Equal(t, "word/", got.File[0].Name)
	assert.Zero(t, got.File[0].CompressedSize64)
	assert.Equal(t, zr.File[1].CRC32, got.File[1].CRC32)
	assert.Equal(t, zr.File[1].CompressedSize64, got.File[1].CompressedSize64)
}

// A name that ends in a slash with data behind it is refused, not written
// without the data.
func TestCopyEntryRefusesAFolderThatHoldsData(t *testing.T) {
	t.Parallel()
	src := bytes.ReplaceAll(archiveWithFolder(t), []byte("word/document.xml"), []byte("word/documentxml/"))
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	require.NoError(t, err)
	require.Equal(t, "word/documentxml/", zr.File[1].Name)
	require.NotZero(t, zr.File[1].UncompressedSize64)

	assert.Error(t, safeio.CopyEntry(zip.NewWriter(&bytes.Buffer{}), zr.File[1]))
}

// RewriteEntry copies an entry whose content stays the same with its header and
// its compressed bytes, and writes any other content deflated.
func TestRewriteEntry(t *testing.T) {
	t.Parallel()
	const content = "<w:document/>"
	var src bytes.Buffer
	zw := zip.NewWriter(&src)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "word/document.xml", Method: zip.Store, Modified: time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)})
	require.NoError(t, err)
	_, err = w.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	zr, err := zip.NewReader(bytes.NewReader(src.Bytes()), int64(src.Len()))
	require.NoError(t, err)

	rewritten := func(content string) *zip.File {
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		require.NoError(t, safeio.RewriteEntry(zw, zr.File[0], []byte(content)))
		require.NoError(t, zw.Close())
		got, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
		require.NoError(t, err)
		require.Len(t, got.File, 1)
		return got.File[0]
	}

	same := rewritten(content)
	assert.Equal(t, zr.File[0].FileHeader, same.FileHeader)

	other := rewritten("<w:documents/>")
	assert.Equal(t, zip.Deflate, other.Method)
	data, err := safeio.DefaultZipLimits.ReadEntry(other)
	require.NoError(t, err)
	assert.Equal(t, "<w:documents/>", string(data))
}
