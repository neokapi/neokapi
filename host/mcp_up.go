//go:build !js

package host

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neokapi/neokapi/core/project"
)

// init registers the kapi-loop MCP tools on the shared `mcp` server: `up`
// (bring the project up to date) and `up_plan` (the dry-run work plan with a
// token estimate). They drive exactly the CLI's `kapi up` engine at the venue
// the recipe binds, so an agent runs the same loop a human does: a connected
// project pushes, converges on the server and pulls the results back.
func init() {
	RegisterMCPToolFactory(registerUpMCPTools)
}

// upMCPInput is the input to the `up` MCP tool.
type upMCPInput struct {
	Project     string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml, its root directory, or any path inside it (default: the project the MCP server started in)"`
	Passes      int    `json:"passes,omitempty" jsonschema:"maximum reconciliation passes (0 = loop until up to date or waiting for review; 1 = single pass); runs on this machine, so a server-connected project also needs local"`
	Jobs        int    `json:"jobs,omitempty" jsonschema:"how many languages to catch up concurrently per pass (0 = project default, else 4); runs on this machine, so a server-connected project also needs local"`
	Materialize bool   `json:"materialize,omitempty" jsonschema:"after the loop, write the target-language files for every shippable locale (overrides the materialize policy in kapi.yaml); runs on this machine, so a server-connected project also needs local"`
	NoChecks    bool   `json:"no_checks,omitempty" jsonschema:"skip the project's bound checks inside the loop (failing blocks then count as translated); runs on this machine, so a server-connected project also needs local"`
	Local       bool   `json:"local,omitempty" jsonschema:"in a server-connected project, run the loop on this machine and push the results, instead of running it on the server"`
	RecycleOnly bool   `json:"recycle_only,omitempty" jsonschema:"fill only the targets with an exact match in the content memory, in one pass, with no provider calls; runs on this machine, so a server-connected project also needs local"`
	PreReview   bool   `json:"pre_review,omitempty" jsonschema:"after the run, have the AI review tool score each translation awaiting review; a score is advisory and never approves a block; runs on this machine, so a server-connected project also needs local"`
}

// upPlanMCPInput is the input to the `up_plan` MCP tool.
type upPlanMCPInput struct {
	Project  string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml, its root directory, or any path inside it (default: the project the MCP server started in)"`
	NoChecks bool   `json:"no_checks,omitempty" jsonschema:"plan the run up makes with no_checks: a language that only fails the project's bound checks gets no pass, so the plan prices none for it"`
}

func registerUpMCPTools(server *mcp.Server, a *App) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "up",
		Description: "Bring a kapi project up to date against its ship gates: re-extract drifted sources, run the " +
			"default flow (content memory reuse then AI translate) over every target language, concurrently per language, " +
			"loop until every gated locale is shippable or waits for review, and run the project's bound checks " +
			"each pass. In a project connected to a Bowrain server the run happens there (push, converge on the " +
			"org's keys and shared content memory, pull the results); pass local to run the loop on this machine " +
			"instead. Never fails on pending target work: blocks waiting for review are reported, not thrown. Returns the " +
			"structured result (per-locale status, locales waiting for review, materialized files). For a server " +
			"run the result also includes run (id, state, passes, stage), watch (complete is false when the watch on " +
			"the run ended before the run did, and the result then contains what had landed) and unwritten (each " +
			"translation the pull could not write into its file, with file, block, language and reason; every other " +
			"translation was written). Use up_plan first to see the pending work and token estimate.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in upMCPInput) (*mcp.CallToolResult, *ConvergeOutput, error) {
		path, err := a.mcpProjectPath(ctx, in.Project)
		if err != nil {
			return nil, nil, err
		}
		// The loop runs in this project's source language. Passing it as the
		// override is what makes it stick: starting the server adopted the start
		// project's language into the field the loop's own resolution reads as
		// "named", so the loop would otherwise keep that one.
		untilGate, maxPasses := in.Passes != 1, in.Passes
		if in.RecycleOnly {
			untilGate, maxPasses = false, 1
		}
		out, err := a.callApp(path).RunUpDispatch(ctx, path, a.mcpCallSourceLocale(path), UpOptions{
			UntilGate:   untilGate,
			MaxPasses:   maxPasses,
			RecycleOnly: in.RecycleOnly,
			PreReview:   in.PreReview,
			Jobs:        in.Jobs,
			NoChecks:    in.NoChecks,
			Materialize: in.Materialize,
			Local:       in.Local,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, out, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "up_plan",
		Description: "Dry-run the catch-up work for a kapi project: per (collection, locale), the blocks " +
			"missing a target, exact-content-memory leverage, the remaining AI work, and a rough token estimate, with the " +
			"source files the project store has not read yet (drift). No provider " +
			"calls, nothing written. The pre-flight for the up tool.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in upPlanMCPInput) (*mcp.CallToolResult, *UpPlanOutput, error) {
		path, err := a.mcpProjectPath(ctx, in.Project)
		if err != nil {
			return nil, nil, err
		}
		proj, err := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true})
		if err != nil {
			return nil, nil, err
		}
		plan, err := a.callApp(path).computeProjectPlan(ctx, proj, path, planRun{noChecks: in.NoChecks})
		if err != nil {
			return nil, nil, err
		}
		return nil, &plan, nil
	})
}

// callApp is the App that one call runs the loop of the project at path on. A
// run puts its project, bindings and languages on the App, and a server answers
// several calls at once, each for a project of its own.
func (a *App) callApp(path string) *App {
	a.InitRegistries()
	return a.passApp(nil, nil, a.mcpCallSourceLocale(path), a.TargetLang)
}

// mcpProjectPath resolves the project the loop verbs run over. Both need one,
// so "no project" is refused rather than returned (ResolveMCPCallProject).
func (a *App) mcpProjectPath(ctx context.Context, explicit string) (string, error) {
	return a.RequireMCPCallProject(ctx, explicit)
}
