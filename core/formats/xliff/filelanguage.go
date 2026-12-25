package xliff

import (
	"bytes"
	"fmt"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// Each <file> of an XLIFF 1.2 document names the language of its translations
// in target-language.

var _ format.LanguageNamer = (*Writer)(nil)

// NameLanguage makes every <file> of the document name the language SetLocale
// tells the writer (format.LanguageNamer).
func (w *Writer) NameLanguage(spelled model.LocaleID) { w.nameAs = spelled }

// fileElement is a <file> of the document the writer writes.
type fileElement struct {
	// first is the index of its first block.
	first int
	// declared is the target-language read, empty when it had none.
	declared model.LocaleID
}

// fileAt is the <file> that holds the block at index i.
func (w *Writer) fileAt(i int) fileElement {
	var at fileElement
	for _, f := range w.files {
		if f.first > i {
			break
		}
		at = f
	}
	return at
}

// labelOf is the language f names in the document written: the one
// NameLanguage asks for, else the one it named, else targetLang.
func (w *Writer) labelOf(f fileElement, targetLang model.LocaleID) model.LocaleID {
	switch {
	case !w.nameAs.IsEmpty():
		return w.nameAs
	case !f.declared.IsEmpty():
		return f.declared
	}
	return targetLang
}

// receivesTranslation reports whether the writer writes a translation into
// targetLang in the <file> at index i: any for a document that is to name the
// language (NameLanguage), and otherwise one the reader did not read there.
func (w *Writer) receivesTranslation(i int, targetLang model.LocaleID) bool {
	if i >= len(w.files) {
		return false
	}
	end := len(w.blocks)
	if i+1 < len(w.files) {
		end = w.files[i+1].first
	}
	for _, b := range w.blocks[w.files[i].first:end] {
		if b.HasTarget(targetLang) && (!w.nameAs.IsEmpty() || !targetAsRead(b)) {
			return true
		}
	}
	return false
}

// fileTagger returns the function that writes the language into the start tag
// of the document's next <file>.
//
// A <file> that names no language is given targetLang once a translation into
// it is written there. An edit of something else leaves it as it is: another
// <file> of the document can hold another language, and its name would file
// these translations under it. Okapi's writer names the language in the first
// <file> whatever it holds, and the okapi-compat configuration does so.
func (w *Writer) fileTagger(targetLang, okapiLang model.LocaleID) func(tag []byte) []byte {
	next := 0
	return func(tag []byte) []byte {
		i := next
		next++
		if !w.keepsSpelling() {
			if i == 0 {
				return injectTargetLanguage(tag, okapiLang)
			}
			return tag
		}
		if !w.nameAs.IsEmpty() {
			if named, ok := format.SetXMLLanguage(tag, "target-language", w.nameAs); ok {
				return named
			}
		}
		if w.receivesTranslation(i, targetLang) {
			return injectTargetLanguage(tag, w.labelOf(fileElement{}, targetLang))
		}
		return tag
	}
}

// injectTargetLanguage gives a <file> start tag a target-language when it has
// none.
func injectTargetLanguage(tag []byte, lang model.LocaleID) []byte {
	if lang.IsEmpty() || bytes.Contains(tag, []byte("target-language=")) {
		return tag
	}
	// Insert before the closing '>' (or '/>' for self-closing).
	at := len(tag) - 1
	if at >= 1 && tag[at-1] == '/' {
		at--
	}
	out := make([]byte, 0, len(tag)+len(lang)+20)
	out = append(out, tag[:at]...)
	out = fmt.Appendf(out, ` target-language="%s"`, xmlesc.Attr(string(lang)))
	return append(out, tag[at:]...)
}

// rewriteFileTags returns text, a stretch of the document's skeleton, with
// each <file> start tag in it as tagger returns it.
func rewriteFileTags(text []byte, tagger func([]byte) []byte) []byte {
	if !bytes.Contains(text, []byte("file")) {
		return text
	}
	var out []byte
	written := 0
	for i := 0; i < len(text); {
		if text[i] != '<' {
			i++
			continue
		}
		n := format.XMLMarkupLen(text[i:])
		if n < 0 {
			break
		}
		if tag := text[i : i+n]; isFileTag(tag) {
			out = append(append(out, text[written:i]...), tagger(tag)...)
			written = i + n
		}
		i += n
	}
	if written == 0 {
		return text
	}
	return append(out, text[written:]...)
}

// isFileTag reports whether tag is the start tag of a <file>, with or without
// a namespace prefix.
func isFileTag(tag []byte) bool {
	end := bytes.IndexAny(tag, " \t\r\n/>")
	if end < 1 {
		return false
	}
	name := tag[1:end]
	if colon := bytes.LastIndexByte(name, ':'); colon >= 0 {
		name = name[colon+1:]
	}
	return string(name) == "file"
}
