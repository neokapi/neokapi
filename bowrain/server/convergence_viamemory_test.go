package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestPassSplit: a locale's translated blocks are split by where each came
// from. The jobs' counts say what the pass recycled and what it sent to the
// translator; every other translated block is a target the store already
// held, and is never reported as sent to AI.
func TestPassSplit(t *testing.T) {
	cases := []struct {
		name                              string
		translated, viaMemory, viaAI      int
		wantMemory, wantAI, wantHeldDraft int
	}{
		{"memory and AI", 10, 4, 6, 4, 6, 0},
		{"all from memory", 5, 5, 0, 5, 0, 0},
		{"a pass that drafted nothing", 1248, 0, 0, 0, 0, 1248},
		{"some drafted, the rest held", 1248, 0, 12, 0, 12, 1236},
		{"memory over-reported clamps to the total", 3, 9, 2, 3, 0, 0},
		{"AI over-reported clamps to what is left", 10, 4, 20, 4, 6, 0},
		{"negative counts clamp to zero", 4, -2, -1, 0, 0, 4},
		{"nothing translated", 0, 2, 3, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := passSplit(tc.translated, tc.viaMemory, tc.viaAI)
			assert.Equal(t, tc.wantMemory, got.ViaMemory)
			assert.Equal(t, tc.wantAI, got.ViaAI)
			assert.Equal(t, tc.wantHeldDraft, got.ViaDraft)
			assert.Equal(t, max(tc.translated, 0), got.Done)
			assert.Equal(t, got.Done, got.ViaMemory+got.ViaAI+got.ViaDraft,
				"ViaMemory + ViaAI + ViaDraft must equal Done")
		})
	}
}
