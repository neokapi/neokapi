package filehome_test

import (
	"context"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A writer refuses one block by returning format.BlockRefusedError from
// Write: content its format cannot hold. The home refuses the operation that
// changed that block's edition, so a caller can send the others again
// without it. An image's alternative text in AsciiDoc is one line, and its
// writer refuses a line break there.

const (
	refusedGuideEN = "= Welcome\n\nRead this first.\n\nimage::photo.png[A photo]\n"
	refusedGuideDE = "= Willkommen\n\nLies das zuerst.\n\nimage::photo.png[Ein Foto]\n"
)

// TestFileHome_ABlockTheWriterRefusesIsARefusedOperation changes two blocks
// of a translation, one of them to content the writer refuses. The
// operation on that block is refused with the writer's reason, the other is
// not applied, and nothing is written. Sent again alone, the other applies.
func TestFileHome_ABlockTheWriterRefusesIsARefusedOperation(t *testing.T) {
	ctx := context.Background()
	de := mustEdition(t, "de")
	for _, mode := range homeModes {
		t.Run(mode.name, func(t *testing.T) {
			f := newTargetFixture(t, map[string]string{
				"guide.adoc":    refusedGuideEN,
				"de/guide.adoc": refusedGuideDE,
			}, mode.opts)
			para, paraAt := blockEdition(t, f, "guide.adoc", "Read this first.", de)
			alt, altAt := blockEdition(t, f, "guide.adoc", "A photo", de)
			good := setRunsOp(paraAt, para.Editions["de"].Rev, "Lies dies zuerst.")
			bad := setRunsOp(altAt, alt.Editions["de"].Rev, "Ein\nFoto")

			res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, bad}}, person)
			require.NoError(t, err, "a block the writer refuses is no failure of the file")
			require.Equal(t, change.SetRefused, res.Status)
			require.Equal(t, change.OpRefused, res.Ops[1].Status)
			require.NotNil(t, res.Ops[1].Error)
			assert.Equal(t, change.CodeUnsupported, res.Ops[1].Error.Code)
			assert.Contains(t, res.Ops[1].Error.Message, "the asciidoc writer cannot write block")
			assert.Contains(t, res.Ops[1].Error.Message, asciidoc.ErrAltUnwritable.Error())
			assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
			assert.Equal(t, refusedGuideDE, f.read(t, "de/guide.adoc"), "nothing is written")

			res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
			assert.Contains(t, f.read(t, "de/guide.adoc"), "Lies dies zuerst.")
		})
	}
}

// TestFileHome_ASourceBlockTheWriterRefusesIsARefusedOperation covers the
// document's own file: an edit to the source the writer refuses.
func TestFileHome_ASourceBlockTheWriterRefusesIsARefusedOperation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, map[string]string{"guide.adoc": refusedGuideEN})
	source := model.EditionKey{}
	para, paraAt := blockEdition(t, f, "guide.adoc", "Read this first.", source)
	alt, altAt := blockEdition(t, f, "guide.adoc", "A photo", source)
	paraAt.Edition, altAt.Edition = model.EditionKey{}, model.EditionKey{}
	good := setRunsOp(paraAt, para.Rev, "Read this one first.")
	bad := setRunsOp(altAt, alt.Rev, "A\nphoto")

	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, bad}}, person)
	require.NoError(t, err, "a block the writer refuses is no failure of the file")
	require.Equal(t, change.SetRefused, res.Status)
	require.Equal(t, change.OpRefused, res.Ops[1].Status)
	require.NotNil(t, res.Ops[1].Error)
	assert.Equal(t, change.CodeUnsupported, res.Ops[1].Error.Code)
	assert.Contains(t, res.Ops[1].Error.Message, asciidoc.ErrAltUnwritable.Error())
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, refusedGuideEN, f.read(t, "guide.adoc"), "nothing is written")

	res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
	assert.Contains(t, f.read(t, "guide.adoc"), "Read this one first.")
}

// failingWriter is an AsciiDoc writer whose Write fails with an error that
// names no block.
type failingWriter struct {
	*asciidoc.Writer
	err error
}

func (w failingWriter) Write(context.Context, <-chan *model.Part) error { return w.err }

// TestFileHome_AWriterErrorThatNamesNoBlockFailsTheFile pins the other side:
// an error from Write that is no refusal of a block is a file that could not
// be written. Apply fails, and no operation is reported as refused.
func TestFileHome_AWriterErrorThatNamesNoBlockFailsTheFile(t *testing.T) {
	ctx := context.Background()
	de := mustEdition(t, "de")
	for _, mode := range homeModes {
		t.Run(mode.name, func(t *testing.T) {
			f := newTargetFixture(t, map[string]string{
				"guide.adoc":    refusedGuideEN,
				"de/guide.adoc": refusedGuideDE,
			}, mode.opts)
			para, paraAt := blockEdition(t, f, "guide.adoc", "Read this first.", de)
			broken := errors.New("the disk is full")
			f.reg.RegisterWriter("asciidoc", func() format.DataFormatWriter {
				return failingWriter{Writer: asciidoc.NewWriter(), err: broken}
			})

			_, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{
				setRunsOp(paraAt, para.Editions["de"].Rev, "Lies dies zuerst."),
			}}, person)
			require.ErrorIs(t, err, broken)
			assert.Equal(t, refusedGuideDE, f.read(t, "de/guide.adoc"), "nothing is written")
		})
	}
}

// TestFileHome_ARefusalOfABlockNoOperationChangedFailsTheFile covers a
// refusal that names a block the change set did not touch: no operation is
// to blame, so the file could not be written.
func TestFileHome_ARefusalOfABlockNoOperationChangedFailsTheFile(t *testing.T) {
	ctx := context.Background()
	de := mustEdition(t, "de")
	f := newTargetFixture(t, map[string]string{
		"guide.adoc":    refusedGuideEN,
		"de/guide.adoc": refusedGuideDE,
	})
	para, paraAt := blockEdition(t, f, "guide.adoc", "Read this first.", de)
	other := format.RefuseBlock("asciidoc", "de", &model.Block{ID: "no-such-block"}, errors.New("cannot be written"))
	f.reg.RegisterWriter("asciidoc", func() format.DataFormatWriter {
		return failingWriter{Writer: asciidoc.NewWriter(), err: other}
	})

	_, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{
		setRunsOp(paraAt, para.Editions["de"].Rev, "Lies dies zuerst."),
	}}, person)
	require.ErrorIs(t, err, error(other))
	assert.Equal(t, refusedGuideDE, f.read(t, "de/guide.adoc"), "nothing is written")
}

// TestFileHome_ATranslationInItsDocumentTheWriterRefusesIsARefusedOperation
// covers a bilingual document, which holds the translation beside the
// source: XML has no way to write the character U+0001, and the XLIFF writer
// refuses the unit that holds it (format.UnrepresentableValueError).
func TestFileHome_ATranslationInItsDocumentTheWriterRefusesIsARefusedOperation(t *testing.T) {
	ctx := context.Background()
	fr := mustEdition(t, "fr")
	const menu = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="menu.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="soup">
        <source>Soup of the day</source>
        <target>Soupe du jour</target>
      </trans-unit>
      <trans-unit id="bread">
        <source>Fresh bread</source>
        <target>Pain frais</target>
      </trans-unit>
    </body>
  </file>
</xliff>
`
	f := newFixture(t, map[string]string{"menu.xlf": menu})
	soup, soupAt := blockEdition(t, f, "menu.xlf", "Soup of the day", fr)
	bread, breadAt := blockEdition(t, f, "menu.xlf", "Fresh bread", fr)
	good := setRunsOp(soupAt, soup.Editions["fr"].Rev, "Potage du jour")
	bad := setRunsOp(breadAt, bread.Editions["fr"].Rev, "Pain\x01frais")

	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, bad}}, person)
	require.NoError(t, err, "a block the writer refuses is no failure of the file")
	require.Equal(t, change.SetRefused, res.Status)
	require.Equal(t, change.OpRefused, res.Ops[1].Status)
	require.NotNil(t, res.Ops[1].Error)
	assert.Equal(t, change.CodeUnsupported, res.Ops[1].Error.Code)
	assert.Contains(t, res.Ops[1].Error.Message, "the xliff writer cannot write block bread")
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, menu, f.read(t, "menu.xlf"), "nothing is written")

	res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
	assert.Contains(t, f.read(t, "menu.xlf"), "<target>Potage du jour</target>")
}

// TestFileHome_AMovedCodeTheXLIFFWriterCannotPlaceIsARefusedOperation covers
// a translation whose inline code was moved. The XLIFF writer takes each
// code's place from the file, so it cannot write the move and refuses the
// unit. The operation is refused with that reason and the file is untouched.
func TestFileHome_AMovedCodeTheXLIFFWriterCannotPlaceIsARefusedOperation(t *testing.T) {
	ctx := context.Background()
	fr := mustEdition(t, "fr")
	const menu = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="menu.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="soup">
        <source>Soup of the day</source>
        <target>Soupe du jour</target>
      </trans-unit>
      <trans-unit id="bread">
        <source>We bake <g id="1" ctype="bold">fresh</g> bread<x id="2"/></source>
        <target>Nous cuisons du pain <g id="1" ctype="bold">frais</g><x id="2"/></target>
      </trans-unit>
    </body>
  </file>
</xliff>
`
	f := newFixture(t, map[string]string{"menu.xlf": menu})
	soup, soupAt := blockEdition(t, f, "menu.xlf", "Soup of the day", fr)
	page, err := f.svc.Read(ctx, change.ReadRequest{Doc: "menu.xlf", Editions: []model.EditionKey{fr}})
	require.NoError(t, err)
	var bread change.BlockRead
	for _, b := range page.Blocks {
		if b.Ref.Block == "bread" {
			bread = b
		}
	}
	require.Equal(t, `Nous cuisons du pain <x id="1"/>frais<x id="/1"/><x id="2/"/>`, bread.Editions["fr"].Text)
	breadAt := bread.Ref
	breadAt.Edition = fr
	moved := `<x id="2/"/>Nous cuisons du pain <x id="1"/>frais<x id="/1"/>`
	good := setRunsOp(soupAt, soup.Editions["fr"].Rev, "Potage du jour")
	bad := setOp(breadAt, bread.Editions["fr"].Rev, moved)

	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, bad}}, person)
	require.NoError(t, err, "a unit the writer refuses is no failure of the file")
	require.Equal(t, change.SetRefused, res.Status)
	require.Equal(t, change.OpRefused, res.Ops[1].Status, "%+v", res.Ops[1])
	require.NotNil(t, res.Ops[1].Error)
	assert.Equal(t, change.CodeUnsupported, res.Ops[1].Error.Code)
	assert.Contains(t, res.Ops[1].Error.Message, "the xliff writer cannot write block bread")
	assert.Contains(t, res.Ops[1].Error.Message, "its inline codes are not the ones the file holds for it")
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, menu, f.read(t, "menu.xlf"), "the file is untouched")

	res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
	assert.Contains(t, f.read(t, "menu.xlf"), "<target>Potage du jour</target>")
}
