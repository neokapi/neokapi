package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/bowrain/testutil/meteredai"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// A flow over content that needs far more credits than the workspace has does not
// start, and the error has the number, for a rule and for the gRPC route.
func TestFlowOverTheBalanceDoesNotStart(t *testing.T) {
	const tooFew = "AI credits, and the workspace has 10,000 left"
	client, srv := setupGRPCWithServer(t)
	srv.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{AIProvider: string(meteredai.Provider)}, nil)
	ledger, err := billing.NewPgBillingStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	require.NoError(t, ledger.GrantCredits(t.Context(), "ws-1", 10_000, billing.SourcePurchased))
	srv.BillingStore, srv.BillingHooks = ledger, &billing.UsageHooks{Store: ledger}
	srv.wireFlowAIProvider()

	require.NoError(t, srv.ContentStore.CreateProject(t.Context(), &store.Project{
		ID: "p1", Name: "Flow", WorkspaceID: "ws-1", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
	}))
	blocks := make([]*model.Block, 0, 400)
	for i := range 400 {
		blocks = append(blocks, testBlock(fmt.Sprintf("b%d", i), fmt.Sprintf("Text %d %s", i, strings.Repeat("harbour ", 30)), nil))
	}
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), "p1", "main", "long.md", blocks))

	def, err := srv.flowCatalog().Get(t.Context(), "p1", "translate")
	require.NoError(t, err)
	_, err = srv.Services.Flow.RunFlow(t.Context(), service.FlowRun{
		Definition: def, ProjectID: "p1", TargetLocales: []string{"fr"}, Source: "test",
	})
	require.ErrorContains(t, err, tooFew)
	assert.True(t, lacksCredits(err))

	stream, err := client.ExecuteFlow(t.Context(), &pb.ExecuteFlowRequest{ProjectId: "p1", FlowConfig: "name: t\ntools:\n  - translate"})
	require.NoError(t, err)
	for err == nil {
		_, err = stream.Recv()
	}
	assert.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
	require.ErrorContains(t, err, tooFew)

	balance, err := ledger.CheckCredits(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.EqualValues(t, 10_000, balance)
}
