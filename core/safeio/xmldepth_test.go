package safeio_test

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/safeio"
)

// readXML reads doc through a reader that allows max nested elements.
func readXML(doc string, max int) (string, error) {
	out, err := io.ReadAll(safeio.DefaultBudget().WithMaxDepth(max).XMLReader(strings.NewReader(doc), "word/document.xml"))
	return string(out), err
}

func TestXMLReaderCountsOpenElements(t *testing.T) {
	for name, tc := range map[string]struct {
		doc   string
		depth int
	}{
		"one element":               {`<a/>`, 1},
		"siblings":                  {`<a><b/><b></b><b>x</b></a>`, 2},
		"nested":                    {`<a><b><c>x</c></b></a>`, 3},
		"self-closing, with space":  {`<a><b x="1" /><b x="1" /></a>`, 2},
		"slash in a value":          {`<a><b x="/"><c/></b></a>`, 3},
		"greater-than in a value":   {`<a><b x="/>" y='/>'><c/></b></a>`, 3},
		"quote in the other quote":  {`<a><b x="'" y='"'/><b/></a>`, 2},
		"comment":                   {`<a><!-- <b><c><d> - -> --><b/></a>`, 2},
		"CDATA":                     {`<a><![CDATA[<b><c><d>]] >]]><b/></a>`, 2},
		"processing instruction":    {`<?xml version="1.0"?><a><?p <b><c> ?><b/></a>`, 2},
		"document type":             {`<!DOCTYPE a [ <!ELEMENT a (b)> <!ENTITY e "<x><y><z>"> <!-- <x> ' --> ]><a><b/></a>`, 2},
		"document type with an URI": {`<!DOCTYPE a PUBLIC "-//X//>" 'a.dtd'><a><b/></a>`, 2},
		"names of every kind":       {`<_a><w:b><é/></w:b></_a>`, 3},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.depth, xmlDepth(t, tc.doc, true), "the depth encoding/xml finds")

			out, err := readXML(tc.doc, tc.depth)
			require.NoError(t, err)
			assert.Equal(t, tc.doc, out)

			_, err = readXML(tc.doc, tc.depth-1)
			if tc.depth == 1 {
				require.NoError(t, err, "a limit of 0 is no limit")
				return
			}
			require.ErrorIs(t, err, safeio.ErrTooDeep)
		})
	}
}

func TestXMLReaderErrorNamesTheFileAndTheLimit(t *testing.T) {
	doc := strings.Repeat("<a>", 20) + strings.Repeat("</a>", 20)
	r := safeio.DefaultBudget().WithMaxDepth(10).XMLReader(strings.NewReader(doc), "word/document.xml")
	_, err := io.ReadAll(r)
	require.EqualError(t, err, "the content of word/document.xml is nested deeper than the limit of 10 levels")

	le, ok := errors.AsType[*safeio.LimitError](err)
	require.True(t, ok)
	assert.EqualValues(t, 10, le.Limit)
	assert.EqualValues(t, 11, le.Got)

	_, err = r.Read(make([]byte, 8))
	require.ErrorIs(t, err, safeio.ErrTooDeep, "the error stays")
}

func TestXMLReaderKeepsTheByteBudget(t *testing.T) {
	_, err := io.ReadAll(safeio.DefaultBudget().WithMaxBytes(4).XMLReader(strings.NewReader("<abc/>"), "a.xml"))
	require.ErrorIs(t, err, safeio.ErrByteBudget)
}

// TestXMLReaderReadsAnyChunk feeds a byte at a time, so each construct is cut
// at every place.
func TestXMLReaderReadsAnyChunk(t *testing.T) {
	doc := `<!DOCTYPE a [<!-- > --><!ENTITY e "<x>">]><a><!--<b>--><![CDATA[<b>]]><?p <b>?><b x=">"/><b><c/></b></a>`
	for max, want := range map[int]error{3: nil, 2: safeio.ErrTooDeep} {
		_, err := io.ReadAll(safeio.DefaultBudget().WithMaxDepth(max).XMLReader(iotest.OneByteReader(strings.NewReader(doc)), "a.xml"))
		require.ErrorIs(t, err, want)
	}
}

// TestXMLReaderPassesOtherText covers what is not XML in UTF-8: the bytes come
// through, for the parser to refuse.
func TestXMLReaderPassesOtherText(t *testing.T) {
	utf16 := strings.Repeat("<\x00a\x00>\x00", 100)
	for _, doc := range []string{utf16, strings.Repeat("1 < 2 ", 100), "<", "<!", "<!-", "<a", `<a b="`, "</a></a><a/>"} {
		out, err := readXML(doc, 5)
		require.NoError(t, err, "%q", doc)
		assert.Equal(t, doc, out)
	}
}

// xmlDepth returns how deep encoding/xml finds the elements of doc nested, and
// -1 when it cannot read doc.
func xmlDepth(t *testing.T, doc string, strict bool) int {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(doc))
	dec.Strict = strict
	depth, deepest := 0, 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return deepest
		}
		if err != nil {
			return -1
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
			deepest = max(deepest, depth)
		case xml.EndElement:
			depth--
		}
	}
}

func FuzzXMLReaderAgreesWithEncodingXML(f *testing.F) {
	for _, doc := range []string{
		`<a><b x="/>"/><!-- <c> --><![CDATA[<c>]]><?p <c>?></a>`,
		`<!DOCTYPE a [<!ENTITY e "<x>"><!-- ' -->]><a><b><c/></b></a>`,
		`<a b='>'></a>`, `<a><b><c></a><d e=f><g h/>`, `<!-- -- --><a/>`, `<!><a/>`, `<![CDATA[]]]>`,
	} {
		f.Add(doc)
	}
	f.Fuzz(func(t *testing.T, doc string) {
		// A decoder that is not strict closes the elements an end tag leaves
		// open, so it can only find fewer than the reader counts.
		if depth := xmlDepth(t, doc, false); depth > 1 {
			_, err := readXML(doc, depth-1)
			require.ErrorIs(t, err, safeio.ErrTooDeep)
		}
		depth := xmlDepth(t, doc, true)
		if depth < 1 {
			t.Skip("encoding/xml reads no element")
		}
		_, err := readXML(doc, depth)
		require.NoError(t, err)
		if depth > 1 {
			_, err = readXML(doc, depth-1)
			require.ErrorIs(t, err, safeio.ErrTooDeep)
		}
	})
}
