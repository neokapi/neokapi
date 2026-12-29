package jobs

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A project check reads the texts of many files with one query, and counts what a
// check of each file finds, in the order of the file.
func TestProjectCheck_ReadsManyFilesWithOneQuery(t *testing.T) {
	f := newCheckFixture(t)
	ctx := t.Context()
	files := func(from, to int) {
		for i := from; i < to; i++ {
			name := fmt.Sprintf("docs/n%03d.md", i)
			require.NoError(t, f.cs.StoreItem(ctx, f.projectID, "main", &store.Item{Name: name, Format: "markdown", ItemType: "file"}))
			blocks := []*model.Block{
				model.NewBlock("n-1", "A plan."), model.NewBlock("n-2", "A CHEAP plan."), model.NewBlock("n-3", "A cheap plan, a cheap one."),
			}
			blocks[1].SetTargetText("fr", "Un plan cheap.")
			require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", name, blocks))
		}
	}
	reads := func() (texts int) {
		for _, statement := range pgtest.Queries(t, f.cs.DB(), func() { f.check(t, "member-a") }) {
			if strings.Contains(statement, "source_json") {
				texts++
			}
		}
		return texts
	}
	files(0, 5)
	assert.Equal(t, 1, reads())
	files(5, 95)
	assert.Equal(t, 1, reads(), "a hundred files or fewer")
	files(95, 120)
	assert.Equal(t, 2, reads())

	items, err := f.cs.ListItems(ctx, f.projectID, "main")
	require.NoError(t, err)
	tallies, err := f.cs.ListItemCheckTallies(ctx, f.projectID, "main")
	require.NoError(t, err)
	byID := map[string]store.ItemCheckTally{}
	for _, tl := range tallies {
		byID[tl.ItemID] = tl
	}
	require.Len(t, byID, len(items))
	for _, it := range items {
		var findings int
		var rules store.RuleTallies
		_, err := CheckItemSource(ctx, f.deps.CheckBinding(f.wsID), ItemCheck{WorkspaceID: f.wsID, ProjectID: f.projectID, Stream: "main", Item: it.Name},
			func(_ *venue.StoredBlock, found []ItemFinding) error {
				findings += len(found)
				for _, one := range found {
					rules.Add(FindingRuleTally(one.Family, one.Finding))
				}
				return nil
			})
		require.NoError(t, err)
		assert.Equal(t, findings, byID[it.ID].Findings, it.Name)
		assert.ElementsMatch(t, rules.Top(store.RuleTallyLimit), byID[it.ID].Rules, it.Name)
	}
}
