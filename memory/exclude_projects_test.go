package memory_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/memory"
)

// Entries of an excluded project are left out of a filtered search and its
// total, on every framework store; an entry of no project is kept.
func TestSearchFilter_ExcludeProjects(t *testing.T) {
	sqlite, err := memory.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlite.Close() })
	for name, tm := range map[string]memory.Store{"sqlite": sqlite, "inmemory": memory.NewInMemoryStore()} {
		t.Run(name, func(t *testing.T) {
			for _, e := range []struct{ id, project string }{{"e-a", "p-a"}, {"e-b", "p-b"}, {"e-none", ""}} {
				entry := trilingual(e.id, "Hello "+e.id, "Bonjour", "Hallo")
				entry.ProjectID = e.project
				require.NoError(t, tm.Add(t.Context(), entry))
			}
			entries, total, err := tm.SearchEntriesFiltered(t.Context(), memory.SearchParams{
				Filter: memory.SearchFilter{ExcludeProjectIDs: []string{"p-b"}}, Limit: 10,
			})
			require.NoError(t, err)
			assert.Equal(t, 2, total)
			var ids []string
			for _, e := range entries {
				ids = append(ids, e.ID)
			}
			assert.ElementsMatch(t, []string{"e-a", "e-none"}, ids)
		})
	}
}
