// An edit written into the bytes a spreadsheet string was read from.

package openxml

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// smlEditedSource writes the edit of a string's source into the content its
// element had in the file (cellSourceProp). Each <t> keeps its attributes and
// the bytes of the characters the edit kept, and the elements around it stay as
// the file has them. rendered is the content the writer builds from the edited
// runs. smlEditedSource reports false when the file's content cannot take the
// edit and give the same text and formatting as rendered, or when the block has
// no such content.
func (w *Writer) smlEditedSource(block *model.Block, rendered string) (string, bool) {
	src := block.Properties[cellSourceProp]
	if src == "" {
		return "", false
	}
	m, ok := w.matchBlockEdit(block)
	if !ok {
		return "", false
	}
	texts, ok := smlTexts([]byte(src))
	if !ok {
		return "", false
	}
	var chars []rune
	for _, t := range texts {
		chars = append(chars, t.chars...)
	}
	if !slices.Equal(chars, m.read.chars) {
		return "", false
	}
	var splices []splice
	e := 0
	for _, t := range texts {
		end := t.first + len(t.chars)
		content, text, n := t.edited([]byte(src), m, e, func(c int) bool { return c < end })
		e += n
		if text == string(t.chars) {
			continue
		}
		if text == "" {
			return "", false
		}
		splices = append(splices,
			splice{t.open, t.start, spacePreservingTag(src[t.open:t.start], text)},
			splice{t.start, t.end, content})
	}
	out, ok := applySplices([]byte(src), splices)
	if !ok {
		return "", false
	}
	runs, phonetic := (&smlParser{}).parseRst(out)
	if renderSMLRichText(rstModelRuns(runs))+phonetic != rendered {
		return "", false
	}
	return out, true
}

// smlTexts lists the <t> elements of a CT_Rst element's content that hold its
// text, without those of a phonetic run. It reports false for content it cannot
// place character by character.
func smlTexts(content []byte) ([]wmlSourceText, bool) {
	d := newRawDecoder(content)
	var texts []wmlSourceText
	first := 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return texts, true
		}
		if err != nil {
			return nil, false
		}
		t, ok := tok.(xml.StartElement)
		if !ok || t.Name.Local != "t" && t.Name.Local != "rPh" {
			continue
		}
		st := wmlSourceText{open: int(d.Offset()), start: int(d.EndOffset()), first: first}
		raw := d.Raw()
		empty := len(raw) >= 2 && raw[len(raw)-2] == '/'
		if err := skipElement(d); err != nil {
			return nil, false
		}
		if t.Name.Local == "rPh" || empty {
			continue // a reading guide, or <t/>, which holds no character
		}
		st.end, st.close = int(d.Offset()), int(d.EndOffset())
		if st.chars, st.at, ok = placeChars(content, st.start, st.end); !ok {
			return nil, false
		}
		first += len(st.chars)
		texts = append(texts, st)
	}
}
