package store

import (
	"slices"

	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// TablesAStreamCopies are the tables a new branch stream takes from its parent.
func TablesAStreamCopies() []string {
	var out []string
	for _, c := range branchStreamCopies {
		out = append(out, c.table)
	}
	return out
}

// TablesErasedWithAStream are the tables a deleted stream leaves nothing in.
func TablesErasedWithAStream() []string {
	return slices.Concat(storeutil.StreamScopedTables(), erasedWithAStream)
}
