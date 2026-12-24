package filehome_test

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/formats/openxml"
	"github.com/neokapi/neokapi/core/model"
)

// A Word file that holds tracked changes is not edited: its writer would accept
// them all. An edit is refused with that reason, in a preview too, and nothing
// is written, whether the file is the document, a member of an archive or the
// file of a translation.
func TestFileHome_AWordFileWithTrackedChangesIsNotEdited(t *testing.T) {
	testdata := filepath.Join("..", "..", "formats", "openxml", "testdata")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(testdata, name))
		require.NoError(t, err)
		return string(b)
	}
	tracked, plain := read("tracked-changes.docx"), read("simple.docx")
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	w, err := z.Create("contract.docx")
	require.NoError(t, err)
	_, err = w.Write([]byte(tracked))
	require.NoError(t, err)
	require.NoError(t, z.Close())

	// The same file with its main part under the name SharePoint gives one.
	var renamed bytes.Buffer
	from, err := zip.NewReader(strings.NewReader(tracked), int64(len(tracked)))
	require.NoError(t, err)
	to := zip.NewWriter(&renamed)
	for _, part := range from.File {
		r, err := part.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		if part.Name == "[Content_Types].xml" || part.Name == "_rels/.rels" {
			data = bytes.ReplaceAll(data, []byte("word/document.xml"), []byte("word/document2.xml"))
		}
		w, err := to.Create(strings.Replace(part.Name, "document.xml", "document2.xml", 1))
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, to.Close())

	f := newFixture(t, map[string]string{"contract.docx": tracked, "renamed.docx": renamed.String(), "plain.docx": plain, "a.zip": archive.String()})
	apply := func(t *testing.T, doc, text string, mode change.Mode) *change.Result {
		page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: doc})
		require.NoError(t, err)
		b := page.Blocks[0]
		res, err := f.svc.Apply(t.Context(), change.Set{Mode: mode, Ops: []change.Op{setRunsOp(b.Ref, b.Rev, text)}}, person)
		require.NoError(t, err)
		return res
	}
	refused := func(t *testing.T, res *change.Result) {
		t.Helper()
		require.Equal(t, change.SetRefused, res.Status)
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeUnsupported, res.Ops[0].Error.Code)
		assert.Equal(t, openxml.CapabilityTrackedChanges, res.Ops[0].Error.Capability)
		assert.Contains(t, res.Ops[0].Error.Message, "accept or reject them in Word first")
	}

	t.Run("a preview", func(t *testing.T) {
		refused(t, apply(t, "contract.docx", "The partner signs first.", change.ModePreview))
	})
	t.Run("a document", func(t *testing.T) {
		refused(t, apply(t, "contract.docx", "The partner signs first.", change.ModeApply))
		assert.Equal(t, tracked, f.read(t, "contract.docx"))
	})
	t.Run("a document with a main part of another name", func(t *testing.T) {
		refused(t, apply(t, "renamed.docx", "The partner signs first.", change.ModeApply))
		assert.Equal(t, renamed.String(), f.read(t, "renamed.docx"))
	})
	t.Run("a member of an archive", func(t *testing.T) {
		refused(t, apply(t, "a.zip!contract.docx", "The partner signs first.", change.ModeApply))
		assert.Equal(t, archive.String(), f.read(t, "a.zip"))
	})
	t.Run("the text it holds", func(t *testing.T) {
		res := apply(t, "contract.docx", "The seller signs first.", change.ModeApply)
		assert.Equal(t, change.OpUnchanged, res.Ops[0].Status, "an edit that changes nothing has nothing to refuse")
		assert.Equal(t, tracked, f.read(t, "contract.docx"))
	})
	t.Run("a file with none", func(t *testing.T) {
		res := apply(t, "plain.docx", "The partner signs.", change.ModeApply)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
		assert.NotEqual(t, plain, f.read(t, "plain.docx"))
	})

	t.Run("the file of a translation", func(t *testing.T) {
		de := mustEdition(t, "de")
		for _, mode := range homeModes {
			t.Run(mode.name, func(t *testing.T) {
				f := newTargetFixture(t, map[string]string{"plain.docx": plain, "de/plain.docx": tracked}, mode.opts)
				page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "plain.docx", Editions: []model.EditionKey{de}})
				require.NoError(t, err)
				b := page.Blocks[0]
				at := b.Ref
				at.Edition = de
				res, err := f.svc.Apply(t.Context(), change.Set{Ops: []change.Op{setRunsOp(at, b.Editions["de"].Rev, "Der Partner")}}, person)
				require.NoError(t, err)
				if mode.opts.Materialize {
					// kapi merge writes the file anew from the document.
					require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
					return
				}
				refused(t, res)
				assert.Equal(t, tracked, f.read(t, "de/plain.docx"))
			})
		}
	})
}
