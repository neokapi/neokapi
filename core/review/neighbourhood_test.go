package review

import (
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// docBlock builds one translatable block with a name, a source and an optional
// target for nb.
func docBlock(name, source, target string) *model.Block {
	b := &model.Block{ID: name, Name: name, Translatable: true}
	b.SetSourceText(source)
	if target != "" {
		b.SetEdition(model.Variant("nb"), model.Edition{Runs: []model.Run{model.TextR(target)}, Status: model.Status(model.TargetStatusTranslated)})
	}
	return b
}

// fiveBlockDoc is a document long enough for the window to sit inside it and at
// both ends.
func fiveBlockDoc() []*model.Block {
	return []*model.Block{
		docBlock("one", "First paragraph.", "Første avsnitt."),
		docBlock("two", "Second paragraph.", "Andre avsnitt."),
		docBlock("three", "Third paragraph.", "Tredje avsnitt."),
		docBlock("four", "Fourth paragraph.", "Fjerde avsnitt."),
		docBlock("five", "Fifth paragraph.", "Femte avsnitt."),
	}
}

func TestNeighbourhoodOfKeepsDocumentOrder(t *testing.T) {
	blocks := fiveBlockDoc()

	tests := []struct {
		name       string
		idx        int
		window     int
		wantKey    string
		wantBefore []string
		wantAfter  []string
		wantWindow int
	}{
		{name: "middle of the document", idx: 2, window: 2, wantKey: "three", wantBefore: []string{"one", "two"}, wantAfter: []string{"four", "five"}, wantWindow: 2},
		{name: "first block has nothing before it", idx: 0, window: 2, wantKey: "one", wantAfter: []string{"two", "three"}, wantWindow: 2},
		{name: "last block has nothing after it", idx: 4, window: 2, wantKey: "five", wantBefore: []string{"three", "four"}, wantWindow: 2},
		{name: "second block sees one neighbour before", idx: 1, window: 2, wantKey: "two", wantBefore: []string{"one"}, wantAfter: []string{"three", "four"}, wantWindow: 2},
		{name: "a window of one narrows both sides", idx: 2, window: 1, wantKey: "three", wantBefore: []string{"two"}, wantAfter: []string{"four"}, wantWindow: 1},
		{name: "an unset window falls back to the default", idx: 2, window: 0, wantKey: "three", wantBefore: []string{"one", "two"}, wantAfter: []string{"four", "five"}, wantWindow: DefaultWindow},
		{name: "a window wider than the document stops at its ends", idx: 2, window: 10, wantKey: "three", wantBefore: []string{"one", "two"}, wantAfter: []string{"four", "five"}, wantWindow: 10},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NeighbourhoodOf(blocks, tc.idx, tc.window, "nb")
			assert.Equal(t, tc.wantKey, got.Key)
			assert.Equal(t, tc.wantWindow, got.Window)
			assert.Equal(t, tc.wantBefore, neighbourKeys(got.Before))
			assert.Equal(t, tc.wantAfter, neighbourKeys(got.After))
		})
	}
}

// The reviewer gets the note that the translate request had, and not the comment
// of another reviewer in the file.
func TestNeighbourhoodOfHasTheDevelopersNote(t *testing.T) {
	blocks := fiveBlockDoc()
	blocks[1].AddNote(&model.NoteAnnotation{Text: "Verb", From: model.NoteFromDeveloper})
	blocks[1].AddNote(&model.NoteAnnotation{Text: "Sounds odd", From: "reviewer"})
	blocks[1].Properties = map[string]string{model.PropLocNote: "In the menu"}
	assert.Equal(t, "Verb\nIn the menu", NeighbourhoodOf(blocks, 1, 0, "nb").Note)
	assert.Empty(t, NeighbourhoodOf(blocks, 0, 0, "nb").Note)
}

func TestNeighbourOfCarriesRunsAndTheRung(t *testing.T) {
	block := &model.Block{ID: "credits", Name: "billing.credits", Translatable: true}
	block.SetSourceRuns([]model.Run{
		model.TextR("Your credits reset on "),
		model.PhR(model.PlaceholderRun{ID: "1", Equiv: "date", Data: "{date}"}),
		model.TextR("."),
	})
	block.SetEdition(model.Variant("nb"), model.Edition{Runs: []model.Run{
		model.TextR("Kredittene dine nullstilles "),
		model.PhR(model.PlaceholderRun{ID: "1", Equiv: "date", Data: "{date}"}),
		model.TextR("."),
	}})

	n, ok := NeighbourOf(block, "nb")
	require.True(t, ok)
	assert.Equal(t, "billing.credits", n.Key)
	require.Len(t, n.Source, 3, "the placeholder must survive into the neighbourhood")
	require.NotNil(t, n.Source[1].Ph)
	assert.Equal(t, "date", n.Source[1].Ph.Equiv)
	require.Len(t, n.Target, 3)
	require.NotNil(t, n.Target[1].Ph)
	assert.Empty(t, n.Status, "a target on no rung reports no status")

	block.SetEditionStatus(model.Variant("nb"), model.Status(model.TargetStatusEstablished))
	n, ok = NeighbourOf(block, "nb")
	require.True(t, ok)
	assert.Equal(t, "established", n.Status, "the neighbour's rung travels with it")

	untranslated, ok := NeighbourOf(docBlock("bare", "Sign in", ""), "nb")
	require.True(t, ok)
	assert.Nil(t, untranslated.Target, "nothing on the target side, rather than an empty list")
}

func TestNeighbourOfSkipsUnreadableBlocks(t *testing.T) {
	untranslatable := &model.Block{ID: "x"}
	untranslatable.SetSourceText("x")
	tests := []struct {
		name  string
		block *model.Block
	}{
		{name: "nil block", block: nil},
		{name: "untranslatable block", block: untranslatable},
		{name: "block with no source runs", block: &model.Block{ID: "y", Translatable: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := NeighbourOf(tc.block, "nb")
			assert.False(t, ok)
		})
	}
}

func TestPromptKeyPrefersTheReadersName(t *testing.T) {
	assert.Equal(t, "app.title", PromptKey(&model.Block{ID: "b1", Name: " app.title "}))
	assert.Equal(t, "u-1", PromptKey(&model.Block{ID: "b1", Key: "u-1"}), "the stable unit key when nothing is named")
	assert.Equal(t, "b1", PromptKey(&model.Block{ID: "b1"}), "the reader's id as the last resort")
	assert.Empty(t, PromptKey(nil))
}

func TestProvenanceOfGroupsTheDecision(t *testing.T) {
	block := docBlock("greeting", "Hello", "Hei")

	tests := []struct {
		name string
		unit *state.UnitState
		want Provenance
	}{
		{name: "no record leaves the group empty", unit: nil, want: Provenance{}},
		{
			name: "the decision in force travels with its identity and its rung",
			unit: &state.UnitState{
				Origin: model.Origin{Kind: "memory"},
				Status: model.TargetStatusEstablished,
				Decision: state.Decision{
					ReviewState: "approved",
					By:          "agent/claude-code",
					At:          "2026-02-01T09:00:00Z",
					Note:        "matches the approved wording",
					Reasons:     []string{"wrong_term"},
				},
			},
			want: Provenance{
				Origin:      &model.Origin{Kind: "memory"},
				ReviewState: "approved",
				Status:      "established",
				By:          "agent/claude-code",
				At:          "2026-02-01T09:00:00Z",
				Note:        "matches the approved wording",
				Reasons:     []string{"wrong_term"},
			},
		},
		{
			name: "source wording reports its authoring rung",
			unit: &state.UnitState{SourceStatus: model.SourceStatusEstablished, Decision: state.Decision{ReviewState: "approved"}},
			want: Provenance{ReviewState: "approved", Status: string(model.SourceStatusEstablished)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ProvenanceOf(block, "nb", tc.unit))
		})
	}

	t.Run("the format's own provenance wins over the record's", func(t *testing.T) {
		stamped := docBlock("greeting", "Hello", "Hei")
		nb, _ := stamped.Edition(model.Variant("nb"))
		nb.Origin = model.Origin{Kind: "ai", Engine: "claude"}
		stamped.SetEdition(model.Variant("nb"), nb)
		got := ProvenanceOf(stamped, "nb", &state.UnitState{Origin: model.Origin{Kind: "memory"}})
		require.NotNil(t, got.Origin)
		assert.Equal(t, "ai", got.Origin.Kind)
	})
}

// neighbourKeys names a neighbour list for a table comparison.
func neighbourKeys(ns []Neighbour) []string {
	if len(ns) == 0 {
		return nil
	}
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, n.Key)
	}
	return out
}

// TestNeighbourhoodOfReadsTheDocumentNotTheIDs pins what the window is measured
// on. A reader hands its blocks over in the order the file holds them, and the
// ids a format assigns need bear no relation to that order: a catalog names its
// entries, a markup format numbers them as it encounters them, and a push mints
// its own. The window follows the sequence, so a reviewer reads the paragraphs
// that sit either side of the sentence rather than the ones whose ids happen to
// neighbour it.
func TestNeighbourhoodOfReadsTheDocumentNotTheIDs(t *testing.T) {
	// Document order, with ids that sort into another: z, m, a, y, b.
	blocks := []*model.Block{
		idBlock("z", "opening", "First paragraph."),
		idBlock("m", "context", "Second paragraph."),
		idBlock("a", "claim", "Third paragraph."),
		idBlock("y", "evidence", "Fourth paragraph."),
		idBlock("b", "closing", "Fifth paragraph."),
	}
	sorted := make([]*model.Block, len(blocks))
	copy(sorted, blocks)
	slices.SortFunc(sorted, func(x, y *model.Block) int { return strings.Compare(x.ID, y.ID) })
	require.NotEqual(t, blocks, sorted, "the case needs the two orders to differ")

	got := NeighbourhoodOf(blocks, 2, 2, "nb")
	assert.Equal(t, "claim", got.Key)
	assert.Equal(t, []string{"opening", "context"}, neighbourKeys(got.Before),
		"the two the document holds before, nearest last")
	assert.Equal(t, []string{"evidence", "closing"}, neighbourKeys(got.After),
		"the two the document holds after, nearest first")

	// The ends of the DOCUMENT are the ends of the neighbourhood: by id the
	// opening block sits in the middle and the closing one second.
	opening := NeighbourhoodOf(blocks, 0, 2, "nb")
	assert.Empty(t, neighbourKeys(opening.Before))
	assert.Equal(t, []string{"context", "claim"}, neighbourKeys(opening.After))

	closing := NeighbourhoodOf(blocks, 4, 2, "nb")
	assert.Empty(t, neighbourKeys(closing.After))
	assert.Equal(t, []string{"claim", "evidence"}, neighbourKeys(closing.Before))
}

// idBlock builds a translatable block whose id and reader's name are separate,
// so a case can put the two orders at odds.
func idBlock(id, name, source string) *model.Block {
	b := &model.Block{ID: id, Name: name, Translatable: true}
	b.SetSourceText(source)
	return b
}

// The unit's own row travels as runs, as its neighbours' do, so a surface
// drawing it between them draws its placeholder too.
func TestNeighbourhoodOf_CarriesTheUnit(t *testing.T) {
	block := func(id string, runs ...model.Run) *model.Block {
		b := &model.Block{ID: id, Name: id, Translatable: true}
		b.SetSourceRuns(runs)
		return b
	}
	ph := model.Run{Ph: &model.PlaceholderRun{ID: "c1", Type: "code", Data: "{{name}}"}}
	blocks := []*model.Block{
		block("before", model.TextR("Cordoned node "), ph),
		block("unit", model.TextR("Failed to cordon node "), ph),
		block("after", model.TextR("Drained node "), ph),
	}

	n := NeighbourhoodOf(blocks, 1, 0, "nb")
	require.NotNil(t, n.Unit)
	assert.Equal(t, blocks[1].SourceRuns(), n.Unit.Source)
	require.NotNil(t, n.Unit.Source[1].Ph)
	assert.Equal(t, "{{name}}", n.Unit.Source[1].Ph.Data)
	assert.Len(t, n.Before, 1)
	assert.Len(t, n.After, 1)
}
