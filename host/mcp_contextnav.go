//go:build !js

package host

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/core/contextnav"
)

// The navigation questions over MCP (C-06). Each tool wraps the host function
// the `kapi context` verb of the same name calls, and returns the answer
// structured, so the CLI's --json, the tool and the server endpoint carry one
// document.

func init() { RegisterMCPToolFactory(registerContextNavMCPTools) }

func registerContextNavMCPTools(server *mcp.Server, a *App) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "context_neighbours",
		Description: "Walk the project's context graph one step from a node. `node` is kind:id: " +
			"block:<content key>, concept:<id> (or term:<id>), point:<profile/channel> (point: alone is the " +
			"project default), collection:<name>, document:<path>, voice:<name>, decision:<document|unit|variant> " +
			"or person:<actor>. The answer lists one shelf per kind of connection with its count and a page of " +
			"items; each item's `ref` is the node to step to next. Set `relation` and `offset` to page one shelf.",
	}, a.handleContextNeighbours)

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_similar",
		Description: "List the blocks like one block. `mode` is point (same point and kind), terms (uses the " +
			"same concepts) or wording (shares its distinctive words). A wording match is approximate: show it " +
			"to a person, and never decide anything on it alone.",
	}, a.handleContextSimilar)

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_map",
		Description: "Lay the project's content out on its points (product and channel): block counts and " +
			"health per point. Set `zoom` with `point` to lay one point out by document or by kind. A health " +
			"measure the project cannot answer is named in `unavailable` rather than reported as zero.",
	}, a.handleContextMap)
}

type contextNeighboursInput struct {
	Node     string `json:"node" jsonschema:"the node to start from, as kind:id"`
	Relation string `json:"relation,omitempty" jsonschema:"one shelf to page, e.g. used_in"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per shelf (default 10, at most 100)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"where the page of the named shelf starts"`
	Project  string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextNeighbours(ctx context.Context, _ *mcp.CallToolRequest, in contextNeighboursInput) (*mcp.CallToolResult, *contextnav.NeighboursAnswer, error) {
	ref, err := contextnav.ParseRef(in.Node)
	if err != nil {
		return nil, nil, err
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-neighbours", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{
		Node: ref, Relation: in.Relation, Limit: in.Limit, Offset: in.Offset,
	})
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

type contextSimilarInput struct {
	Block   string `json:"block" jsonschema:"the block's content key, as block:<key> or the bare key"`
	Mode    string `json:"mode" jsonschema:"point, terms or wording"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max blocks (default 10, at most 100)"`
	Project string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextSimilar(ctx context.Context, _ *mcp.CallToolRequest, in contextSimilarInput) (*mcp.CallToolResult, *contextnav.SimilarAnswer, error) {
	mode, err := contextnav.ParseSimilarMode(in.Mode)
	if err != nil {
		return nil, nil, err
	}
	key, err := blockKeyArg(in.Block)
	if err != nil {
		return nil, nil, err
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-similar", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextSimilar(ctx, cmd, contextnav.SimilarRequest{Block: key, Mode: mode, Limit: in.Limit})
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

type contextMapInput struct {
	Point   string `json:"point,omitempty" jsonschema:"the point to zoom into, written product/channel; empty is the project default"`
	Zoom    bool   `json:"zoom,omitempty" jsonschema:"lay out one point instead of the whole project"`
	By      string `json:"by,omitempty" jsonschema:"how a zoomed point is grouped: document (default) or kind"`
	Project string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextMap(ctx context.Context, _ *mcp.CallToolRequest, in contextMapInput) (*mcp.CallToolResult, *contextnav.MapSummary, error) {
	cmd, _, err := a.mcpCallCommand(ctx, "context-map", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextMap(ctx, cmd, contextnav.MapRequest{Point: in.Point, Zoom: in.Zoom, By: contextnav.MapBy(in.By)})
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

// blockKeyArg reads a block argument written as block:<key> or as the bare
// key.
func blockKeyArg(s string) (string, error) {
	if ref, err := contextnav.ParseRef(s); err == nil {
		if ref.Kind != contextnav.KindBlock {
			return "", errors.New("name a block, as block:<content key>")
		}
		return ref.ID, nil
	}
	if s == "" {
		return "", errors.New("name a block, as block:<content key>")
	}
	return s, nil
}
