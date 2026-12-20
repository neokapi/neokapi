package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
)

// A flow an MCP caller runs writes only what the caller may write: each write
// is judged where it lands, by the policy apply_edits uses. A write the caller
// may not make is left out and counted, and the rest of the run lands.
func TestMCPRunFlow_JudgesEachWriteByTheCaller(t *testing.T) {
	env := newCallerEnv(t)
	srv := env.srv
	ctx := t.Context()
	pg := srv.ContentStore.(*bstore.PostgresStore)
	srv.FlowDefStore = bstore.NewFlowDefStore(pg.SQLDB())
	require.NoError(t, srv.FlowDefStore.Create(ctx, env.pid, &flow.FlowDefinition{
		ID:    "upcase",
		Name:  "Upper-case the source",
		Nodes: []flow.FlowNode{{ID: "c", Type: flow.NodeTool, Name: "case-transform", Config: map[string]any{"mode": "upper", "apply_source": true}}},
	}))

	blk := model.NewBlock("t1", "Hello")
	blk.Translatable = true
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "en.json", []*model.Block{blk}))

	ms, err := srv.newMCPServer()
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	t.Cleanup(hs.Close)

	runAs := func(t *testing.T, who string, args map[string]any) runFlowResult {
		t.Helper()
		client := &http.Client{Transport: bearerTransport{header: "Bearer " + env.jwts[who]}}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "flow", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: client}, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close() })
		args["project_id"] = env.pid
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "run_flow", Arguments: args})
		require.NoError(t, err)
		out := runFlowResult{failed: res.IsError}
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok && !res.IsError {
				var m struct {
					Updated int `json:"blocks_updated"`
					LeftOut int `json:"blocks_left_out"`
				}
				require.NoError(t, json.Unmarshal([]byte(tc.Text), &m))
				out.updated, out.leftOut = m.Updated, m.LeftOut
			}
		}
		return out
	}
	source := func(t *testing.T) string {
		t.Helper()
		blocks, err := srv.ContentStore.GetBlocks(context.WithoutCancel(ctx), store.BlockQuery{ProjectID: env.pid, Stream: "main", ItemName: "en.json"})
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		return blocks[0].SourceText()
	}
	target := func(t *testing.T, locale string) string {
		t.Helper()
		blocks, err := srv.ContentStore.GetBlocks(context.WithoutCancel(ctx), store.BlockQuery{ProjectID: env.pid, Stream: "main", ItemName: "en.json"})
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		return blocks[0].TargetText(model.LocaleID(locale))
	}

	t.Run("a member who may not edit the source writes none of it", func(t *testing.T) {
		out := runAs(t, "member", map[string]any{"flow_name": "upcase"})
		assert.False(t, out.failed)
		assert.Zero(t, out.updated)
		assert.Equal(t, 1, out.leftOut)
		assert.Equal(t, "Hello", source(t))
	})
	t.Run("a member limited to German writes no French", func(t *testing.T) {
		out := runAs(t, "german", map[string]any{"flow_name": "pseudo-translate", "target_locale": "fr"})
		assert.False(t, out.failed)
		assert.Equal(t, 1, out.leftOut)
		assert.Empty(t, target(t, "fr"))

		out = runAs(t, "german", map[string]any{"flow_name": "pseudo-translate", "target_locale": "de"})
		assert.False(t, out.failed)
		assert.Zero(t, out.leftOut)
		assert.NotEmpty(t, target(t, "de"))
	})
	t.Run("the owner writes the source", func(t *testing.T) {
		out := runAs(t, "owner", map[string]any{"flow_name": "upcase"})
		assert.False(t, out.failed)
		assert.Zero(t, out.leftOut)
		assert.Equal(t, "HELLO", source(t))
	})
}

type runFlowResult struct {
	failed           bool
	updated, leftOut int
}

// A tool recording provenance for a flow run on someone's behalf is held to
// what that person may write: translate in the edition's language, and the
// block's access state, as every other write is.
func TestStreamPolicy_ProvenanceOnBehalfTakesTheBlocksAccess(t *testing.T) {
	env := newCallerEnv(t)
	srv := env.srv
	ctx := t.Context()

	blk := model.NewBlock("t1", "Hello")
	blk.Translatable = true
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "en.json", []*model.Block{blk}))
	proj, err := srv.ContentStore.GetProject(ctx, env.pid)
	require.NoError(t, err)

	// A translator into German who holds nothing else.
	german := func(perm platauth.Permission, locale string) bool {
		return perm == platauth.PermTranslate && locale == "de"
	}
	policy := func() *streamPolicy {
		return &streamPolicy{
			ctx: ctx, s: srv, proj: proj, stream: "main", wsID: proj.WorkspaceID,
			sender:   changeSender{userID: "translator", name: "translator", allows: german},
			rows:     newRowLookup(srv, proj.ID, "main"),
			onBehalf: true,
		}
	}
	provenance := func(locale string) change.Op {
		return change.Op{
			Kind: change.KindProvenance,
			At:   change.Ref{Doc: "en.json", Block: "t1", Edition: model.EditionKey{Locale: model.LocaleID(locale)}},
			Body: &change.Provenance{},
		}
	}
	tool := change.Actor{Kind: change.ActorTool, Name: "pseudo-translate"}

	assert.Nil(t, policy().Permit(tool, nil, provenance("de")), "an open block in the translator's language")
	assert.NotNil(t, policy().Permit(tool, nil, provenance("fr")), "another language")

	stored, err := srv.ContentStore.(store.BlockWriteStore).ItemBlocks(ctx, env.pid, "main", "en.json", []string{"t1"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	as := srv.ContentStore.(store.BlockAccessStore)
	require.NoError(t, as.SetBlockAccess(ctx, env.pid, "main", stored[0].Block.ID, bstore.BlockAccessRestricted, ""))
	refused := policy().Permit(tool, nil, provenance("de"))
	require.NotNil(t, refused, "a restricted block the translator does not own")
	assert.Equal(t, change.CodeNotPermitted, refused.Code)
}
