package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// approveThroughReview stores one translated block and approves it through the
// review route with token, then returns the decision history the content
// memory keeps for the promoted pair.
func approveThroughReview(t *testing.T, s *Server, token string) []memory.Decision {
	t.Helper()
	ctx := t.Context()
	cs := s.ContentStore
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p-rec", Name: "Recorder", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "test-ws",
	}))
	blk := &model.Block{ID: "greeting", Translatable: true}
	blk.SetSourceText("Hello")
	blk.SetTargetText("nb", "Hei")
	require.NoError(t, cs.StoreItem(ctx, "p-rec", "main", &platstore.Item{Name: "en.json", Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p-rec", "main", "en.json", []*model.Block{blk}))
	rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p-rec", Stream: "main", ItemName: "en.json", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	sb := rows[0]

	body, err := json.Marshal(change.Set{Ops: []change.Op{
		decide(at("en.json", sb.ID, "nb"), platstore.TargetRevision(sb, "nb"), change.OutcomeEstablish)}})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPost, "/api/v1/test/projects/p-rec/streams/main/changes", token, string(body)))

	tm, err := s.wsStores.getMemory(ctx, "test")
	require.NoError(t, err)
	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the approval promoted the pair")
	return entries[0].Decisions
}

// An approval through the review route enters the memory's history recorded
// by the member reviewing, apart from the decider the decision names.
func TestReviewRecordsTheReviewingMemberOnTheDecisionHistory(t *testing.T) {
	s, token := newTestServer(t)
	history := approveThroughReview(t, s, token)
	require.Len(t, history, 1)
	assert.Equal(t, "test-user", history[0].RecordedBy, "the member reviewing")
	assert.Equal(t, "test@example.com", history[0].DecidedBy)
	assert.False(t, history[0].Imported)
}

// A pass with no member reviewing records under the decider it acts as. No
// review route lets a tool token through (refuseTool), so the pass is driven
// on the ledger the route would open.
func TestAPassWithNoReviewerRecordsTheDeciderItActsAs(t *testing.T) {
	s, _ := newTestServer(t)
	ctx := t.Context()
	cs := s.ContentStore
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p-rec", Name: "Recorder", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "test-ws",
	}))
	blk := &model.Block{ID: "greeting", Translatable: true}
	blk.SetSourceText("Hello")
	blk.SetTargetText("nb", "Hei")
	require.NoError(t, cs.StoreItem(ctx, "p-rec", "main", &platstore.Item{Name: "en.json", Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p-rec", "main", "en.json", []*model.Block{blk}))
	rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p-rec", Stream: "main", ItemName: "en.json", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	ledger := &reviewLedger{srv: s, projectID: "p-rec", stream: "main",
		decider: "ai/demo", governing: map[[2]string]*coreprofile.PlacedStamps{}}
	prev := s.unitDecisionFor(ctx, "p-rec", "main", rows[0], "nb")
	ledger.write(ctx, []venue.UnitDecision{unitDecisionFor(
		rows[0], "nb", model.TargetStatusEstablished, true, ledger.decider, "", prev)})

	tm, err := s.wsStores.getMemory(ctx, "test")
	require.NoError(t, err)
	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the approval promoted the pair")
	require.Len(t, entries[0].Decisions, 1)
	assert.Equal(t, "ai/demo", entries[0].Decisions[0].RecordedBy, "the decider the pass acts as")
	assert.False(t, entries[0].Decisions[0].Imported)
}
