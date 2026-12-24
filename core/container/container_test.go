package container_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type entry struct {
	name string
	data []byte
}

func makeZip(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		require.NoError(t, err)
		_, err = w.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func makeTar(t *testing.T, entries []entry, gzipped bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	var out io.Writer = &buf
	var gz *gzip.Writer
	if gzipped {
		gz = gzip.NewWriter(&buf)
		out = gz
	}
	tw := tar.NewWriter(out)
	for _, e := range entries {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data))}))
		_, err := tw.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	if gz != nil {
		require.NoError(t, gz.Close())
	}
	return buf.Bytes()
}

func names(entries []container.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func TestIsContainerPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"a.zip", true}, {"a.tar", true}, {"a.tgz", true}, {"a.tar.gz", true},
		{"A.ZIP", true}, {"deep/b.tar.gz", true},
		{"a.json", false}, {"a.docx", false}, {"a.gz", false}, {"a", false},
	} {
		assert.Equalf(t, tc.want, container.IsContainerPath(tc.path), "path %q", tc.path)
	}
}

func TestDetect(t *testing.T) {
	assert.Equal(t, container.KindZip, container.Detect(makeZip(t, []entry{{"a", []byte("x")}})))
	assert.Equal(t, container.KindTar, container.Detect(makeTar(t, []entry{{"a", []byte("x")}}, false)))
	assert.Equal(t, container.KindTarGz, container.Detect(makeTar(t, []entry{{"a", []byte("x")}}, true)))
	assert.Equal(t, container.KindUnknown, container.Detect([]byte("not an archive")))
}

func TestEnumerateZip(t *testing.T) {
	data := makeZip(t, []entry{
		{"a/en.json", []byte(`{"k":"v"}`)},
		{"b/readme.md", []byte("# hi")},
	})
	kind, entries, err := container.Enumerate(data)
	require.NoError(t, err)
	assert.Equal(t, container.KindZip, kind)
	assert.Equal(t, []string{"a/en.json", "b/readme.md"}, names(entries))
	assert.Equal(t, []byte(`{"k":"v"}`), entries[0].Data)
}

func TestEnumerateUnknownErrors(t *testing.T) {
	_, _, err := container.Enumerate([]byte("garbage bytes that are not an archive"))
	require.Error(t, err)
}

// writeFile writes data to a temp file and returns its path. Transform is
// path-based because it streams the archive from disk rather than buffering it.
func writeFile(t *testing.T, data []byte, ext string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "arc"+ext)
	require.NoError(t, os.WriteFile(p, data, 0o644))
	return p
}

// upperJSON replaces .json entries with uppercased bytes and copies everything
// else through (without reading it).
func upperJSON(name string, read func() ([]byte, error)) ([]byte, bool, error) {
	if filepath.Ext(name) != ".json" {
		return nil, false, nil
	}
	b, err := read()
	if err != nil {
		return nil, false, err
	}
	return bytes.ToUpper(b), true, nil
}

// TestTransform* are the barrier-sink fidelity guarantee: a replaced entry
// carries new bytes; every other member is byte-for-byte intact.
func TestTransformZip(t *testing.T) {
	pngSrc := []byte("\x89PNG\r\n\x1a\nbinary-1234")
	binSrc := []byte("\x00\x01opaque")
	path := writeFile(t, makeZip(t, []entry{
		{"en.json", []byte(`{"greeting":"hello"}`)},
		{"logo.png", pngSrc},
		{"data.bin", binSrc},
	}), ".zip")

	var out bytes.Buffer
	require.NoError(t, container.Transform(path, &out, upperJSON))

	got := readZip(t, out.Bytes())
	assert.Equal(t, `{"GREETING":"HELLO"}`, string(got["en.json"]))
	assert.Equal(t, pngSrc, got["logo.png"], "untouched binary must be byte-identical")
	assert.Equal(t, binSrc, got["data.bin"])
}

func TestTransformTar(t *testing.T) {
	for _, gz := range []bool{false, true} {
		name := map[bool]string{false: "tar", true: "tar.gz"}[gz]
		ext := map[bool]string{false: ".tar", true: ".tar.gz"}[gz]
		t.Run(name, func(t *testing.T) {
			binSrc := []byte("\x00opaque")
			path := writeFile(t, makeTar(t, []entry{
				{"en.json", []byte(`{"greeting":"hei"}`)},
				{"data.bin", binSrc},
			}, gz), ext)

			var out bytes.Buffer
			require.NoError(t, container.Transform(path, &out, upperJSON))

			got := readTar(t, out.Bytes(), gz)
			assert.Equal(t, `{"GREETING":"HEI"}`, string(got["en.json"]))
			assert.Equal(t, binSrc, got["data.bin"])
		})
	}
}

func TestTransformRejectsPathTraversal(t *testing.T) {
	path := writeFile(t, makeZip(t, []entry{{"../evil", []byte("x")}}), ".zip")
	var out bytes.Buffer
	err := container.Transform(path, &out, upperJSON)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsafe entry name")
}

func TestOpenEntry(t *testing.T) {
	entries := []entry{
		{"a/en.json", []byte(`{"k":"v"}`)},
		{"b/logo.png", []byte("\x89PNGbinary")},
	}
	cases := []struct {
		name string
		path string
	}{
		{"zip", writeFile(t, makeZip(t, entries), ".zip")},
		{"tar", writeFile(t, makeTar(t, entries, false), ".tar")},
		{"tar.gz", writeFile(t, makeTar(t, entries, true), ".tar.gz")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, kind, err := container.OpenEntry(tc.path, "a/en.json")
			require.NoError(t, err)
			assert.NotEqual(t, container.KindUnknown, kind)
			assert.Equal(t, []byte(`{"k":"v"}`), b)

			// Binary entry round-trips exactly.
			b2, _, err := container.OpenEntry(tc.path, "b/logo.png")
			require.NoError(t, err)
			assert.Equal(t, []byte("\x89PNGbinary"), b2)

			// Missing entry.
			_, _, err = container.OpenEntry(tc.path, "nope.json")
			require.ErrorIs(t, err, container.ErrEntryNotFound)
		})
	}
}

func TestListEntries(t *testing.T) {
	entries := []entry{
		{"a/en.json", []byte(`{"k":"v"}`)},
		{"b/logo.png", []byte("\x89PNGbinary")},
	}
	for _, tc := range []struct {
		name string
		path string
	}{
		{"zip", writeFile(t, makeZip(t, entries), ".zip")},
		{"tar", writeFile(t, makeTar(t, entries, false), ".tar")},
		{"tar.gz", writeFile(t, makeTar(t, entries, true), ".tar.gz")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, hdrs, err := container.ListEntries(tc.path)
			require.NoError(t, err)
			got := map[string]int64{}
			for _, h := range hdrs {
				got[h.Name] = h.Size
			}
			assert.Equal(t, int64(len(`{"k":"v"}`)), got["a/en.json"])
			assert.Equal(t, int64(len("\x89PNGbinary")), got["b/logo.png"])
		})
	}
}

func TestOpenEntryRejectsTraversal(t *testing.T) {
	path := writeFile(t, makeZip(t, []entry{{"ok.json", []byte("{}")}}), ".zip")
	_, _, err := container.OpenEntry(path, "../escape")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsafe entry name")
}

func TestEnumerateRejectsPathTraversal(t *testing.T) {
	for _, bad := range []string{"../evil.txt", "a/../../evil", "/etc/passwd", "..\\evil"} {
		t.Run(bad, func(t *testing.T) {
			data := makeZip(t, []entry{{bad, []byte("x")}})
			_, _, err := container.Enumerate(data)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unsafe entry name")
		})
	}
	// A normal nested path is fine.
	data := makeZip(t, []entry{{"a/b/ok.json", []byte("{}")}})
	_, entries, err := container.Enumerate(data)
	require.NoError(t, err)
	assert.Equal(t, []string{"a/b/ok.json"}, names(entries))
}

func TestTransformNoReplacementsRoundTrips(t *testing.T) {
	path := writeFile(t, makeZip(t, []entry{
		{"a.json", []byte(`{"k":"v"}`)}, {"b.bin", []byte("\x00\x01")},
	}), ".zip")
	var out bytes.Buffer
	require.NoError(t, container.Transform(path, &out, func(string, func() ([]byte, error)) ([]byte, bool, error) {
		return nil, false, nil
	}))
	got := readZip(t, out.Bytes())
	assert.Equal(t, []byte(`{"k":"v"}`), got["a.json"])
	assert.Equal(t, []byte("\x00\x01"), got["b.bin"])
}

// A folder's entry can hold an empty compressed stream, as Java's
// ZipOutputStream writes it. The writer of archive/zip gives a folder no data,
// so the entry is written under another name of the same length.
func TestTransformZipWithAFolderEntry(t *testing.T) {
	data := bytes.ReplaceAll(makeZip(t, []entry{
		{"folder_", nil}, {"en.json", []byte(`{"greeting":"hello"}`)},
	}), []byte("folder_"), []byte("folder/"))

	var out bytes.Buffer
	require.NoError(t, container.Transform(writeFile(t, data, ".zip"), &out, upperJSON))
	got := readZip(t, out.Bytes())
	assert.Contains(t, got, "folder/")
	assert.Equal(t, `{"GREETING":"HELLO"}`, string(got["en.json"]))
}

func readZip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	out := make(map[string][]byte)
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = b
	}
	return out
}

func readTar(t *testing.T, data []byte, gzipped bool) map[string][]byte {
	t.Helper()
	var src io.Reader = bytes.NewReader(data)
	if gzipped {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		require.NoError(t, err)
		defer gz.Close()
		src = gz
	}
	tr := tar.NewReader(src)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		b, _ := io.ReadAll(tr)
		out[hdr.Name] = b
	}
	return out
}
