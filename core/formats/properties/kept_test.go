package properties_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/properties"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// The tests below hold a value to what it keeps at its ends. The rule for a
// space at the start is the one of java.util.Properties: load skips the white
// space after the separator, and store writes a space that starts a value
// with a backslash before it.

// editDocument is a small catalog with each separator form and a value
// continued on a second line.
const editDocument = "# Application strings\n" +
	"app.title = Hello World\n" +
	"app.note:Read the guide\n" +
	"app.label Welcome back\n" +
	"app.long = Read the guide \\\n" +
	"    before you order\n"

// readValues reads doc and returns the value of each entry, in order.
func readValues(t *testing.T, doc string) []string {
	t.Helper()
	ctx := t.Context()
	reader := properties.NewReader()
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(doc, model.LocaleEnglish)))
	defer reader.Close()
	return testutil.BlockTexts(testutil.CollectBlocks(t, reader.Read(ctx)))
}

// writeEdited reads doc with a skeleton, gives the entry at index at the
// value edit returns for it, and writes the document. A nil edit writes the
// document as it was read.
func writeEdited(t *testing.T, doc string, at int, edit func(value string) string) string {
	t.Helper()
	ctx := t.Context()
	reader := properties.NewReader()
	writer := properties.NewWriter()
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)

	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(doc, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())

	if edit != nil {
		blocks := testutil.FilterBlocks(parts)
		require.Greater(t, len(blocks), at)
		blocks[at].SetSourceText(edit(blocks[at].SourceText()))
	}

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return buf.String()
}

// TestEditedValue_KeepsWhiteSpaceAtItsEnds gives each entry of a document a
// value that starts or ends with white space, writes the document and reads
// it back. Every other entry reads back as it was.
func TestEditedValue_KeepsWhiteSpaceAtItsEnds(t *testing.T) {
	before := readValues(t, editDocument)
	require.Len(t, before, 4)
	for _, edge := range []struct{ name, before, after string }{
		{"a space at the start", " ", ""},
		{"two spaces at the start", "  ", ""},
		{"a tab at the start", "\t", ""},
		{"a space at the end", "", " "},
		{"a line break at the end", "", "\n"},
	} {
		t.Run(edge.name, func(t *testing.T) {
			for at, value := range before {
				given := edge.before + value + edge.after
				out := writeEdited(t, editDocument, at, func(string) string { return given })
				want := append([]string(nil), before...)
				want[at] = given
				assert.Equal(t, want, readValues(t, out), "entry %d, written as %q", at, out)
			}
		})
	}
}

// TestEditedValue_ASpaceAtTheStartIsWrittenAsStoreWritesIt pins the bytes of
// an edited value that starts with a space, and of one that holds a space
// elsewhere.
func TestEditedValue_ASpaceAtTheStartIsWrittenAsStoreWritesIt(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"the first space takes a backslash", " Hello", `\ Hello`},
		{"only the first of two spaces takes one", "  Hello", `\  Hello`},
		{"a space inside or at the end takes none", "Hello World ", `Hello World `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := writeEdited(t, editDocument, 0, func(string) string { return tc.value })
			assert.Contains(t, out, "app.title = "+tc.want+"\n")
			assert.Equal(t, tc.value, readValues(t, out)[0])
		})
	}
}

// TestReadValue_ABackslashBeforeASpaceIsTheSpace pins how the reader reads
// the escape the writer writes, wherever a document holds it.
func TestReadValue_ABackslashBeforeASpaceIsTheSpace(t *testing.T) {
	for _, tc := range []struct{ name, line, want string }{
		{"after the separator", `key = \ Hello`, " Hello"},
		{"after the separator, with a second space", `key = \  Hello`, "  Hello"},
		{"with no space before the backslash", `key=\ Hello`, " Hello"},
		{"inside the value", `key = Hello\ World`, "Hello World"},
		{"after a doubled backslash, which is a backslash", `key = Hello\\ World`, `Hello\ World`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, readValues(t, tc.line))
		})
	}
}

// escapesDocument holds a value of each spelling the writer leaves to the
// document: escapes, a continued line, and a space after a backslash.
const escapesDocument = "# Escapes\n" +
	"lead = \\ starts with a space\n" +
	"mid:one\\ two\n" +
	"unknown = see \\w and \\{0\\}\n" +
	"java = http\\://example.com/\\#top\n" +
	"slash = C:\\\\temp\\\\new\n" +
	"uni = caf\\u00e9\n" +
	"long = first \\\n" +
	"    \\ second\n"

// TestUneditedDocument_WritesItsOwnBytes reads and writes every fixture of
// the package, and a document of escapes, with no edit. Each comes back byte
// for byte.
func TestUneditedDocument_WritesItsOwnBytes(t *testing.T) {
	docs := map[string]string{"escapes": escapesDocument, "edit document": editDocument}
	fixtures, err := filepath.Glob(filepath.Join("testdata", "*.properties"))
	require.NoError(t, err)
	require.NotEmpty(t, fixtures)
	for _, path := range fixtures {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		docs[filepath.Base(path)] = string(data)
	}
	for name, doc := range docs {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, doc, writeEdited(t, doc, 0, nil))
		})
	}
}

// TestEditedValue_LeavesEveryOtherEntryItsBytes edits one value of the
// document of escapes. Only that value's bytes change.
func TestEditedValue_LeavesEveryOtherEntryItsBytes(t *testing.T) {
	out := writeEdited(t, escapesDocument, 0, func(value string) string { return value + " now" })
	want := "# Escapes\n" +
		"lead = \\ starts with a space now\n" +
		escapesDocument[len("# Escapes\nlead = \\ starts with a space\n"):]
	assert.Equal(t, want, out)
}
