package format

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// A file of a translation interchange format such as XLIFF, PO or Qt Linguist
// holds translations into one language, and most of them name it. A project
// names its languages itself, and the two spellings can differ: de in the
// project and de-DE in the file.

// TranslationLanguages is implemented by the reader of a format whose files
// hold translations into one language beside their source.
//
// It returns the languages the file in r names for its translations, each
// once and in the file's own spelling. An XLIFF 1.2 file can hold several
// documents, each with a language of its own. It returns none for a file that
// names none or that does not parse, which a read of the file reports.
//
// The error is that of reading r, such as a file over the limit of
// NamedTranslationLanguages. The languages are then unknown, and a caller that
// is to write over the file must not take it for one that names none.
type TranslationLanguages interface {
	TranslationLanguages(r io.Reader) ([]model.LocaleID, error)
}

// NamedTranslationLanguages returns the languages the document doc names for
// its translations, read by r's format (TranslationLanguages), and none for a
// format that does not say. It consumes doc.Reader without closing it, and
// reads no more of it than a reader of the format does (safeio.DefaultBudget).
func NamedTranslationLanguages(r DataFormatReader, doc *model.RawDocument) ([]model.LocaleID, error) {
	return namedTranslationLanguages(r, doc, safeio.DefaultBudget())
}

func namedTranslationLanguages(r DataFormatReader, doc *model.RawDocument, budget safeio.Budget) ([]model.LocaleID, error) {
	named, ok := r.(TranslationLanguages)
	if !ok {
		return nil, nil
	}
	if err := settleEncoding(r, doc); err != nil {
		return nil, err
	}
	languages, err := named.TranslationLanguages(budget.Reader(doc.Reader))
	if err != nil {
		return nil, fmt.Errorf("read the language of %s: %w", documentName(doc), err)
	}
	return languages, nil
}

// XMLTranslationLanguages is TranslationLanguages for a format in XML. named
// is asked for the language each element names, and reports whether the rest of
// the document can name another.
func XMLTranslationLanguages(in io.Reader, named func(xml.StartElement) (lang string, more bool)) ([]model.LocaleID, error) {
	read := &readError{r: in}
	d := xml.NewDecoder(read)
	d.Strict = false
	// The names and attributes looked at are ASCII in every charset a prolog
	// can declare without a mark.
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var out []model.LocaleID
	for {
		tok, err := d.RawToken()
		if read.err != nil {
			return nil, read.err
		}
		if err != nil {
			return out, nil //nolint:nilerr // the end, or a document a read of it reports
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		lang, more := named(start)
		if id := model.LocaleID(lang); lang != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
		if !more {
			return out, nil
		}
	}
}

// readError keeps the error a read of r failed with, which a parser over it can
// report as one of the document.
type readError struct {
	r   io.Reader
	err error
}

func (e *readError) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		e.err = err
	}
	return n, err
}

// SameLanguage reports whether a and b name one language in two spellings, as
// de and de-DE do, or zh-Hans and zh-CN (locale.Minimal). pt and pt-BR are two
// languages, and so are de and de-AT.
func SameLanguage(a, b model.LocaleID) bool {
	return !a.IsEmpty() && !b.IsEmpty() && locale.Minimal(model.NormalizeLocale(a)) == locale.Minimal(model.NormalizeLocale(b))
}

// TranslationLocale is the language a reader files a translation of doc under,
// in a file that names its language as named. That is the language the caller
// asks for (doc.TargetLocale) when the file names the same one or none, and the
// file's own otherwise.
//
// A file can also name its source language, as a copy of a template does when
// nobody corrected the name. Its translations are taken for ones into the
// language asked for. Two are not: one that repeats its source, as repeats
// reports, and one of a document whose translations are in another file
// (doc.TargetElsewhere).
//
// source is the language the file is translated from, as the file or its
// format says. doc.SourceLocale goes before it.
func TranslationLocale(doc *model.RawDocument, source, named model.LocaleID, repeats func() bool) model.LocaleID {
	told := doc.TargetLocale
	if !doc.SourceLocale.IsEmpty() {
		source = doc.SourceLocale
	}
	switch {
	case told.IsEmpty():
		return named
	case named.IsEmpty(), SameLanguage(told, named):
		return told
	case SameLanguage(named, source) && !doc.TargetElsewhere && !repeats():
		return told
	}
	return named
}

// SameText reports whether two run sequences hold the same words with the same
// codes in the same places, as a target that repeats its source does.
func SameText(a, b []model.Run) bool {
	return model.RunsPlaceholderText(a) == model.RunsPlaceholderText(b)
}

// HeldTranslationLocale is the language blocks hold the translations of a file
// under that names its language as named: another spelling of it where a reader
// was told one (TranslationLocale), and named otherwise. A writer that is told
// no language writes that one.
func HeldTranslationLocale(blocks []*model.Block, named model.LocaleID) model.LocaleID {
	for _, b := range blocks {
		if b == nil || b.HasTarget(named) {
			continue
		}
		for _, l := range b.TargetLocales() {
			if SameLanguage(l, named) {
				return l
			}
		}
	}
	return named
}

// LanguageNamer is implemented by the writer of a format whose files name the
// language of their translations.
//
// SetLocale tells a writer which translations to write, and the file keeps the
// language it names. NameLanguage makes the writer write a file for that
// language: the file names it as spelled, and a text that is translated only
// into another language is written without a translation.
type LanguageNamer interface {
	NameLanguage(spelled model.LocaleID)
}

// WriteInLanguage tells w to write a file of translations into locale, from
// the source file it is made from. That file can name another language, as
// messages.en.xlf does for messages.fr.xlf (LanguageNamer). spelled is how the
// file is to name locale, as fr-FR for fr, and empty for locale itself.
func WriteInLanguage(w DataFormatWriter, locale, spelled model.LocaleID) {
	w.SetLocale(locale)
	if n, ok := w.(LanguageNamer); ok && !locale.IsEmpty() {
		if spelled.IsEmpty() {
			spelled = locale
		}
		n.NameLanguage(spelled)
	}
}

// OnlyTranslation is b with the translations into other languages than locale
// removed: b itself when it holds none, and a copy otherwise.
func OnlyTranslation(b *model.Block, locale model.LocaleID) *model.Block {
	var other []model.EditionKey
	for k := range b.EachTargetEdition {
		if !SameLanguage(k.Locale, locale) {
			other = append(other, k)
		}
	}
	if len(other) == 0 {
		return b
	}
	b = b.CopyEditionSet()
	for _, k := range other {
		b.RemoveEdition(k)
	}
	return b
}

// SpellingOf returns how a file that names the languages named for its
// translations spells locale: fr-FR for fr, and "" when none of them is
// locale. other are the ones that are neither locale nor source, the language
// the file is translated from, which a template names.
func SpellingOf(locale, source model.LocaleID, named []model.LocaleID) (spelled model.LocaleID, other []model.LocaleID) {
	for _, l := range named {
		switch {
		case SameLanguage(l, locale):
			if spelled.IsEmpty() {
				spelled = l
			}
		case !SameLanguage(l, source):
			other = append(other, l)
		}
	}
	return spelled, other
}

// OtherLanguageError refuses to write translations into Asked into the file at
// Path, which holds translations into the languages Holds.
type OtherLanguageError struct {
	Path  string
	Holds []model.LocaleID
	Asked model.LocaleID
}

func (e *OtherLanguageError) Error() string { return e.Path + " " + e.Reason() }

// Reason is the error without the name of the file.
func (e *OtherLanguageError) Reason() string {
	holds := make([]string, len(e.Holds))
	for i, l := range e.Holds {
		holds[i] = string(l)
	}
	return "contains translations into " + strings.Join(holds, ", ") + ", and one file contains one language, so no translation into " + string(e.Asked) + " is written there"
}
