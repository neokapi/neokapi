package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Where a document puts a text and how it shows it say nothing about the text.
// These tests push a file in which only that changes, as a released kapi pushes
// it: the server has to take the change, and nothing else may move.

var (
	layoutRed    = model.Color{Value: "#c00000"}
	layoutYellow = model.Color{Value: "#ffff00"}
)

// colored gives the paragraph that reads text a red word and a cell.
func colored(text string, color model.Color, rows int) func(*model.Block) {
	return func(b *model.Block) {
		if b.SourceText() != text {
			return
		}
		b.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell,
			Cell: &model.CellPosition{Table: b.Name, Row: 1, Column: 1, Columns: 2, Rows: rows}})
		b.MarkAppearance(model.AppearanceAnnotation{Align: model.AlignCenter, CellBackground: layoutYellow},
			[]model.Look{{End: 5, Color: color}, {End: len(text)}})
	}
}

// changeRows counts the rows of the change log.
func (c *checkout) changeRows() int {
	c.t.Helper()
	pg := c.deps.ContentStore.(*bstore.PostgresStore)
	var n int
	require.NoError(c.t, pg.DB().QueryRowContext(c.t.Context(),
		`SELECT COUNT(*) FROM change_log WHERE project_id=$1`, c.pid).Scan(&n))
	return n
}

func (c *checkout) translate(text, translation string) {
	c.t.Helper()
	for _, r := range c.rows() {
		if r.Block.SourceText() != text {
			continue
		}
		_, err := c.deps.ContentStore.UpdateBlock(c.t.Context(), c.pid, c.stream, r.ID, func(cur *venue.StoredBlock) error {
			cur.Block.SetEdition(model.Variant("nb"), model.Edition{
				Runs: []model.Run{{Text: &model.TextRun{Text: translation}}}, Status: model.Status(model.TargetStatusEstablished),
				Derived: &model.Derivation{Rev: r.SourceRevision},
			})
			return nil
		})
		require.NoError(c.t, err)
	}
}

func TestAPushOfAnotherColour(t *testing.T) {
	c := newCheckout(t, "colour")
	c.push("Hello there", "Read on")
	c.push("Hello there", "Read on")
	require.Zero(t, c.sent)
	c.translate("Hello there", "Hei der")
	before, logged := c.rows()[0], c.changeRows()

	// A newer kapi reads more of the same file. The text with a look goes over
	// once, and no other.
	c.decorate = colored("Hello there", layoutRed, 3)
	c.push("Hello there", "Read on")
	assert.Equal(t, 1, c.sent)
	c.push("Hello there", "Read on")
	assert.Zero(t, c.sent)

	c.decorate = colored("Hello there", layoutYellow, 3)
	c.push("Hello there", "Read on")
	assert.Equal(t, 1, c.sent)
	after := c.rows()[0]
	require.Len(t, after.Block.TextLooks(), 1)
	assert.Equal(t, layoutYellow, after.Block.TextLooks()[0].Color)
	assert.Equal(t, model.AlignCenter, after.Block.Appearance().Align)

	// The size of a table counts too, and it stands beside the text as well.
	c.decorate = colored("Hello there", layoutYellow, 7)
	c.push("Hello there", "Read on")
	assert.Equal(t, 1, c.sent)
	after = c.rows()[0]
	s, _ := after.Block.Structure()
	assert.Equal(t, 7, s.Cell.Rows)

	// It is the same text, with the same translation, and nothing was written
	// about it.
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, before.ContentHash, after.ContentHash)
	assert.Equal(t, before.ContextHash, after.ContextHash)
	assert.Equal(t, before.SourceRevision, after.SourceRevision)
	nb, ok := after.Block.Edition(model.Variant("nb"))
	require.True(t, ok)
	assert.Equal(t, "Hei der", model.RunsText(nb.Runs))
	assert.Equal(t, model.Status(model.TargetStatusEstablished), nb.Status)
	assert.Equal(t, after.SourceRevision, nb.Derived.Rev)
	assert.Equal(t, logged, c.changeRows())

	// What the file no longer has is gone on the server.
	c.decorate = nil
	c.push("Hello there", "Read on")
	assert.Equal(t, 1, c.sent)
	c.push("Hello there", "Read on")
	assert.Zero(t, c.sent)
	after = c.rows()[0]
	assert.True(t, after.Block.Appearance().IsZero())
	assert.Empty(t, after.Block.TextLooks())
	s, _ = after.Block.Structure()
	assert.Nil(t, s.Cell)
	assert.NotContains(t, after.Block.Properties, store.PropLayoutHash)
}

// A person changed the text on the server. The file still holds the text it
// held, with the look it had, so a push of it sends nothing.
func TestAPushOfAColouredTextSomebodyCorrected(t *testing.T) {
	c := newCheckout(t, "colour-corrected")
	c.decorate = colored("Hello there", layoutRed, 3)
	c.push("Hello there", "Read on")
	c.correct("Hello there", "Hello over there")
	c.push("Hello there", "Read on")
	assert.Zero(t, c.sent)

	c.decorate = colored("Hello there", layoutYellow, 3)
	c.push("Hello there", "Read on")
	assert.Equal(t, 1, c.sent)
	c.push("Hello there", "Read on")
	assert.Zero(t, c.sent)
	assert.Equal(t, []string{"Hello over there", "Read on"}, c.texts())
}

// The server takes the hash of what arrives. A producer that sends one of its
// own cannot keep its next push, or another person's, from being compared.
func TestAPushThatNamesALayoutHash(t *testing.T) {
	c := newCheckout(t, "layout-named")
	c.decorate = func(b *model.Block) {
		b.Properties = map[string]string{store.PropLayoutHash: "0123456789abcdef"}
	}
	c.push("Hello there")
	assert.NotContains(t, c.rows()[0].Block.Properties, store.PropLayoutHash)
	c.decorate = nil
	c.push("Hello there")
	assert.Zero(t, c.sent)
}
