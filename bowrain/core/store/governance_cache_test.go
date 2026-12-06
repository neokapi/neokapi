package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
)

// The decode cache holds one document per stream, replaces a stream's
// document when it changes, and drops the least recently used stream past its
// bound.
func TestGovernanceCache_IsBounded(t *testing.T) {
	c := newGovernanceCache(2)
	p := &project.KapiProject{}
	c.put(streamKey{project: "a"}, "d1", p)
	c.put(streamKey{project: "a"}, "d2", p)
	assert.Equal(t, 1, c.len(), "a replaced document is not held")
	_, ok := c.get(streamKey{project: "a"}, "d1")
	assert.False(t, ok)
	_, ok = c.get(streamKey{project: "a"}, "d2")
	assert.True(t, ok)

	c.put(streamKey{project: "b"}, "d1", p)
	_, _ = c.get(streamKey{project: "a"}, "d2") // a is now the most recently used
	c.put(streamKey{project: "c"}, "d1", p)
	assert.Equal(t, 2, c.len())
	_, ok = c.get(streamKey{project: "b"}, "d1")
	assert.False(t, ok, "the least recently used stream is dropped")
	_, ok = c.get(streamKey{project: "a"}, "d2")
	assert.True(t, ok)
}

// A held document over the bound is not decoded.
func TestDecodeGovernance_RefusesAnOversizeDocument(t *testing.T) {
	_, err := DecodeGovernance(&ProjectGovernance{ProjectID: "p", Stream: "main", Digest: "big", Document: make([]byte, MaxGovernanceDocument+1)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than")
}
