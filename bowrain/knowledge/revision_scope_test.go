package knowledge

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/model"
)

// The revision a deletion records carries the project scope the concept had
// when it was deleted: its projects, or the whole workspace. A snapshot
// without a scope reports none.
func TestMergeChangeSet_DeletionRecordsTheConceptsScope(t *testing.T) {
	ctx := context.Background()
	const ws = "ws"
	for _, tc := range []struct {
		name     string
		projects string
		want     []string
	}{
		{"limited to projects", "p-b,p-a", []string{"p-a", "p-b"}},
		{"whole workspace", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tb, store := termstest.Memory(), newMemStore()
			c := concept("c1", term("widget", "en-US", model.TermApproved))
			if tc.projects != "" {
				c.Properties = map[string]string{platstore.ProjectsProperty: tc.projects}
			}
			_, err := tb.CreateConcept(ctx, c, "")
			require.NoError(t, err)
			cs := proposeDelete(t, tb, store, ws)
			_, err = NewEngine(nil, tb, store).MergeChangeSet(ctx, ws, store, cs)
			require.NoError(t, err)

			revs, err := store.ListRevisions(ctx, ws, "c1")
			require.NoError(t, err)
			require.Len(t, revs, 1)
			projects, known := revs[0].Scope()
			assert.True(t, known)
			assert.Equal(t, tc.want, projects)
		})
	}

	_, known := (&ConceptRevision{Snapshot: []byte(`{"concept_id":"c1","deleted":true}`)}).Scope()
	assert.False(t, known, "a deletion that recorded no scope reports none")
}
