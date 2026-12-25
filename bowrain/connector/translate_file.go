package connector

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// TranslatedFile is a copy of a document's file with a translation written into
// it, and how the file's texts compare with the document's.
type TranslatedFile struct {
	// Content is the file with its translation. It is nil where no text of the
	// file has one to write, and LeftOut then says why the file took none, empty
	// when the document has none.
	Content []byte
	LeftOut platconn.LeftOutReason
	// Texts is how many texts the file has to translate, and Known how many of
	// them the document holds with the same words. An empty original has nothing
	// to translate and counts nowhere (model.Block.AsksForTranslation).
	Texts, Known int
	// Missing are the keys of the document's texts the file doesn't have.
	Missing []string
	// Translated is how many texts got their translation.
	Translated int
}

// FileError says that a file can't be read as a document of its format, or
// can't take the translation. It says nothing about what is in the file: the
// error of the reader or the writer may quote it, and belongs in no log and no
// answer.
type FileError struct {
	Format string
	// Read is true for a file that was read, and that the writer then refused.
	Read bool
	err  error
}

func (e *FileError) Error() string {
	if e.Read {
		return "the translation can't be written into the " + e.Format + " file"
	}
	return "the file can't be read as a " + e.Format + " document"
}

// WritesIntoFile reports whether a translation can be written into a file of a
// format. Some formats are only read.
func WritesIntoFile(reg *registry.FormatRegistry, id registry.FormatID) bool {
	reader, writer, err := (&FileConnector{formatRegistry: reg}).pair(id)
	if err != nil {
		return false
	}
	defer reader.Close()
	return format.SkeletonPairEligible(reader, writer)
}

// TranslateFile writes a document's translation into original, a copy of the
// document's file, by the rules a delivery writes one into the file of a
// repository (Publish): a text is known by its words, one the document doesn't
// hold keeps its language, and everything else comes back byte for byte. It
// keeps nothing of the file.
func TranslateFile(ctx context.Context, reg *registry.FormatRegistry, doc platconn.DocumentTranslation, original []byte) (TranslatedFile, error) {
	c := &FileConnector{formatRegistry: reg}
	// The translation goes into a file of its own, so to stays empty: what the
	// document holds beside its texts is a translation into this language only
	// where the document says so.
	w := &translationWrite{docs: []platconn.DocumentTranslation{doc}, format: registry.FormatID(doc.Format), from: doc.Source}
	w.multilingual = reg.HoldsEveryLanguage(w.format)
	var out TranslatedFile
	refuse := func(err error, read bool) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return &FileError{Format: doc.Format, Read: read, err: err}
	}

	reader, writer, err := c.pair(w.format)
	if err != nil {
		return out, err
	}
	defer reader.Close()
	skeleton, err := format.NewWiredSkeleton(reader, writer)
	if err != nil {
		return out, fmt.Errorf("keep the rest of the document: %w", err)
	}
	if skeleton == nil {
		return out, fmt.Errorf("a %s document can't be written back into itself", doc.Format)
	}
	defer skeleton.Close()
	var otherLanguage bool
	if !w.multilingual {
		named, err := format.NamedTranslationLanguages(reader, &model.RawDocument{URI: doc.Source, Reader: io.NopCloser(bytes.NewReader(original))})
		if err != nil {
			return out, refuse(err, false)
		}
		spelled, other := format.SpellingOf(doc.Locale, doc.SourceLocale, named)
		w.spelled, otherLanguage = spelled, len(other) > 0
	}
	parts, blocks, encoding, err := readDocument(ctx, reader, w, w.from, original)
	if err != nil {
		return out, refuse(err, false)
	}

	// Which texts the file has is settled apart from the language it is for.
	bare := doc
	bare.Texts = withoutTranslations(doc.Texts)
	known, _ := translateDocument(bare, blocks, reg.NamesBlocksByKey(w.format))
	has := make(map[string]bool, len(known))
	for _, b := range blocks {
		key, ok := known[b]
		if ok {
			has[key] = true
		}
		if !b.AsksForTranslation() {
			continue
		}
		out.Texts++
		if ok {
			out.Known++
		}
	}
	for _, t := range doc.Texts {
		if !has[t.Key] {
			out.Missing = append(out.Missing, t.Key)
		}
	}

	if !slices.ContainsFunc(doc.Texts, func(t platconn.TranslatedText) bool { return len(t.Translation) > 0 }) {
		return out, nil
	}
	if otherLanguage {
		out.LeftOut = platconn.LeftOutOtherLanguage
		return out, nil
	}
	if out.Translated, out.LeftOut, _ = c.translate(w, doc, parts, blocks); out.Translated == 0 {
		return out, nil
	}
	translated := make(map[string]bool, len(doc.Texts))
	for _, t := range doc.Texts {
		translated[t.Key] = len(t.Translation) > 0
	}
	for b, key := range known {
		if b.Translatable && !b.AsksForTranslation() && translated[key] {
			out.Translated-- // it is written, as in a delivery
		}
	}
	if out.Content, err = writeDocument(ctx, writer, w, original, encoding, parts); err != nil {
		return TranslatedFile{}, refuse(err, true)
	}
	return out, nil
}

func withoutTranslations(texts []platconn.TranslatedText) []platconn.TranslatedText {
	out := slices.Clone(texts)
	for i := range out {
		out[i].Translation = nil
	}
	return out
}
