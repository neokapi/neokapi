package filehome

import (
	"errors"
	"io"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// CheckLanguage refuses to write translations into locale over the file at
// path when the file holds translations into another language
// (*format.OtherLanguageError). A write of the whole file replaces every one
// of them. reader is a reader of the file's format, and source the language the
// file is translated from. spelled is how the file names locale, and empty when
// it does not.
//
// A path with no file takes any language, and so does a file that names none,
// or names source, as a template does. A file that does not open is reported
// by the write. One whose languages can't be read, as a file over the limit of
// a read (safeio.DefaultBudget), is an error: it can hold any.
func (h *Home) CheckLanguage(path string, reader format.DataFormatReader, source, locale model.LocaleID) (spelled model.LocaleID, err error) {
	if locale.IsEmpty() {
		return "", nil
	}
	if _, ok := reader.(format.TranslationLanguages); !ok {
		return "", nil
	}
	f, err := h.openRead(path)
	if err != nil {
		return "", nil //nolint:nilerr // there is no file, or the write reports it
	}
	defer f.Close()
	named, err := format.NamedTranslationLanguages(reader, &model.RawDocument{URI: path, Reader: io.NopCloser(f)})
	if err != nil {
		return "", err
	}
	spelled, other := format.SpellingOf(locale, source, named)
	if len(other) > 0 {
		return "", &format.OtherLanguageError{Path: path, Holds: other, Asked: locale}
	}
	return spelled, nil
}

// keptLanguage is the language of each file a write puts back. A translation
// into another one is not given to the writer, which would write it over the
// translation the file holds. The read back of the file (verify) then
// refuses the change that made it.
//
// An XLIFF 1.2 document holds several files, each a layer with a language of
// its own or with none.
type keptLanguage struct {
	named []model.LocaleID
}

// keptLanguage is nil for a write that names the language itself.
func (p pass) keptLanguage() *keptLanguage {
	if !p.declared {
		return nil
	}
	return &keptLanguage{}
}

// part is the part the writer is given for one the reader read.
func (k *keptLanguage) part(p *model.Part) *model.Part {
	if k == nil {
		return p
	}
	switch r := p.Resource.(type) {
	case *model.Layer:
		if p.Type == model.PartLayerEnd {
			k.named = k.named[:max(len(k.named)-1, 0)]
			break
		}
		named, ok := r.Properties["target-language"]
		if !ok && len(k.named) > 0 {
			named = string(k.named[len(k.named)-1])
		}
		k.named = append(k.named, model.LocaleID(named))
	case *model.Block:
		if len(k.named) == 0 || k.named[len(k.named)-1].IsEmpty() {
			break
		}
		if b := format.OnlyTranslation(r, k.named[len(k.named)-1]); b != r {
			return &model.Part{Type: p.Type, Resource: b}
		}
	}
	return p
}

// languageOf is how the file of edition je names its language, for a write of
// the file from the document's skeleton. refused is the refusal of that write
// when the file holds translations into another language, or can't be read for
// its language.
func (st *staged) languageOf(je *joinedEdition) (spelled model.LocaleID, refused *change.Error) {
	if !je.exists || !je.file.Bilingual {
		return "", nil
	}
	reader, err := je.file.Format.NewReader()
	if err != nil {
		return "", nil //nolint:nilerr // the read that joined the edition reported it
	}
	defer reader.Close()
	spelled, err = st.s.h.CheckLanguage(je.file.Path, reader, st.s.doc.SourceLocale, je.key.Locale)
	if other, ok := errors.AsType[*format.OtherLanguageError](err); ok {
		return "", &change.Error{Code: change.CodeUnsupported, Capability: "edition", Field: "at/edition", Message: st.label(je.file.Path) + " " + other.Reason()}
	}
	if err != nil {
		return "", &change.Error{Code: change.CodeUnsupported, Capability: "edition", Field: "at/edition", Message: st.label(je.file.Path) + " can't be read for the language it holds, so nothing is written over it: " + err.Error()}
	}
	return spelled, nil
}
