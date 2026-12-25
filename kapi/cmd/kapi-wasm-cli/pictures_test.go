//go:build js && wasm

package main

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"syscall/js"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const officeNS = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

// deck is a presentation. Its first slide has a text and a picture with an
// alternative text, its second only a picture, and its third a text and a picture of
// a kind nobody draws.
func deck(t *testing.T, picture string) []byte {
	t.Helper()
	const types, office = `application/vnd.openxmlformats-officedocument.presentationml.`, `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
	rels := func(list ...string) string {
		var b strings.Builder
		for _, r := range list {
			f := strings.Fields(r)
			b.WriteString(`<Relationship Id="` + f[0] + `" Type="` + office + f[1] + `" Target="` + f[2] + `"/>`)
		}
		return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + b.String() + `</Relationships>`
	}
	slide := func(shapes ...string) string {
		return `<p:sld ` + officeNS + `><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/></p:nvGrpSpPr><p:grpSpPr/>` + strings.Join(shapes, "") + `</p:spTree></p:cSld></p:sld>`
	}
	text := func(s string) string {
		return `<p:sp><p:txBody><a:bodyPr/><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:txBody></p:sp>`
	}
	pic := func(descr string) string {
		return `<p:pic><p:nvPicPr><p:cNvPr id="9" name="Shape 9"` + descr + `/></p:nvPicPr><p:blipFill><a:blip r:embed="rPic"/></p:blipFill>` +
			`<p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="952500" cy="476250"/></a:xfrm></p:spPr></p:pic>`
	}
	return zipFile(t, [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/ppt/presentation.xml" ContentType="` + types + `presentation.main+xml"/>` +
			`<Override PartName="/ppt/slides/slide1.xml" ContentType="` + types + `slide+xml"/><Override PartName="/ppt/slides/slide2.xml" ContentType="` + types + `slide+xml"/><Override PartName="/ppt/slides/slide3.xml" ContentType="` + types + `slide+xml"/></Types>`},
		{"_rels/.rels", rels("rId1 officeDocument ppt/presentation.xml")},
		{"ppt/presentation.xml", `<p:presentation ` + officeNS + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/><p:sldId id="257" r:id="rId2"/><p:sldId id="258" r:id="rId3"/></p:sldIdLst></p:presentation>`},
		{"ppt/_rels/presentation.xml.rels", rels("rId1 slide slides/slide1.xml", "rId2 slide slides/slide2.xml", "rId3 slide slides/slide3.xml")},
		{"ppt/slides/slide1.xml", slide(text("Harbour"), pic(` descr="The north pier"`))},
		{"ppt/slides/slide2.xml", slide(pic(""))},
		{"ppt/slides/slide3.xml", slide(text("Costs"), pic(""))},
		{"ppt/slides/_rels/slide1.xml.rels", rels("rPic image ../media/pier.png")},
		{"ppt/slides/_rels/slide2.xml.rels", rels("rPic image ../media/pier.png")},
		{"ppt/slides/_rels/slide3.xml.rels", rels("rPic image ../media/chart.emf")},
		{"ppt/media/pier.png", picture},
		{"ppt/media/chart.emf", "a chart"},
	})
}

// Every picture stands at a text the page draws, and labPicture reads it from the
// file by the id it has there.
func TestLabPictures(t *testing.T) {
	require.NoError(t, ensureApp())
	var drawn strings.Builder
	require.NoError(t, png.Encode(&drawn, image.NewGray(image.Rect(0, 0, 4, 2))))
	t.Chdir(t.TempDir())
	dir, err := os.Getwd()
	require.NoError(t, err)
	path := filepath.Join(dir, "a.pptx")
	require.NoError(t, os.WriteFile(path, deck(t, drawn.String()), 0o644))

	without := doInspectAnnotated(path, annotateOptions{}).(map[string]any)
	require.Equal(t, true, without["ok"], without["error"])
	assert.NotContains(t, without, "pictures", "only for a page that asks")

	res := doInspectAnnotated(path, annotateOptions{Pictures: true}).(map[string]any)
	require.Equal(t, true, res["ok"], res["error"])
	var tree struct {
		Render struct {
			Children []struct {
				BlockID string      `json:"blockId"`
				Runs    []model.Run `json:"runs"`
			} `json:"children"`
		} `json:"render"`
	}
	require.NoError(t, json.Unmarshal([]byte(res["json"].(string)), &tree))
	at := map[string][]passage.Picture{}
	require.NoError(t, json.Unmarshal([]byte(res["pictures"].(string)), &at))
	shown := map[string][]passage.Picture{}
	for _, n := range tree.Render.Children {
		if pictures := at[n.BlockID]; pictures != nil {
			shown[model.RunsDisplayText(n.Runs)] = pictures
		}
	}
	assert.Len(t, shown, len(at), "every one is at a text of the page")
	size := func(p passage.Picture) passage.Picture {
		p.At, p.Width, p.Height = model.PictureBelow, 100, 50
		return p
	}
	assert.Equal(t, map[string][]passage.Picture{
		"Harbour": {
			// The page leaves out the block that holds this text.
			size(passage.Picture{ID: "ppt/media/pier.png", Text: "The north pier"}),
			size(passage.Picture{ID: "ppt/media/pier.png", Slide: 2}),
		},
		"Costs": {size(passage.Picture{ID: "ppt/media/chart.emf"})},
	}, shown)

	read := func(args ...any) js.Value {
		t.Helper()
		values := make([]js.Value, len(args))
		for i, a := range args {
			values[i] = js.ValueOf(a)
		}
		v, err := awaitPromise(t.Context(), labPicture(js.Undefined(), values).(js.Value))
		require.NoError(t, err)
		return v
	}
	v := read(path, "ppt/media/pier.png")
	require.True(t, v.Get("ok").Bool(), v.Get("error").String())
	assert.Equal(t, "image/png", v.Get("type").String())
	data := make([]byte, v.Get("data").Length())
	js.CopyBytesToGo(data, v.Get("data"))
	assert.Equal(t, drawn.String(), string(data))

	for _, tt := range []struct {
		id   string
		code change.Code
	}{
		{"ppt/media/chart.emf", change.CodeUnsupported},
		{"ppt/presentation.xml", change.CodeUnsupported},
		{"ppt/media/none.png", change.CodeNotFound},
		{"../a.png", change.CodeNotFound},
	} {
		v := read(path, tt.id)
		assert.False(t, v.Get("ok").Bool(), tt.id)
		assert.Equal(t, string(tt.code), v.Get("code").String(), tt.id)
		assert.True(t, v.Get("data").IsUndefined(), tt.id)
	}
	assert.False(t, read(path).Get("ok").Bool(), "a call without an id")
}

// A picture before the first text is given under no block, and one the document only
// links to has no id to ask for.
func TestPagePictures_beforeTheFirstText(t *testing.T) {
	pic := func(p model.Picture) *model.Part {
		return &model.Part{Type: model.PartMedia, Resource: model.NewPictureMedia("m", p)}
	}
	block := model.NewBlock("b1", "One")
	out := pagePictures([]*model.Part{
		nil,
		pic(model.Picture{Part: "a.png", At: model.PictureBelow}),
		{Type: model.PartBlock, Resource: block},
		pic(model.Picture{Address: "https://example.com/b.png", At: model.PictureBelow}),
	}, nil)
	require.Len(t, out[""], 2, "with no page to draw, no text is drawn either")
	assert.Equal(t, "a.png", out[""][0].ID)
	assert.Equal(t, passage.Picture{At: model.PictureBelow, Linked: true}, out[""][1])
}
