package openxml

import (
	"maps"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// An icon keeps its run in a translation, wherever the translation puts it. The
// other text takes the properties of the source run in its place, those of the
// source's stretch of text in its place, or those all runs share. A translation
// with a | gives each text run of the source its text and keeps the codes.
func TestTranslationKeepsTheRunOfAnIcon(t *testing.T) {
	const (
		phone = "\uF028"
		mail  = "\uF02A"
		size  = `<w:sz w:val="40"/>`
		red   = `<w:color w:val="FF0000"/>`
		blue  = `<w:color w:val="0000FF"/>`
		wing  = `<w:rFonts w:ascii="Wingdings" w:hAnsi="Wingdings"/>`
		web   = `<w:rFonts w:ascii="Webdings" w:hAnsi="Webdings"/>`
	)
	run := func(props, text string) string {
		if props != "" {
			props = `<w:rPr>` + props + `</w:rPr>`
		}
		return `<w:r>` + props + `<w:t xml:space="preserve">` + text + `</w:t></w:r>`
	}
	for _, tc := range []struct {
		name, source, translation, want string
	}{
		{
			"in its place", run("", "Press ") + run(wing, phone) + run(red, " to call"),
			"Trykk " + phone + " for å ringe", run("", "Trykk ") + run(wing, phone) + run(red, " for å ringe"),
		},
		{
			"at the end", run(size, "Call: ") + run(wing+size, phone) + run(size+red, " now"),
			"Ring nå: " + phone, run(size, "Ring nå: ") + run(wing+size, phone),
		},
		{
			"alone with text in front of it", run(wing, phone) + run("", " Call us"),
			"Ring oss " + phone, run("", "Ring oss ") + run(wing, phone),
		},
		{
			"two of them that change places", run(wing, phone) + run("", " or ") + run(web, mail),
			mail + " eller " + phone, run(web, mail) + run("", " eller ") + run(wing, phone),
		},
		{
			"one used twice", run(wing, phone) + run("", " Call us"),
			phone + " Ring " + phone, run(wing, phone) + run("", " Ring ") + run(wing, phone),
		},
		{
			"the same one in two formats", run(wing, phone) + run("", " and ") + run(web+red, phone),
			phone + " og " + phone, run(wing, phone) + run("", " og ") + run(web+red, phone),
		},
		{
			"left out", run(red, "Press ") + run(wing, phone) + run("", " to call"),
			"Trykk for å ringe", run("", "Trykk for å ringe"),
		},
		{
			"in a run with text", run(wing, phone+"1") + run("", " Call us"),
			phone + "1 Ring oss", run(wing, phone) + run("", "1 Ring oss"),
		},
		{
			"none in the source", run(red, "Press ") + run("", " to call"),
			"Trykk " + phone, run("", "Trykk "+phone),
		},
		{
			"at the end of its own run", run(red, "Call "+phone+" now") + run(blue+`<w:b/>`, "today"),
			"Ring straks " + phone + "|i dag", run(red, "Ring straks "+phone) + run(blue+`<w:b/>`, "i dag"),
		},
		{
			"in the run of other text", run(wing, phone) + run(red, " now ") + run(blue+`<w:b/>`, "today"),
			"Nå |" + phone + " |i dag", run("", "Nå ") + run(wing, phone) + run(red, " ") + run(blue+`<w:b/>`, "i dag"),
		},
		{
			"one of two left out", run(red+wing, phone) + run("", " or ") + run(blue+wing, phone) + run("", " now"),
			"Nå| eller |" + phone + "| straks", run("", "Nå eller ") + run(blue+wing, phone) + run("", " straks"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tryWriteEdited(t, replayDocx(t, `<w:p>`+tc.source+`</w:p>`), "a.docx", "nb", func(b *model.Block) {
				texts := strings.Split(tc.translation, "|")
				if len(texts) == 1 {
					b.SetTargetText("nb", tc.translation)
					return
				}
				var target []model.Run
				for _, r := range b.SourceRuns() {
					if r.Text != nil {
						r, texts = model.TextR(texts[0]), texts[1:]
					}
					target = append(target, r)
				}
				require.Empty(t, texts)
				b.SetTargetRuns("nb", target)
			})
			require.NoError(t, err)
			assert.Equal(t, replayDocHead+`<w:p>`+tc.want+`</w:p>`+replayDocTail, string(zipPart(t, got, "word/document.xml")))
		})
	}
}

// A translation that is one text between two codes, as a person writes it, keeps
// the font of every icon in the public Word files.
func TestTranslationKeepsTheIconsOfEveryFile(t *testing.T) {
	upper := func(runs []model.Run) (out []model.Run) {
		for _, r := range runs {
			if r.Text == nil {
				out = append(out, r)
				continue
			}
			text := strings.ToUpper(r.Text.Text) + "."
			if n := len(out); n > 0 && out[n-1].Text != nil {
				out[n-1].Text.Text += text
				continue
			}
			out = append(out, model.TextR(text))
		}
		return out
	}
	wordFiles(t, func(t *testing.T, name string, data []byte) {
		got, err := tryWriteEdited(t, data, name, "fr", func(b *model.Block) {
			b.SetTargetRuns("fr", upper(b.SourceRuns()))
		})
		require.NoError(t, err)
		icons := func(file []byte, part string) map[string]int {
			out := map[string]int{}
			for _, c := range formattedChars(t, zipPart(t, file, part)) {
				if !unicode.Is(unicode.Co, c.char) {
					continue
				}
				for line := range strings.Lines(c.props) {
					if strings.HasPrefix(line, "rFonts") {
						out[string(c.char)+line]++
					}
				}
			}
			return out
		}
		for part := range zipEntries(t, data) {
			if strings.HasPrefix(part, "word/") && strings.HasSuffix(part, ".xml") && !strings.Contains(part, "glossary") {
				want := icons(data, part)
				if got := icons(got, part); !maps.Equal(want, got) {
					assert.Equal(t, want, got, part)
				}
			}
		}
	})
}
