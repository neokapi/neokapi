package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fw "github.com/neokapi/neokapi/memory"
)

const recycleLongSource = "Select the project you want to translate, then open its settings and choose the target languages"

// recycleMemoryFixture is a workspace memory holding an exact answer, a
// cosmetic one, and a near match that changes a word.
func recycleMemoryFixture(t *testing.T) *bmemory.PostgresStore {
	t.Helper()
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-recycle"))
	require.NoError(t, err)
	for _, e := range []struct{ id, en, nb string }{
		{"exact", "Save changes", "Lagre endringer"},
		{"cosmetic", "get started", "Kom i gang"},
		{"near", recycleLongSource, "Velg prosjektet du vil oversette"},
		// An approved answer that adds a variable the source does not have.
		{"booked", "Berth booked for {vessel}.", "Kaiplass booket for {vessel} {until}."},
		{"placeholder", "Project {{name}}", "Prosjekt {{name}}"},
	} {
		require.NoError(t, tm.Add(t.Context(), fw.Entry{
			ID:          e.id,
			HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {{Text: &model.TextRun{Text: e.en}}},
				"nb": {{Text: &model.TextRun{Text: e.nb}}},
			},
		}))
	}
	return tm
}

func recycleFixtureBlocks() []*venue.StoredBlock {
	var out []*venue.StoredBlock
	for id, text := range map[string]string{
		"exact":    "Save changes",
		"cosmetic": "Get started.",
		// One word changed in a long sentence: a 98 fuzzy match.
		"near": "Select the project you want to translate, then open its settings and choose the source languages",
		"new":  "Delete the workspace",
		// Exact source, but the answer adds {until}: never reused.
		"booked": "Berth booked for {vessel}.",
		// "Project name" has the words of "Project {{name}}" less its
		// variable: not a cosmetic edit.
		"projectname": "Project name",
	} {
		b := model.NewBlock(id, text)
		b.SourceLocale = "en"
		out = append(out, &venue.StoredBlock{Block: b})
	}
	return out
}

func filledTargets(res recycleResult) map[string]string {
	out := map[string]string{}
	for _, b := range res.filled {
		out[b.ID] = model.RunsText(localeTargetRuns(b, "nb"))
	}
	return out
}

// The recycle pass reuses an exact answer and a cosmetic one, and leaves a
// block whose words changed for the drafter however close the match.
func TestRecycleReusesExactAndCosmeticMatchesOnly(t *testing.T) {
	tm := recycleMemoryFixture(t)
	res, err := recycleBlocks(t.Context(), tm, recycleFixtureBlocks(), "en", "nb", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"exact": "Lagre endringer", "cosmetic": "Kom i gang"}, filledTargets(res))
	remainder := map[string]bool{}
	for _, b := range res.remainder {
		remainder[b.ID] = true
	}
	assert.Equal(t, map[string]bool{"near": true, "new": true, "booked": true, "projectname": true}, remainder)
}

// The server's memory answers the pass from a few batched reads; any other
// memory is asked block by block and narrowed. Both give the same fills.
func TestRecycleBatchedReadsFillAsTheStoreAnswers(t *testing.T) {
	tm := recycleMemoryFixture(t)
	batched, err := recycleBlocks(t.Context(), tm, recycleFixtureBlocks(), "en", "nb", nil, nil)
	require.NoError(t, err)
	perBlock, err := recycleBlocks(t.Context(), struct{ fw.Store }{tm}, recycleFixtureBlocks(), "en", "nb", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, filledTargets(perBlock), filledTargets(batched))
}
