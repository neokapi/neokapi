package state_test

import (
	"fmt"
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// The work of filing decisions grows with their number and not with its square, also
// where a tenth of the texts are equal and the checkout noted them. Four times the
// texts take about four times the allocations.
func TestDecidingManyTexts(t *testing.T) {
	cost := func(n int) map[string]float64 {
		ctx, shared := t.Context(), newSharedProject(t)
		here, there := shared.checkout("here"), shared.checkout("there")
		blocks := make([]*model.Block, n)
		for i := range blocks {
			if blocks[i] = texts(fmt.Sprint("Text ", i), fmt.Sprint("Tekst ", i)); i%10 == 0 {
				blocks[i] = texts("Open", "Åpen")
			}
		}
		doc, below := document(blocks...), document(slices.Insert(slices.Clone(blocks), 0, texts("Welcome", "Velkommen"))...)
		all := func(doc state.Document, from int, verdict string, day int) []state.UnitState {
			units := make([]state.UnitState, n)
			for i := range units {
				units[i] = at(decided(doc, i+from, verdict), verdict, fmt.Sprintf("2026-03-%02dT10:00:00Z", day))
			}
			return units
		}
		out := map[string]float64{}
		measured := func(what string, do func()) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			do()
			runtime.ReadMemStats(&after)
			out[what] = float64(after.Mallocs - before.Mallocs)
		}
		note(t, here, doc, doc)
		measured("decide", func() { require.NoError(t, here.PutAll(ctx, all(doc, 0, "approved", 1))) })
		note(t, there, doc, doc)
		require.NoError(t, there.PutAll(ctx, all(doc, 0, "approved", 1)))
		measured("decide again", func() { require.NoError(t, here.PutAll(ctx, all(doc, 0, "rejected", 2))) })
		moved := note(t, here, doc, below)
		measured("file under other names", func() { refiled(t, here, moved) })
		note(t, here, below, below)
		require.NoError(t, state.WriteCommitted(shared.committed("there"), all(below, 1, "rejected", 3)))
		measured("read another record", func() { require.NoError(t, there.Import(ctx)) })
		assert.Equal(t, "rejected", verdicts(t, there, below)[n/2])
		return out
	}
	few, many := cost(500), cost(2000)
	for what, allocations := range few {
		t.Logf("%s: %.0f allocations for 500 texts, %.0f for 2,000", what, allocations, many[what])
		assert.Less(t, many[what], 5*allocations, what)
	}
}
