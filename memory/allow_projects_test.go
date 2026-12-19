package memory_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/memory"
)

// A filtered search with an allow list keeps the entries of no project and of
// the listed projects, on every framework store; an empty list keeps only the
// entries of no project, and no list keeps every entry.
func TestSearchFilter_AllowProjects(t *testing.T) {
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
			for _, tc := range []struct {
				allow *memory.ProjectAllowList
				want  []string
			}{
				{nil, []string{"e-a", "e-b", "e-none"}},
				{&memory.ProjectAllowList{IDs: []string{"p-a"}}, []string{"e-a", "e-none"}},
				{&memory.ProjectAllowList{}, []string{"e-none"}},
			} {
				entries, total, err := tm.SearchEntriesFiltered(t.Context(), memory.SearchParams{
					Filter: memory.SearchFilter{AllowProjects: tc.allow}, Limit: 10,
				})
				require.NoError(t, err)
				assert.Equal(t, len(tc.want), total)
				var ids []string
				for _, e := range entries {
					ids = append(ids, e.ID)
				}
				assert.ElementsMatch(t, tc.want, ids)
			}
		})
	}
}
