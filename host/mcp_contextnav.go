//go:build !js

package host

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// The navigation questions over MCP (the context retrieval AD). Each tool wraps the host function
// the `kapi context` verb of the same name calls, and returns the answer
// structured, so the CLI's --json, the tool and the server endpoint carry one
// document.

func init() { RegisterMCPToolFactory(registerContextNavMCPTools) }

// neighboursOutputSchema declares context_neighbours' result. It is the
// answer's inferred schema, with a run of the block's content declared as an
// object: a plural or select run holds runs of its own, which inference
// cannot spell out.
var neighboursOutputSchema = sync.OnceValue(func() *jsonschema.Schema {
	s, err := jsonschema.For[contextnav.NeighboursAnswer](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[model.Run](): {Type: "object",
			Description: "one run of the content model: text, ph, pcOpen, pcClose, sub, plural or select"},
	}})
	if err != nil {
		panic(fmt.Sprintf("context_neighbours output schema: %v", err))
	}
	return s
})

func registerContextNavMCPTools(server *mcp.Server, a *App) {
	mcp.AddTool(server, &mcp.Tool{
		Name:         "context_neighbours",
		OutputSchema: neighboursOutputSchema(),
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

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_lens",
		Description: "Summarise one kind of node of the project, within the same `where` filters context_map " +
			"takes. `lens` is terms (concepts sized by the blocks that use them, shaded by the blocks that break " +
			"the term and open suggestions; group_by status), voices (voice profiles sized by the blocks each " +
			"governs, shaded by check findings, failing tone rules and suggestions), people (people, agents and " +
			"tools sized by the decisions each recorded, shaded by reviews waiting on them and their suggestions; " +
			"group_by kind) or time (a strip of days or weeks sized by operations, counted by kind). Each tile's " +
			"`ref` opens with context_neighbours. A measure the project cannot answer is named in `unavailable`.",
	}, a.handleContextLens)

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_impact",
		Description: "Say what a proposed governance change would do, without making it: which collections it " +
			"re-governs, how many approvals would go stale (their governing context would no longer match, so " +
			"the staleness gate would fail them) and an estimate of the tokens re-drafting them would take. " +
			"`kind` is move (collection, to), voice (product, voice) or term_rule (term, replacement, scope, " +
			"locale). Nothing is written. Constraint changes are not evaluable yet.",
	}, a.handleContextImpact)

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_explain",
		Description: "Explain how governance resolved for a block or a project file: for each aspect (voice, " +
			"terms, constraints, span rules), the layers checked, the binding that won and its validity window. " +
			"Name a block as block:<content key>, or set `path`. A block resolves through its file. An aspect " +
			"with status not_built names the issue that builds it.",
	}, a.handleContextExplain)

	mcp.AddTool(server, &mcp.Tool{
		Name: "context_decision",
		Description: "Show the context a decision was made in: the voice, terms and point that governed it at " +
			"its instant, reconstructed from the operation log and checked against the fingerprint the decision " +
			"recorded (`check`), beside the context now, with what changed and the context operations since. " +
			"Name the decision as decision:<document|unit|variant>, as context_neighbours lists it.",
	}, a.handleContextDecision)
}

func init() {
	DeclareMCPPathArgs("context_explain", MCPArgProjectRelative, "path")
}

type contextExplainInput struct {
	Block   string `json:"block,omitempty" jsonschema:"the block, as block:<content key> or the bare key"`
	Path    string `json:"path,omitempty" jsonschema:"a project file, relative to the project root"`
	Project string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextExplain(ctx context.Context, _ *mcp.CallToolRequest, in contextExplainInput) (*mcp.CallToolResult, *contextnav.ExplainAnswer, error) {
	req := contextnav.ExplainRequest{Path: in.Path}
	if in.Block != "" {
		key, err := blockKeyArg(in.Block)
		if err != nil {
			return nil, nil, err
		}
		req.Block = key
	}
	if req.Block == "" && req.Path == "" {
		return nil, nil, errors.New("name a block or set path")
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-explain", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextExplain(ctx, cmd, req)
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

type contextDecisionInput struct {
	Decision string `json:"decision" jsonschema:"the decision, as decision:<document|unit|variant> or the bare id"`
	Limit    int    `json:"limit,omitempty" jsonschema:"changes and operations listed (default 10, at most 100)"`
	Project  string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextDecision(ctx context.Context, _ *mcp.CallToolRequest, in contextDecisionInput) (*mcp.CallToolResult, *contextnav.DecisionContextAnswer, error) {
	id, err := DecisionArg(in.Decision)
	if err != nil {
		return nil, nil, err
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-decision", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextDecisionContext(ctx, cmd, contextnav.DecisionContextRequest{Decision: id, Limit: in.Limit})
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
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
	Point   string   `json:"point,omitempty" jsonschema:"the point to zoom into, written product/channel; empty is the project default"`
	Zoom    bool     `json:"zoom,omitempty" jsonschema:"lay out one point instead of the whole project"`
	By      string   `json:"by,omitempty" jsonschema:"how a zoomed point is grouped: document (default) or kind"`
	GroupBy string   `json:"group_by,omitempty" jsonschema:"slice the project's content by an axis instead: product, channel, a declared axis such as brand, mode or market, or collection; the answer's axes list every grouping the slice can take next, the per-document one included"`
	Where   []string `json:"where,omitempty" jsonschema:"keep the content within each filter, written axis=value; on a geo or range axis a value keeps the values inside it, so market=nordics keeps no; axis= with no value keeps the content on no value of the axis"`
	Project string   `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextMap(ctx context.Context, _ *mcp.CallToolRequest, in contextMapInput) (*mcp.CallToolResult, *contextnav.MapSummary, error) {
	cmd, _, err := a.mcpCallCommand(ctx, "context-map", in.Project)
	if err != nil {
		return nil, nil, err
	}
	req := contextnav.MapRequest{Point: in.Point, Zoom: in.Zoom, By: contextnav.MapBy(in.By), GroupBy: in.GroupBy}
	for _, w := range in.Where {
		f, ferr := contextnav.ParseAxisFilter(w)
		if ferr != nil {
			return nil, nil, ferr
		}
		req.Where = append(req.Where, f)
	}
	res, err := a.ContextMap(ctx, cmd, req)
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

type contextLensInput struct {
	Lens    string   `json:"lens" jsonschema:"terms, voices, people or time"`
	GroupBy string   `json:"group_by,omitempty" jsonschema:"terms: status; people: kind; empty lists the tiles ungrouped"`
	Where   []string `json:"where,omitempty" jsonschema:"keep the content within each filter, written axis=value, as context_map takes them"`
	Period  string   `json:"period,omitempty" jsonschema:"time: day (default) or week"`
	Periods int      `json:"periods,omitempty" jsonschema:"time: how many periods the strip holds (default 14 days or 12 weeks, at most 92)"`
	Limit   int      `json:"limit,omitempty" jsonschema:"the most tiles listed (default 60, at most 500)"`
	Project string   `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextLens(ctx context.Context, _ *mcp.CallToolRequest, in contextLensInput) (*mcp.CallToolResult, *contextnav.LensSummary, error) {
	lens, err := contextnav.ParseLens(in.Lens)
	if err != nil {
		return nil, nil, err
	}
	req := contextnav.LensRequest{Lens: lens, GroupBy: in.GroupBy, Period: in.Period, Periods: in.Periods, Limit: in.Limit}
	for _, w := range in.Where {
		f, ferr := contextnav.ParseAxisFilter(w)
		if ferr != nil {
			return nil, nil, ferr
		}
		req.Where = append(req.Where, f)
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-lens", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextLens(ctx, cmd, req)
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

type contextImpactInput struct {
	Kind        string `json:"kind" jsonschema:"move, voice or term_rule"`
	Collection  string `json:"collection,omitempty" jsonschema:"move: the collection to move"`
	To          string `json:"to,omitempty" jsonschema:"move: the point it moves to, written product/channel"`
	Product     string `json:"product,omitempty" jsonschema:"voice: the recipe product whose voice is re-bound, or defaults for defaults.voice"`
	Voice       string `json:"voice,omitempty" jsonschema:"voice: the voice to bind, by name, or pack:<name> for a starter pack"`
	Term        string `json:"term,omitempty" jsonschema:"term_rule: the term the rule is about"`
	Replacement string `json:"replacement,omitempty" jsonschema:"term_rule: the wording to use instead"`
	Scope       string `json:"scope,omitempty" jsonschema:"term_rule: the recipe product the rule holds under (default: everywhere)"`
	Locale      string `json:"locale,omitempty" jsonschema:"term_rule: the target language of the replacement (default: every target language)"`
	Project     string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml recipe, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func (a *App) handleContextImpact(ctx context.Context, _ *mcp.CallToolRequest, in contextImpactInput) (*mcp.CallToolResult, *contextnav.ImpactAnswer, error) {
	change := contextnav.Change{
		Kind: contextnav.ChangeKind(in.Kind), Collection: in.Collection, To: in.To,
		Profile: in.Product, Voice: in.Voice,
		Term: in.Term, Replacement: in.Replacement, Scope: in.Scope, Locale: in.Locale,
	}
	if err := change.Validate(); err != nil {
		return nil, nil, err
	}
	cmd, _, err := a.mcpCallCommand(ctx, "context-impact", in.Project)
	if err != nil {
		return nil, nil, err
	}
	res, err := a.ContextImpact(ctx, cmd, change)
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}
