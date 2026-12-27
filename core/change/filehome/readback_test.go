package filehome_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/po"
	"github.com/neokapi/neokapi/core/model"
)

// germanFiles are files that hold German beside English, in each format whose
// file names its language and whose writer is told another one here.
var germanFiles = map[string]string{
	"a.xlf": `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
<file original="a.txt" source-language="en" target-language="de" datatype="plaintext">
<body>
<trans-unit id="1"><source>Save</source><target>Sichern</target></trans-unit>
<trans-unit id="2"><source>Close</source><target>Zumachen</target></trans-unit>
<trans-unit id="3"><source>Open</source></trans-unit>
</body>
</file>
</xliff>
`,
	"a.xliff": `<?xml version="1.0" encoding="UTF-8"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="de">
  <file id="f1">
    <unit id="1"><segment><source>Save</source><target>Sichern</target></segment></unit>
    <unit id="2"><segment><source>Close</source><target>Zumachen</target></segment></unit>
    <unit id="3"><segment><source>Open</source></segment></unit>
  </file>
</xliff>
`,
}

// A file with one place for a translation holds one language. A French
// translation set in a German file is refused where the file has no place for
// it: the German stays, and nothing is reported applied that the file does
// not hold. The change beside it is held back with it, and lands alone.
func TestFileHome_ATranslationInAnotherLanguageThanTheFileIsRefused(t *testing.T) {
	ctx := context.Background()
	de, fr := mustEdition(t, "de"), mustEdition(t, "fr")
	for name, body := range germanFiles {
		for _, target := range []model.LocaleID{"", "fr"} {
			for _, unit := range []string{"Save", "Open"} {
				t.Run(name+" told "+string(target)+" "+unit, func(t *testing.T) {
					f := newFixture(t, map[string]string{name: body})
					f.svc = change.NewService(filehome.Formats{Registry: f.reg}, change.OneHome(filehome.New(
						filehome.DirLayout{Root: f.dir, Formats: f.reg, SourceLocale: "en", TargetLocale: target}, filehome.Options{})))
					closed, closeAt := blockEdition(t, f, name, "Close", de)
					_, at := blockEdition(t, f, name, unit, fr)
					good := setOp(closeAt, closed.Editions["de"].Rev, "Schließen")
					lost := setOp(at, model.AbsentRevision, "Enregistrer")

					res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, lost}}, person)
					require.NoError(t, err)
					require.Equal(t, change.SetRefused, res.Status, "%s", f.read(t, name))
					require.Equal(t, change.OpRefused, res.Ops[1].Status)
					require.NotNil(t, res.Ops[1].Error)
					assert.Equal(t, change.CodeUnsupported, res.Ops[1].Error.Code)
					assert.Equal(t, "edition", res.Ops[1].Error.Capability)
					assert.Contains(t, res.Ops[1].Error.Message, "edition fr of block")
					assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
					assert.Equal(t, body, f.read(t, name), "nothing is written")

					res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
					require.NoError(t, err)
					require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
					assert.Equal(t, strings.Replace(body, "Zumachen", "Schließen", 1), f.read(t, name))
				})
			}
		}
	}
}

// The same in the file of an edition: fr/a.xlf, where the project keeps the
// French, declares German. The French is refused and the file stays, also
// when the file is written again from the document.
func TestFileHome_AnEditionFileInAnotherLanguageIsRefused(t *testing.T) {
	ctx := context.Background()
	fr := mustEdition(t, "fr")
	body := germanFiles["a.xlf"]
	source := strings.NewReplacer("<target>Sichern</target>", "", "<target>Zumachen</target>", "").Replace(body)
	const (
		oneLanguage = "fr/a.xlf contains translations into de, and one file contains one language, so no translation into fr is written there"
		keepsNot    = "the file has its translation in de"
	)
	for _, tc := range []struct {
		materialize bool
		moved       bool // the document gained a text since the file was written
		says        string
	}{
		{false, false, keepsNot},
		{true, false, keepsNot},
		{true, true, oneLanguage},
	} {
		source := source
		if tc.moved {
			source = strings.Replace(source, "</body>", `<trans-unit id="9"><source>Print</source></trans-unit></body>`, 1)
		}
		f := newCatalogFixture(t, map[string]string{"a.xlf": source, "fr/a.xlf": body}, filehome.Options{Materialize: tc.materialize})
		_, at := blockEdition(t, f, "a.xlf", "Save", fr)
		res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setOp(at, model.AbsentRevision, "Enregistrer")}}, person)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status, "%s", f.read(t, "fr/a.xlf"))
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeUnsupported, res.Ops[0].Error.Code)
		assert.Contains(t, res.Ops[0].Error.Message, tc.says)
		assert.Equal(t, body, f.read(t, "fr/a.xlf"), "nothing is written")
	}
}

// A member of an archive is read back as a file is.
func TestFileHome_ATranslationInAnArchiveIsReadBack(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, nil)
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("a.xlf")
	require.NoError(t, err)
	_, err = io.WriteString(w, germanFiles["a.xlf"])
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "b.zip"), archive.Bytes(), 0o600))

	closed, closeAt := blockEdition(t, f, "b.zip!a.xlf", "Close", mustEdition(t, "de"))
	_, at := blockEdition(t, f, "b.zip!a.xlf", "Save", mustEdition(t, "fr"))
	good := setOp(closeAt, closed.Editions["de"].Rev, "Schließen")
	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, setOp(at, model.AbsentRevision, "Enregistrer")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetRefused, res.Status)
	assert.Equal(t, change.OpRefused, res.Ops[1].Status)
	assert.Equal(t, archive.String(), f.read(t, "b.zip"), "nothing is written")

	res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{good}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
}

// forgetfulWriter is a PO writer that writes the translation of one entry as
// it was, whatever the block holds.
type forgetfulWriter struct {
	*po.Writer
	source string
	was    []model.Run
}

func (w forgetfulWriter) Write(ctx context.Context, parts <-chan *model.Part) error {
	out := make(chan *model.Part)
	go func() {
		defer close(out)
		for p := range parts {
			if b, ok := p.Resource.(*model.Block); ok && b.SourceText() == w.source {
				for _, loc := range b.TargetLocales() {
					b.SetTargetRuns(loc, w.was)
				}
			}
			out <- p
		}
	}()
	return w.Writer.Write(ctx, out)
}

// Each text answers for itself: where a writer leaves one of two changed
// translations as it was, that one is refused, though the other changed the
// file. An empty translation, and one of the same words, are no loss.
func TestFileHome_AChangeAWriterLeavesOutIsRefusedAlone(t *testing.T) {
	ctx := context.Background()
	fr := mustEdition(t, "fr")
	body := poCatalog("fr", [2]string{"Hello", "Bonjour"}, [2]string{"Goodbye", "Au revoir"}, [2]string{"Thanks", ""})
	f := newFixture(t, map[string]string{"fr.po": body})
	f.reg.RegisterWriter("po", func() format.DataFormatWriter {
		return forgetfulWriter{Writer: po.NewWriter(), source: "Goodbye", was: []model.Run{model.TextR("Au revoir")}}
	})
	hello, helloAt := blockEdition(t, f, "fr.po", "Hello", fr)
	bye, byeAt := blockEdition(t, f, "fr.po", "Goodbye", fr)
	good := setOp(helloAt, hello.Editions["fr"].Rev, "Salut")

	res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{good, setOp(byeAt, bye.Editions["fr"].Rev, "Adieu")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetRefused, res.Status)
	require.Equal(t, change.OpRefused, res.Ops[1].Status)
	assert.Contains(t, res.Ops[1].Error.Message, "the file still has the edition as it was before the change")
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, body, f.read(t, "fr.po"), "nothing is written")

	res, err = f.svc.Apply(ctx, change.Set{Ops: []change.Op{setOp(helloAt, hello.Editions["fr"].Rev, "")}}, person)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
	assert.Contains(t, f.read(t, "fr.po"), "msgid \"Hello\"\nmsgstr \"\"\n")
}

// A PO entry is keyed by its source, so an edit of both reads back under
// another key. The translation is found by its place.
func TestFileHome_ATranslationIsReadBackBesideAnEditedSource(t *testing.T) {
	ctx := context.Background()
	fr := mustEdition(t, "fr")
	for name, body := range map[string]string{
		"fr.po": poCatalog("fr", [2]string{"Hello", "Bonjour"}, [2]string{"Goodbye", "Au revoir"}),
		"a.xlf": strings.Replace(germanFiles["a.xlf"], `target-language="de"`, `target-language="fr"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, map[string]string{name: body})
			page, err := f.svc.Read(ctx, change.ReadRequest{Doc: name})
			require.NoError(t, err)
			var ops []change.Op
			for i, b := range page.Blocks[:2] {
				at := b.Ref
				at.Edition = fr
				word := []string{"Un", "Deux"}[i]
				ops = append(ops, setOp(b.Ref, b.Rev, "Text "+word), setOp(at, b.Editions["fr"].Rev, word))
			}
			res, err := f.svc.Apply(ctx, change.Set{Ops: ops}, person)
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
			page, err = f.svc.Read(ctx, change.ReadRequest{Doc: name})
			require.NoError(t, err)
			for i, word := range []string{"Un", "Deux"} {
				assert.Equal(t, "Text "+word, page.Blocks[i].Text)
				assert.Equal(t, word, page.Blocks[i].Editions["fr"].Text)
			}
		})
	}
}

// A file that names its language keeps its translations when the project
// calls the language otherwise, or has another one: an edit of one original
// writes the rest of the file as it was.
func TestFileHome_AnEditKeepsTranslationsInTheLanguageTheFileNames(t *testing.T) {
	ctx := context.Background()
	for name, german := range germanFiles {
		body := strings.NewReplacer(`"de"`, `"de-DE"`).Replace(german)
		for _, target := range []model.LocaleID{"de", "de-DE", "fr"} {
			t.Run(name+" read for "+string(target), func(t *testing.T) {
				f := newFixture(t, map[string]string{name: body})
				f.svc = change.NewService(filehome.Formats{Registry: f.reg}, change.OneHome(filehome.New(
					filehome.DirLayout{Root: f.dir, Formats: f.reg, SourceLocale: "en", TargetLocale: target}, filehome.Options{})))
				page, err := f.svc.Read(ctx, change.ReadRequest{Doc: name})
				require.NoError(t, err)
				open := page.Blocks[2]
				require.Equal(t, "Open", open.Text)
				res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setOp(open.Ref, open.Rev, "Open a file")}}, person)
				require.NoError(t, err)
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
				assert.Equal(t, strings.Replace(body, ">Open<", ">Open a file<", 1), f.read(t, name))
			})
		}
	}
}

// An XLIFF 1.2 document can hold a <file> per language. An edit in one of them
// writes every other text as it was, whichever language comes first and which
// of them the project translates into. A translation reaches the <file> that
// names its language in another spelling, or names none, and is refused in one
// that names another language.
func TestFileHome_AnXLIFFDocumentKeepsTheLanguageOfEachFile(t *testing.T) {
	ctx := context.Background()
	document := func(first, second string) string {
		return `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a" source-language="en"` + first + ` datatype="plaintext">
    <body>
      <trans-unit id="1"><source>Save</source><target>Enregistrer</target></trans-unit>
      <trans-unit id="2"><source>Close</source><target>Fermer</target></trans-unit>
    </body>
  </file>
  <file original="b" source-language="en"` + second + ` datatype="plaintext">
    <body>
      <trans-unit id="3"><source>Open</source><target>Aufmachen</target></trans-unit>
      <trans-unit id="4"><source>Print</source><target>Drucken</target></trans-unit>
    </body>
  </file>
</xliff>
`
	}
	const french, german = ` target-language="fr-FR"`, ` target-language="de-DE"`
	for name, tc := range map[string]struct {
		body    string
		refused string    // the block that takes no German, empty for none
		named   [2]string // the block whose German names its <file>, and the tag
	}{
		"each names its language": {body: document(french, german), refused: "1"},
		"the second names none": {body: document(french, ""), refused: "1",
			named: [2]string{"3", `original="b" source-language="en" datatype="plaintext"`}},
		"the first names none": {body: document("", german),
			named: [2]string{"1", `original="a" source-language="en" datatype="plaintext"`}},
	} {
		t.Run(name, func(t *testing.T) {
			body := tc.body
			f := newFixture(t, map[string]string{"a.xlf": body})
			f.svc = change.NewService(filehome.Formats{Registry: f.reg}, change.OneHome(filehome.New(
				filehome.DirLayout{Root: f.dir, Formats: f.reg, SourceLocale: "en", TargetLocale: "de"}, filehome.Options{})))
			for i, edit := range [][2]string{{"Save", "Save all"}, {"Open", "Open all"}} {
				page, err := f.svc.Read(ctx, change.ReadRequest{Doc: "a.xlf"})
				require.NoError(t, err)
				b := page.Blocks[2*i]
				require.Equal(t, edit[0], b.Text)
				res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setOp(b.Ref, b.Rev, edit[1])}}, person)
				require.NoError(t, err)
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops[0].Error)
				body = strings.Replace(body, ">"+edit[0]+"<", ">"+edit[1]+"<", 1)
				assert.Equal(t, body, f.read(t, "a.xlf"))
			}
			for block, had := range map[string]string{"1": "Enregistrer", "3": "Aufmachen"} {
				res, err := f.svc.Apply(ctx, change.Set{Ops: []change.Op{setOp(change.Ref{Doc: "a.xlf", Block: block, Edition: model.EditionKey{Locale: "de"}}, change.AnyRevision, "Neu")}}, person)
				require.NoError(t, err)
				if block == tc.refused {
					assert.Equal(t, change.SetRefused, res.Status, "block %s", block)
				} else {
					require.Equal(t, change.SetApplied, res.Status, "block %s: %+v", block, res.Ops[0].Error)
					body = strings.Replace(body, ">"+had+"<", ">Neu<", 1)
					if block == tc.named[0] {
						body = strings.Replace(body, tc.named[1], tc.named[1]+` target-language="de"`, 1)
					}
				}
				assert.Equal(t, body, f.read(t, "a.xlf"))
			}
		})
	}
}
