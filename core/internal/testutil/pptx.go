package testutil

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// BuildDeck is a presentation with a slide for each of slides, which holds its shapes: a word
// is a text, and !pier a picture, which is the 4 by 2 pixels of
// ppt/media/pier.png. !web is one the file only links to. What follows a colon is
// the alternative text, as in !pier:Boats.
func BuildDeck(t testing.TB, slides ...string) []byte {
	t.Helper()
	const (
		ns  = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
		typ = "application/vnd.openxmlformats-officedocument.presentationml."
		rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	)
	relationships := func(list string) string {
		return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + list + `</Relationships>`
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	put := func(name, body string) {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(body))
		require.NoError(t, err)
	}
	var types, ids, rels strings.Builder
	for i, shapes := range slides {
		n := i + 1
		fmt.Fprintf(&types, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="%sslide+xml"/>`, n, typ)
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="r%d"/>`, 255+n, n)
		fmt.Fprintf(&rels, `<Relationship Id="r%d" Type="%sslide" Target="slides/slide%d.xml"/>`, n, rel, n)
		var tree strings.Builder
		for shape := range strings.FieldsSeq(shapes) {
			id, picture := strings.CutPrefix(shape, "!")
			if !picture {
				fmt.Fprintf(&tree, `<p:sp><p:txBody><a:bodyPr/><a:p><a:r><a:t>%s</a:t></a:r></a:p></p:txBody></p:sp>`, shape)
				continue
			}
			id, alt, _ := strings.Cut(id, ":")
			fmt.Fprintf(&tree, `<p:pic><p:nvPicPr><p:cNvPr id="4" name="" descr="%s"/></p:nvPicPr><p:blipFill><a:blip r:embed="%s"/></p:blipFill>`+
				`<p:spPr><a:xfrm><a:ext cx="952500" cy="476250"/></a:xfrm></p:spPr></p:pic>`, alt, id)
		}
		put(fmt.Sprintf("ppt/slides/slide%d.xml", n), `<p:sld `+ns+`><p:cSld><p:spTree>`+tree.String()+`</p:spTree></p:cSld></p:sld>`)
		put(fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", n), relationships(`<Relationship Id="pier" Type="`+rel+`image" Target="../media/pier.png"/>`+
			`<Relationship Id="web" Type="`+rel+`image" Target="https://example.com/a.png" TargetMode="External"/>`))
	}
	put("[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`+
		`<Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="`+typ+`presentation.main+xml"/>`+types.String()+`</Types>`)
	put("_rels/.rels", relationships(`<Relationship Id="r1" Type="`+rel+`officeDocument" Target="ppt/presentation.xml"/>`))
	put("ppt/presentation.xml", `<p:presentation `+ns+`><p:sldIdLst>`+ids.String()+`</p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/></p:presentation>`)
	put("ppt/_rels/presentation.xml.rels", relationships(rels.String()))
	var pier strings.Builder
	require.NoError(t, png.Encode(&pier, image.NewGray(image.Rect(0, 0, 4, 2))))
	put("ppt/media/pier.png", pier.String())
	require.NoError(t, zw.Close())
	return buf.Bytes()
}
