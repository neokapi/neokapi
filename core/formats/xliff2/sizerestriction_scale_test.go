package xliff2_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
)

// manyUnitsDoc is one group of n units under a codepoints profile, every
// other unit carrying a size restriction. A reader that looked for the
// profile among each unit's ancestors would scan the group's n children once
// per unit.
func manyUnitsDoc(n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<xliff version="2.0" xmlns="urn:oasis:names:tc:xliff:document:2.0" xmlns:slr="urn:oasis:names:tc:xliff:sizerestriction:2.0" srcLang="en" trgLang="fr">
  <file id="f1">
    <group id="g1">
      <slr:profiles generalProfile="xliff:codepoints"/>
`)
	for i := range n {
		restriction := ""
		if i%2 == 0 {
			restriction = fmt.Sprintf(` slr:sizeRestriction="%d"`, 10+i%50)
		}
		fmt.Fprintf(&b, "      <unit id=\"u%d\"%s><segment><source>Text %d</source></segment></unit>\n", i, restriction, i)
	}
	b.WriteString("    </group>\n  </file>\n</xliff>\n")
	return b.String()
}

// readLimits reads doc and returns each unit's character limit, with the
// fastest of two reads.
func readLimits(t *testing.T, doc string, skeleton bool) (map[string]int, time.Duration) {
	t.Helper()
	var limits map[string]int
	best := time.Duration(0)
	for range 2 {
		start := time.Now()
		blocks := readUnits(t, doc, skeleton)
		elapsed := time.Since(start)
		if best == 0 || elapsed < best {
			best = elapsed
		}
		limits = make(map[string]int, len(blocks))
		for _, b := range blocks {
			limits[b.ID] = constraint.FromBlock(b).MaxChars
		}
	}
	return limits, best
}

// Reading the profile costs each unit nothing that grows with its container,
// on both reader paths, and the two paths agree on every limit.
func TestSizeRestriction_ManyUnitsInOneGroupReadInLinearTime(t *testing.T) {
	const small, large = 10_000, 50_000
	smallDoc, largeDoc := manyUnitsDoc(small), manyUnitsDoc(large)

	tree, treeLarge := readLimits(t, largeDoc, false)
	stream, streamLarge := readLimits(t, largeDoc, true)
	require.Len(t, tree, large)
	assert.Equal(t, tree, stream, "the document tree and the streaming path read the same limits")
	assert.Equal(t, 10, tree["u0"])
	assert.Equal(t, 0, tree["u1"])
	assert.Equal(t, 10+(large-2)%50, tree[fmt.Sprintf("u%d", large-2)])

	_, treeSmall := readLimits(t, smallDoc, false)
	_, streamSmall := readLimits(t, smallDoc, true)
	// Five times the units. A linear read takes about five times as long; a
	// read that scanned the group per unit takes about twenty-five times. The
	// bound sits between the two, far enough from both to hold on a loaded
	// runner.
	const bound = 12
	assert.Less(t, float64(treeLarge)/float64(treeSmall), float64(bound),
		"document tree: %v for %d units, %v for %d", treeSmall, small, treeLarge, large)
	assert.Less(t, float64(streamLarge)/float64(streamSmall), float64(bound),
		"streaming: %v for %d units, %v for %d", streamSmall, small, streamLarge, large)
}
