package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// FlowRun is one run of a flow definition over content held in the store:
// the platform's way of running a flow, whichever surface asked for it. An
// automation rule's run_flow action and the MCP run_flow tool both build one
// of these and hand it to FlowService.RunFlow.
type FlowRun struct {
	// Definition is the resolved flow graph (see FlowCatalog.Get).
	Definition *flow.FlowDefinition
	// ProjectID scopes the blocks read and written.
	ProjectID string
	// Stream scopes the blocks read and written. Empty means main.
	Stream string
	// Items names the items to process. Empty means every item in the stream.
	Items []string
	// TargetLocales are the locales to run for, one pass each over the same
	// blocks. Empty runs a single pass with no target locale, which is what a
	// source-only tool expects and what a bilingual tool rejects at build time.
	TargetLocales []string
	// RunID is the platform run this flow belongs to (an automation run id).
	// It names the run in the AI usage the flow's model-backed steps spend,
	// and it is empty when the surface that asked has no run of its own.
	RunID string
	// Actor is the analytics identity of whoever asked: a user id, or empty
	// when the platform started the run itself.
	Actor string
	// Source names the surface the run came from ("automation", "mcp").
	Source string
	// Judge holds what the run writes to the permissions of whoever asked
	// for it on their own behalf. Nil is the server's own run, which the
	// rule or request that started it authorized.
	Judge *changes.Judge
}

// FlowRunResult reports what a run touched.
type FlowRunResult struct {
	// Items is the number of items whose blocks went through the flow.
	Items int
	// Passes is the number of (item, locale) passes executed.
	Passes int
	// Blocks is the number of blocks written back to the store.
	Blocks int
	// Denied is the number of block writes, one per block and pass, left out
	// because the run's Judge did not permit them.
	Denied int
	// Kept is the number of approved translations the run's drafts would
	// have replaced and did not: a tool's output is never a verdict.
	Kept int
}

// RunFlow runs a flow definition over a project's stored blocks and writes the
// results back, one item at a time.
//
// Each item's blocks are loaded once and streamed through the flow's tools,
// one pass per target locale, and each pass's output is stored before the
// next starts. Reading per item bounds memory by one item, and each item's
// batch draws from the admission budget every flow execution shares.
//
// The flow is gated as a CLI run gates it before any block is read: the
// definition validates, every consumed port is produced upstream or carried
// by the content store, and transformer placement holds. A failed gate, an
// unknown tool, or a tool error fails the run, and nothing is written for
// the item that failed. A run with a Judge writes only what the judge
// permits.
func (s *FlowService) RunFlow(ctx context.Context, run FlowRun) (FlowRunResult, error) {
	var res FlowRunResult
	if run.Definition == nil {
		return res, errors.New("flow definition is required")
	}
	if run.ProjectID == "" {
		return res, errors.New("project id is required")
	}
	if s.store == nil {
		return res, errors.New("content store not configured")
	}
	if s.toolReg == nil {
		return res, errors.New("tool registry not configured")
	}

	start := time.Now()
	def := run.Definition
	nodes, err := s.storeFlowToolNodes(def)
	if err != nil {
		s.trackDefinitionRun(ctx, run, 0, time.Since(start), "failed")
		return res, err
	}

	stream := run.Stream
	if stream == "" {
		stream = "main"
	}
	items := run.Items
	if len(items) == 0 {
		stored, err := s.store.ListItems(ctx, run.ProjectID, stream)
		if err != nil {
			return res, fmt.Errorf("list items: %w", err)
		}
		items = make([]string, 0, len(stored))
		for _, it := range stored {
			items = append(items, it.Name)
		}
	}
	locales := run.TargetLocales
	if len(locales) == 0 {
		locales = []string{""}
	}
	// The metering scope of this run, opened once: it scopes the AI provider
	// every step calls to the project's workspace, checks that workspace can
	// spend before the first model-backed step is built, and accumulates what
	// the run spends. Each pass is charged when it ends (runPass), and this
	// covers a pass that fails or panics, because the tokens are spent either
	// way. The context outlives the run's own cancellation.
	aiRun := s.BeginAIRun(ctx, run.ProjectID, run.RunID)
	defer aiRun.Settle(context.WithoutCancel(ctx))

	proj, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil {
		return res, fmt.Errorf("get project: %w", err)
	}

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		blocks, err := s.store.GetBlocks(ctx, store.BlockQuery{
			ProjectID: run.ProjectID,
			Stream:    stream,
			ItemName:  item,
		})
		if err != nil {
			return res, fmt.Errorf("load blocks for item %q: %w", item, err)
		}
		current := make([]*model.Block, 0, len(blocks))
		for _, sb := range blocks {
			if sb.Block != nil {
				current = append(current, sb.Block)
			}
		}
		if len(current) == 0 {
			continue
		}

		release, err := s.AcquireCapacity(ctx, storedBlocksWeight(blocks))
		if err != nil {
			s.trackDefinitionRun(ctx, run, res.Blocks, time.Since(start), "failed")
			return res, err
		}
		written, denied, kept, err := s.runItemPasses(ctx, def, nodes, aiRun, proj, stream, blocks, current, locales, run.Judge)
		release()
		res.Blocks += written
		res.Denied += denied
		res.Kept += kept
		if err != nil {
			s.trackDefinitionRun(ctx, run, res.Blocks, time.Since(start), "failed")
			return res, fmt.Errorf("item %q: %w", item, err)
		}
		res.Items++
		res.Passes += len(locales)
	}

	s.trackDefinitionRun(ctx, run, res.Blocks, time.Since(start), "completed")
	return res, nil
}

// storeFlowToolNodes applies the build-time gates a CLI run applies and
// returns the flow's tool nodes in execution order.
//
// The source binding is the content store, which carries the source and every
// persisted port, so a flow that opens on a check reads the stored targets
// rather than being rejected for consuming a port nothing upstream produced.
// A definition that pins its own source binding keeps it.
func (s *FlowService) storeFlowToolNodes(def *flow.FlowDefinition) ([]flow.FlowNode, error) {
	if err := def.Validate(); err != nil {
		return nil, err
	}
	if err := s.CheckFlow(def); err != nil {
		return nil, err
	}
	bound := *def
	if bound.Binding == nil || bound.Binding.Source == "" {
		binding := flow.FlowBinding{Source: "store"}
		if def.Binding != nil {
			binding.Sink = def.Binding.Sink
		}
		bound.Binding = &binding
	}
	if err := bound.ValidateDataFlow(s.toolReg); err != nil {
		return nil, err
	}
	if err := bound.CheckPlacement(s.toolReg); err != nil {
		return nil, err
	}
	order, err := def.TopologicalOrder()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]flow.FlowNode, len(def.Nodes))
	for _, n := range def.Nodes {
		byID[n.ID] = n
	}
	nodes := make([]flow.FlowNode, 0, len(order))
	for _, id := range order {
		if n := byID[id]; n.Type == flow.NodeTool {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		return nil, refusal.Newf("flow %q has no tool nodes", def.ID)
	}
	// Every tool must be constructible before a single block is read, so a
	// flow naming a tool this server lacks fails here rather than mid-item.
	for _, n := range nodes {
		if !s.toolReg.Has(registry.ToolID(n.Name)) {
			return nil, refusal.Newf("flow %q: unknown tool %q", def.ID, n.Name)
		}
		if err := s.checkWithholds(def, n); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

// checkWithholds refuses a flow whose redact step has neither rules nor kinds
// of names to withhold. The steps after it would read every value. The server
// has no rules of its own to give the step: a project's rules file stays on the
// machine the project is on, so a built-in flow with a redact step has none
// here.
func (s *FlowService) checkWithholds(def *flow.FlowDefinition, n flow.FlowNode) error {
	info := s.toolReg.ResolveToolInfo(registry.ToolID(n.Name), n.Config)
	if info == nil || !info.WithholdsNothing {
		return nil
	}
	if def.Source == registry.SourceBuiltIn {
		return refusal.Newf("%s has no redaction rules on the server, so it would withhold nothing, and it did not run. Run it with kapi, in a project whose kapi.yaml sets the rules", def.Name)
	}
	return refusal.Newf("the redact step of %s has no rules, so it would withhold nothing, and the flow did not run. Choose the kinds of names to withhold in the step's settings, and put a step that finds them ahead of it", cmp.Or(def.Name, def.ID))
}

// runItemPasses streams one item's blocks through the flow once per locale
// and commits each pass's output through the stream's change service, as the
// flow (changes.Producer). The tools mutate the blocks in place and pass the
// same pointers on, so one set of blocks carries every pass; each pass builds
// a fresh tool chain because a tool holds its target locale in its config. It
// returns the number of blocks the last pass that wrote anything committed,
// the number the judge left unwritten, and the number of approved
// translations the passes kept over their drafts. With an error, they are the
// numbers of the passes before the one that failed.
func (s *FlowService) runItemPasses(ctx context.Context, def *flow.FlowDefinition, nodes []flow.FlowNode, aiRun *AIRun, proj *store.Project, stream string, reads []*venue.StoredBlock, blocks []*model.Block, locales []string, judge *changes.Judge) (int, int, int, error) {
	producer := changes.NewProducer(s.store, proj, stream, s.formatReg, nil)
	producer.JudgeBy(judge)
	producer.Read(reads)
	current := blocks
	written := 0
	for _, locale := range locales {
		out, err := s.runPass(ctx, def, nodes, aiRun, current, locale)
		if err != nil {
			return written, producer.Denied(), producer.Kept(), err
		}
		if len(out) == 0 {
			continue
		}
		landed, err := producer.Commit(ctx, "flow:"+def.ID, out)
		if err != nil {
			return written, producer.Denied(), producer.Kept(), fmt.Errorf("persist flow output: %w", err)
		}
		if len(landed) > 0 {
			written = len(landed)
		}
		producer.Track(out)
		current = out
	}
	return written, producer.Denied(), producer.Kept(), nil
}

// runPass runs one item's blocks through the flow for one locale. It reserves the
// credits of the pass before the first model call, and charges what the pass used
// when it ends.
func (s *FlowService) runPass(ctx context.Context, def *flow.FlowDefinition, nodes []flow.FlowNode, aiRun *AIRun, blocks []*model.Block, locale string) ([]*model.Block, error) {
	tools, err := s.buildFlowTools(ctx, aiRun, nodes, locale)
	if err != nil {
		return nil, err
	}
	if err := aiRun.StartPart(ctx, blocks); err != nil {
		return nil, err
	}
	out, err := runBlocksThroughTools(ctx, def.ID, tools, blocks)
	aiRun.Settle(context.WithoutCancel(ctx))
	return out, err
}

// buildFlowTools constructs the tool chain for one pass. Each node's own
// config is applied first and the pass's target locale on top, the same shape
// the CLI hands a built-in flow's tools.
func (s *FlowService) buildFlowTools(ctx context.Context, aiRun *AIRun, nodes []flow.FlowNode, targetLocale string) ([]tool.Tool, error) {
	tools := make([]tool.Tool, 0, len(nodes))
	for _, n := range nodes {
		t, err := s.newTool(ctx, aiRun, registry.ToolID(n.Name), n.Config, targetLocale)
		if err != nil {
			return nil, fmt.Errorf("tool %q: %w", n.Name, err)
		}
		tools = append(tools, t)
	}
	return tools, nil
}

// NewToolForRun builds one tool by name inside a run's metering scope, with
// the AI provider that run's workspace calls already granted.
//
// Every surface that runs a tool over stored content builds it here. A tool
// named on the gRPC flow route therefore reaches the same model a run_flow
// automation does, not the placeholder provider of its registry entry, and
// spends against the same ledger. The caller opens the scope with BeginAIRun and settles it when the
// work ends.
func (s *FlowService) NewToolForRun(ctx context.Context, aiRun *AIRun, name registry.ToolID, config map[string]any, targetLocale string) (tool.Tool, error) {
	if s.toolReg == nil {
		return nil, errors.New("tool registry not configured")
	}
	return s.newTool(ctx, aiRun, name, config, targetLocale)
}

// newTool builds one tool from a node's own config plus the pass's target
// locale, with the workspace's AI provider granted to the steps that call one.
func (s *FlowService) newTool(ctx context.Context, aiRun *AIRun, name registry.ToolID, config map[string]any, targetLocale string) (tool.Tool, error) {
	if err := s.checkStep(name, config); err != nil {
		return nil, err
	}
	cfg := make(map[string]any, len(config)+2)
	maps.Copy(cfg, config)
	if targetLocale != "" {
		cfg["target_locale"] = targetLocale
	}
	if err := s.grantAIProvider(ctx, aiRun, name, cfg); err != nil {
		return nil, err
	}
	t, err := s.toolReg.NewToolWithConfig(name, cfg, targetLocale)
	// The registry reads no store, so what it says is about the flow: a tool
	// that does not exist, or a setting the tool does not take.
	return t, refusal.From(err)
}

// grantAIProvider puts the platform's provider into an AI step's config,
// metered against the run.
//
// The platform holds the credential, so a stored flow definition names no
// provider and carries no key. Without this a translate step would answer
// with the mock text of its registry entry's placeholder provider. A step
// whose resolved contract needs no credentials (a `qa` in rules mode, an
// entity-extract on the local model) is left alone.
//
// A step that names its own provider, or carries an inline key, keeps it.
// Its calls are on the workspace's own key, so they spend no credits, and the
// abuse cap still observes them.
//
// The workspace's balance is checked here, where a step is about to spend: a
// workspace with nothing to spend fails with ErrOutOfCredits before any
// token is used.
func (s *FlowService) grantAIProvider(ctx context.Context, aiRun *AIRun, name registry.ToolID, cfg map[string]any) error {
	if !toolNeedsCredentials(s.toolReg, name, cfg) {
		return nil
	}
	if stepHoldsItsOwnKey(cfg) {
		if err := aiRun.Admit(ctx, SpendOwnKey); err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
		if observe := aiRun.Observer(aiOperation(name), SpendOwnKey); observe != nil {
			cfg[aitools.ObserverKey] = observe
		}
		return nil
	}
	if s.aiProvider == nil {
		return nil
	}
	requested, _ := cfg["model"].(string)
	prov, err := s.aiProvider(ctx, aiRun.workspace(), requested)
	if err != nil {
		return fmt.Errorf("tool %q: resolve AI provider: %w", name, err)
	}
	// A platform provider that costs nothing (aiprovider.IsMetered) spends
	// nothing, so the balance is not asked.
	if prov == nil || aiprovider.IsMetered(prov.Name()) {
		if err := aiRun.Admit(ctx, SpendPlatformKey); err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
	}
	if prov != nil {
		cfg[aitools.ProviderKey] = aiRun.meterStep(prov, aiOperation(name), SpendPlatformKey, translatedLeftOut(cfg))
	}
	return nil
}

// translatedLeftOut returns the target language of a step that leaves out the blocks
// with a translation (skip_matched), and none for a step that reads every block.
func translatedLeftOut(cfg map[string]any) model.LocaleID {
	if skip, _ := cfg["skip_matched"].(bool); !skip {
		return ""
	}
	switch locale := cfg["target_locale"].(type) {
	case string:
		return model.LocaleID(locale)
	case model.LocaleID:
		return locale
	}
	return ""
}

// stepHoldsItsOwnKey reports whether a node's config points the step at a
// credential of its own, which is what the flow editor writes when somebody
// fills in a step's provider or API key.
func stepHoldsItsOwnKey(cfg map[string]any) bool {
	if provider, _ := cfg["provider"].(string); provider != "" {
		return true
	}
	key, _ := cfg["api_key"].(string)
	return key != ""
}

// toolNeedsCredentials reports whether a tool built with this config calls a
// model. The contract is resolved against the config, because a group member
// determines it: `qa` in rules mode and entity-extract on the local model both
// drop the credential requirement their group declares.
func toolNeedsCredentials(reg *registry.ToolRegistry, name registry.ToolID, cfg map[string]any) bool {
	info := reg.ResolveToolInfo(name, cfg)
	return info != nil && slices.Contains(info.Requires, schema.RequiresCredentials)
}

// workspaceFor names the workspace a project belongs to, which is what scopes
// the AI provider its content is processed with and what its AI spend is
// billed to. A project that cannot be read yields the empty workspace, and the
// resolver answers with the platform default rather than failing the run.
func (s *FlowService) workspaceFor(ctx context.Context, projectID string) string {
	if (s.aiProvider == nil && s.accountant == nil) || s.store == nil || projectID == "" {
		return ""
	}
	proj, err := s.store.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		return ""
	}
	return proj.WorkspaceID
}

// runBlocksThroughTools feeds blocks into the executor's channel pipeline and
// collects the blocks that come out the far end.
//
// The feeder runs beside the drain: a pipeline fed only after its output is
// read would stall past the channel buffer. The drain finishes before the
// wait, because a tool that failed stops reading and the stage above it can
// only finish once something empties the channel between them. The pass's
// own cancel releases the feeder once the wait returns, so a tool that fails
// before consuming every block leaves no goroutine behind.
func runBlocksThroughTools(ctx context.Context, name string, tools []tool.Tool, blocks []*model.Block) ([]*model.Block, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	f := &flow.Flow{Name: name, Tools: limitGrowth(tools, blocks)}
	exec := flow.NewExecutor(flow.WithFailFast(true))
	in, out, wait := exec.ExecuteWithChannels(ctx, f)

	go func() {
		defer close(in)
		for _, b := range blocks {
			select {
			case in <- &model.Part{Type: model.PartBlock, Resource: b}:
			case <-ctx.Done():
				return
			}
		}
	}()

	result := make([]*model.Block, 0, len(blocks))
	for p := range out {
		if p.Type != model.PartBlock {
			continue
		}
		if b, ok := p.Resource.(*model.Block); ok {
			result = append(result, b)
		}
	}
	if err := wait(); err != nil {
		return nil, err
	}
	return result, nil
}

// storedBlocksWeight estimates a batch's in-flight byte weight from its
// source text, as the gRPC flow route does. Never zero, so a batch always
// draws some budget.
func storedBlocksWeight(blocks []*venue.StoredBlock) int64 {
	var total int64
	for _, sb := range blocks {
		if sb.Block != nil {
			total += int64(len(sb.Block.SourceText()))
		}
	}
	if total <= 0 {
		total = safeio.UnknownFileWeight
	}
	return total
}

// flowInAnalytics is the flow an event reports: the id of a built-in flow, or
// "custom". Whoever makes a flow of a project chooses the words of its id.
func flowInAnalytics(id string) string {
	if IsBuiltInFlow(id) {
		return id
	}
	return "custom"
}

// trackDefinitionRun captures flow_run_completed for a store-backed run
// (fire-and-forget, nil-safe; never carries content). A run that a person
// started is an event of theirs, and any other one belongs to the project.
func (s *FlowService) trackDefinitionRun(ctx context.Context, run FlowRun, blocks int, d time.Duration, outcome string) {
	if s.tracker == nil {
		return
	}
	props := analytics.Props("", run.ProjectID)
	props["flow"] = flowInAnalytics(run.Definition.ID)
	props["duration_bucket"] = analytics.DurationBucket(d)
	props["outcome"] = outcome
	props["part_count"] = blocks
	if run.Source != "" {
		props["source"] = run.Source
	}
	if run.Actor == "" {
		s.tracker.CaptureEvent(run.ProjectID, analytics.EventFlowRunCompleted, props)
		return
	}
	track(ctx, s.tracker, run.Actor, analytics.EventFlowRunCompleted, props)
}
