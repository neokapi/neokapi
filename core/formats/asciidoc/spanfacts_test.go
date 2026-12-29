package asciidoc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
)

// Words in monospace are code; bold and italic ones record nothing.
func TestReader_RecordsMonospaceAsCode(t *testing.T) {
	blocks := readBlocks(t, "Run `make build` and then *check* the _log_.\n")
	require.Len(t, blocks, 1)
	assert.Equal(t, []string{"make build: code"}, testutil.SpanFacts(blocks[0]))
}
