// Package claimtest has the helpers of the tests that give a reader a file whose
// numbers no real one has, and measure how the work grows with the file.
package claimtest

import (
	"archive/zip"
	"bytes"
	"io"
	"maps"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// Zip is an archive of files, by their names, stored as they are.
func Zip(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		require.NoError(t, err)
		_, err = io.WriteString(w, content)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.String()
}

// OfficeFile is an Office file whose main part is content, of the content type
// contentType, with more parts beside it.
func OfficeFile(t *testing.T, main, contentType, content string, more map[string]string) string {
	t.Helper()
	const pkg = "http://schemas.openxmlformats.org/package/2006/"
	files := map[string]string{
		"[Content_Types].xml": `<Types xmlns="` + pkg + `content-types"><Default Extension="xml" ContentType="application/xml"/>` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Override PartName="/` + main + `" ContentType="application/vnd.openxmlformats-officedocument.` + contentType + `.main+xml"/>` +
			`<Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/></Types>`,
		"_rels/.rels": `<Relationships xmlns="` + pkg + `relationships"><Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="` + main + `"/></Relationships>`,
		main: content,
	}
	maps.Copy(files, more)
	return Zip(t, files)
}

// Work runs do and returns what it cost: how much it allocated.
func Work(do func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	do()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Read is what r reads from file. Tags is set for a reader that reads the file
// tag by tag, to write it back.
func Read(t *testing.T, r format.DataFormatReader, tags bool, file string) []*model.Part {
	t.Helper()
	if s, ok := r.(format.SkeletonStoreEmitter); ok && tags {
		store := format.NewMemorySkeletonStore()
		defer store.Close()
		s.SetSkeletonStore(store)
	}
	require.NoError(t, format.OpenDocument(t.Context(), r, testutil.RawDocFromString(file, model.LocaleEnglish)))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}
