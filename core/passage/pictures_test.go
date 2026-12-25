package passage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// withPictures is an answer's texts, each with the pictures that stand at it.
func withPictures(p *passage.Passage) []string {
	var out []string
	for _, u := range p.Units {
		out = append(out, text(u.Source.Runs))
		for _, pic := range u.Pictures {
			line := string(pic.At) + " " + pic.ID
			if pic.Linked {
				line += "linked"
			}
			if pic.Slide > 0 {
				line += fmt.Sprintf(" slide=%d", pic.Slide)
			}
			out = append(out, "  "+line)
		}
	}
	return out
}

func TestReader_Pictures(t *testing.T) {
	const pier = "ppt/media/pier.png"
	r := checkout(t, map[string]string{
		"deck.pptx":    string(testutil.BuildDeck(t, "!pier Harbour !pier Boats", "!web:Map Berths", "!pier")),
		"nb/deck.pptx": string(testutil.BuildDeck(t, "!pier Havn !pier Båter", "!web:Kart Kaier", "!pier")),
		"mute.pptx":    string(testutil.BuildDeck(t, "!pier", "!web", "Harbour !pier Boats", "Crews Nets Ropes Sails")),
	})
	whole := []string{
		"Harbour", "  below " + pier, "  below " + pier, "Boats",
		"Map", "  above linked", "Berths", "  below " + pier + " slide=3",
	}
	read := func(q passage.Request) *passage.Passage {
		t.Helper()
		p, err := r.Read(context.Background(), q)
		require.NoError(t, err)
		return p
	}
	doc := passage.Request{Ref: passage.At("deck.pptx", "", model.EditionKey{}), Extent: passage.ExtentDocument}
	assert.Equal(t, whole, withPictures(read(doc)))

	beside := doc
	beside.Ref = passage.At("deck.pptx", "", model.Variant("nb"))
	assert.Equal(t, whole, withPictures(read(beside)), "a translation beside it moves no picture")

	first := doc
	first.Ref.Doc = "mute.pptx"
	assert.Equal(t, []string{"Harbour", "  above " + pier + " slide=1", "  above linked slide=2", "  below " + pier, "Boats", "Crews", "Nets", "Ropes", "Sails"},
		withPictures(read(first)), "what comes before the first text of a document stands at that text")
	later := first
	later.Ref.Block, later.Limit = keyOf(t, r, "mute.pptx", "Ropes"), 3
	assert.Equal(t, []string{"Nets", "Ropes", "Sails"}, withPictures(read(later)), "and at no other")
	narrowed := first
	narrowed.Only = &passage.Only{Text: "boats"}
	assert.Equal(t, []string{"Boats"}, withPictures(read(narrowed)), "nor at the first one that is left of it")

	pages := []string{}
	for q := doc; ; {
		q.Limit = 1
		p := read(q)
		pages = append(pages, withPictures(p)...)
		if p.After == "" {
			break
		}
		q.Cursor = p.After
	}
	assert.Equal(t, whole, pages, "a page has the pictures of its own texts")
}

// TestReader_ManyPictures: a file can put any number of pictures in one place.
func TestReader_ManyPictures(t *testing.T) {
	r := checkout(t, map[string]string{"deck.pptx": string(testutil.BuildDeck(t, "Harbour "+strings.Join(slices.Repeat([]string{"!pier"}, 150), " ")))})
	p, err := r.Read(context.Background(), passage.Request{Ref: passage.At("deck.pptx", "", model.EditionKey{}), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Len(t, p.Units[0].Pictures, 100)
}

// TestReader_PictureInACell: only a picture that stands in a table has a cell of
// its own, and never one that no table has.
func TestReader_PictureInACell(t *testing.T) {
	inTable, alone := model.NewBlock("pier", "North pier"), model.NewBlock("after", "After the table")
	inTable.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell, Cell: &model.CellPosition{Table: "t", Row: 2, Column: 1}})
	at := func(place model.PicturePlace, row, column int) model.Picture {
		return model.Picture{Part: "pier.png", At: place, Row: row, Column: column}
	}
	r := &passage.Reader{Source: oneStretch{
		Document: passage.Document{Doc: "berths.xlsx", Format: "openxml", Language: "en"}, At: -1,
		Blocks: []passage.Block{
			{Block: inTable, Pictures: []model.Picture{at(model.PictureBelow, 2, 3), at(model.PictureInText, 2, 3), at(model.PictureBelow, 9_000_000, 3), at(model.PictureBelow, 0, 0)}},
			{Block: alone, Pictures: []model.Picture{at(model.PictureBelow, 2, 3)}},
		},
	}}
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("berths.xlsx", "", model.EditionKey{}), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	var cells [][2]int
	for _, u := range p.Units {
		for _, pic := range u.Pictures {
			cells = append(cells, [2]int{pic.Row, pic.Column})
		}
	}
	assert.Equal(t, [][2]int{{2, 3}, {}, {}, {}, {}}, cells)
}

// Word gives every picture and shape a name, and shows it on no page.
func TestRoleOf_NameOfADrawing(t *testing.T) {
	name := &model.Block{Type: "property", Properties: map[string]string{"element": "drawing-name"}}
	role, _ := passage.RoleOf(name)
	assert.Equal(t, passage.RoleCaption, role)

	shown := &model.Block{Type: "property", Properties: map[string]string{"element": "vml-textpath"}}
	role, _ = passage.RoleOf(shown)
	assert.Equal(t, passage.RoleParagraph, role, "a text a shape shows is a text of the page")
}
