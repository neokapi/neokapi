package model_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// emptyPairAndPlaceholder is a JSX catalog's block holding an empty wrapping
// element and a component that closes itself, both sent as <span></span>.
func emptyPairAndPlaceholder() []model.Run {
	return []model.Run{
		{PcOpen: &model.PcOpenRun{ID: "0", Type: "jsx:element", SubType: "span", Data: "<span>"}},
		{PcClose: &model.PcCloseRun{ID: "0", Type: "jsx:element", SubType: "span", Data: "</span>"}},
		{Text: &model.TextRun{Text: " Settings "}},
		{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:element", SubType: "span", Data: "<span style={swatch} />"}},
	}
}

// Each code goes to the provider marked with its own id, so a reply that
// moves the codes about reads each back as the code it is.
func TestSemanticHTMLMarksEachCode(t *testing.T) {
	reg := newVocabRegistry(t)
	src := emptyPairAndPlaceholder()
	wire := model.RunsSemanticHTML(src, reg)
	require.Equal(t, `<span data-kid="o0"></span> Settings <span data-kid="p2"></span>`, wire)

	reply := `<span data-kid="p2"></span> Paramètres <span data-kid="o0"></span>`
	assert.Equal(t, []model.Run{src[3], {Text: &model.TextRun{Text: " Paramètres "}}, src[0], src[1]},
		model.ParseRunsSemanticHTML(reply, src, reg), "the placeholder and the empty pair keep their places in the reply")

	xml := `<span data-kid="p2"/> Paramètres <span data-kid="o0"/>`
	assert.Equal(t, []model.Run{src[3], {Text: &model.TextRun{Text: " Paramètres "}}, src[0], src[1]},
		model.ParseRunsSemanticHTML(xml, src, reg), "each element given back closing itself")
}

// A provider that puts text inside a placeholder's element keeps the text,
// and the element's closing tag stands for nothing.
func TestSemanticHTMLMarkedPlaceholderAroundText(t *testing.T) {
	reg := newVocabRegistry(t)
	src := emptyPairAndPlaceholder()
	reply := `<span data-kid="o0"></span><span data-kid="p2"> Paramètres</span>`
	assert.Equal(t, []model.Run{src[0], src[1], src[3], {Text: &model.TextRun{Text: " Paramètres"}}},
		model.ParseRunsSemanticHTML(reply, src, reg))
}

// Paired codes close in the order the reply nests them, with the closing
// code of the code each one opened.
func TestSemanticHTMLMarkedPairsNestAsReplied(t *testing.T) {
	reg := newVocabRegistry(t)
	src := []model.Run{
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}},
		{Text: &model.TextRun{Text: "Save"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		{Text: &model.TextRun{Text: " or "}},
		{PcOpen: &model.PcOpenRun{ID: "2", Type: "fmt:italic", Data: "<i>"}},
		{Text: &model.TextRun{Text: "cancel"}},
		{PcClose: &model.PcCloseRun{ID: "2", Type: "fmt:italic", Data: "</i>"}},
	}
	wire := model.RunsSemanticHTML(src, reg)
	require.Equal(t, `<b data-kid="o1">Save</b> or <i data-kid="o2">cancel</i>`, wire)

	reply := `<i data-kid="o2">Annuler</i> ou <b data-kid="o1">enregistrer</b>`
	assert.Equal(t, []model.Run{
		src[4], {Text: &model.TextRun{Text: "Annuler"}}, src[6],
		{Text: &model.TextRun{Text: " ou "}},
		src[0], {Text: &model.TextRun{Text: "enregistrer"}}, src[2],
	}, model.ParseRunsSemanticHTML(reply, src, reg))
}

// A provider that drops the marks is read by position, as before marks.
func TestSemanticHTMLUnmarkedReplyReadsByPosition(t *testing.T) {
	reg := newVocabRegistry(t)
	src := emptyPairAndPlaceholder()
	assert.Equal(t, src, model.ParseRunsSemanticHTML(`<span></span> Settings <span></span>`, src, reg))
}

// A code without an id, or with one an attribute cannot hold, is sent
// unmarked and read back by position.
func TestSemanticHTMLUnmarkableIDs(t *testing.T) {
	reg := newVocabRegistry(t)
	src := []model.Run{
		model.TextR("Line one"),
		{Ph: &model.PlaceholderRun{Type: "struct:break", Data: "<br/>"}},
		model.TextR("Line two"),
		{Ph: &model.PlaceholderRun{ID: `a"b`, Type: "struct:break", Data: "<br/>"}},
	}
	wire := model.RunsSemanticHTML(src, reg)
	assert.Equal(t, "Line one<br/>Line two<br/>", wire)
	runs := model.ParseRunsSemanticHTML("Ligne un<br/>Ligne deux<br/>", src, reg)
	require.Len(t, runs, 4)
	assert.Equal(t, `a"b`, runs[3].Ph.ID)
}
