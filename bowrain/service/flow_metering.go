package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ErrOutOfCredits is what a model-backed step fails with when the workspace
// has nothing left to spend. It ends the run with that reason, which the
// step log and the run's event stream carry, so a run that stopped for want
// of credits says so instead of failing somewhere in the provider.
var ErrOutOfCredits = refusal.New("the workspace is out of AI credits")

// AIAccountant accounts for the AI a platform run spends.
//
// FlowService holds no quota store and no billing hooks, the same way it holds
// no provider: the server passes both in, so a run started by an automation
// rule, by the MCP run_flow tool or by the gRPC flow route is metered by one
// implementation. A service with no accountant meters nothing, which is what a
// self-hosted instance and every unit test get.
type AIAccountant interface {
	// Admit reports whether the workspace may make model calls paid for by
	// source. It is asked once per run and source, before the first tool that
	// spends that way is built, and an error ends the run with that reason.
	Admit(ctx context.Context, workspaceID string, source SpendSource) error

	// Record accounts for what a part of a run spent: a usage row per operation
	// and model, and one credit deduction for the platform-keyed part of it.
	Record(ctx context.Context, spend AISpend)
}

// AIReserver is the optional capability of an AIAccountant that reserves credits
// before a part of a run spends them.
type AIReserver interface {
	// Reserve reserves the credits for tokens on the platform's key. holder is the
	// run. The error is a refusal that says why the part cannot start.
	Reserve(ctx context.Context, workspaceID, holder string, tokens int) (AIReservation, error)
}

// AIReservation is the credits that one part of a run has reserved.
type AIReservation struct {
	// MayUse is how many tokens the part may use before its next call is refused.
	// Zero is no limit.
	MayUse int
	// Release ends the reservation, after the part is recorded. It can be nil.
	Release func(ctx context.Context)
}

// SpendSource says whose key paid for a model call.
//
// Credits are deducted only for the platform's key; a workspace's own key
// burns none. Both are recorded against the ai_usage abuse cap, whose whole
// contract is that it sees every call.
type SpendSource string

const (
	// SpendPlatformKey is a call on the platform's own credential.
	SpendPlatformKey SpendSource = "platform"
	// SpendOwnKey is a call on a credential the workspace supplied, through a
	// step that names its own provider or carries its own key.
	SpendOwnKey SpendSource = "own"
)

// AISpend is what one run spent on the platform's AI key.
type AISpend struct {
	// WorkspaceID is the workspace the project belongs to, which is what the
	// usage row and the credit deduction are written against.
	WorkspaceID string
	// ProjectID scopes the usage row.
	ProjectID string
	// RunID names the platform run the spend belongs to (an automation run id),
	// empty when the surface that started the run has none of its own.
	RunID string
	// ReferenceID is unique per run, so two runs of the same flow over the same
	// project settle as two meter events rather than collapsing into one.
	ReferenceID string
	// ByOperation splits the spend by the operation that made it, the model
	// that served it and whose key paid, ordered by operation then model.
	ByOperation []OperationSpend
	// Total is the sum over ByOperation, which is what the abuse cap sees.
	Total aiprovider.TokenUsage
	// Billable is the part of Total paid for with the platform's key, which is
	// what credits are deducted for.
	Billable aiprovider.TokenUsage
}

// OperationSpend is one operation's tokens on one model, under one key.
type OperationSpend struct {
	Operation string
	Model     string
	Source    SpendSource
	Usage     aiprovider.TokenUsage
}

// operationModel keys the per-run accumulator.
type operationModel struct {
	operation string
	model     string
	source    SpendSource
}

// AIRun is the metering scope of one run over a project's content: every
// model-backed tool built inside it reports what it spends here. A run works in
// parts, such as one file in one language. StartPart reserves the credits of a part,
// and Settle records and deducts what it spent, once.
//
// Accumulating over a part keeps it to one credit deduction and one Stripe meter
// event. Deducting per model call would emit one event per call, which is what
// the meter charges for and what makes a run's cost unreadable.
type AIRun struct {
	accountant  AIAccountant
	workspaceID string
	projectID   string
	runID       string
	referenceID string

	mu       sync.Mutex
	admitted map[SpendSource]error
	spend    map[operationModel]aiprovider.TokenUsage
	// tokens is all that the run has spent, settled or not.
	tokens int
	// paidSteps are the steps on the platform's key that were built for the part that
	// comes next: for each, the language whose finished translations it leaves out, or
	// none when it reads every block. part is what the running one has reserved, and
	// partTokens is what it has spent on that key.
	paidSteps  []model.LocaleID
	part       AIReservation
	partTokens int
	// settled is how many parts were recorded.
	settled int
}

// BeginAIRun opens the metering scope of one run over a project's content.
//
// runID is the platform run the flow belongs to (an automation run), empty
// when the surface has none. The result is never nil, so a caller settles
// unconditionally; a service with no accountant yields a scope that admits
// everything and records nothing.
func (s *FlowService) BeginAIRun(ctx context.Context, projectID, runID string) *AIRun {
	return NewAIRun(s.accountant, s.workspaceFor(ctx, projectID), projectID, runID)
}

// NewAIRun opens a metering scope for a caller that holds its own accountant
// and already knows the workspace, which is what a worker driving one job has.
// The result is never nil, and a nil accountant yields a scope that admits
// everything and records nothing.
func NewAIRun(accountant AIAccountant, workspaceID, projectID, runID string) *AIRun {
	return &AIRun{
		accountant:  accountant,
		workspaceID: workspaceID,
		projectID:   projectID,
		runID:       runID,
		referenceID: flowSpendReference(projectID, runID),
	}
}

// workspace names the workspace the run's AI is scoped and billed to.
func (r *AIRun) workspace() string {
	if r == nil {
		return ""
	}
	return r.workspaceID
}

// StartPart reserves the credits of the next part of the run, in which each step on
// the platform's key that was built since the last part reads blocks. The error says
// why the part cannot start. End the part with Settle.
func (r *AIRun) StartPart(ctx context.Context, blocks []*model.Block) error {
	if r == nil || r.workspaceID == "" {
		return nil
	}
	reserver, ok := r.accountant.(AIReserver)
	if !ok {
		return nil
	}
	r.mu.Lock()
	tokens := 0
	for _, translated := range r.paidSteps {
		tokens += stepTokens(blocks, translated)
	}
	r.mu.Unlock()
	if tokens == 0 {
		return nil
	}
	part, err := reserver.Reserve(ctx, r.workspaceID, r.referenceID, tokens)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.part, r.partTokens = part, 0
	return nil
}

// stepTokens estimates the tokens that a model-backed step uses for blocks, without
// those that have a translation in the language translated, when it is set. The text
// is read and written, at four characters for a token, and counts twice, because a
// language can need more tokens than the source. A request has instructions of about
// 1,500 tokens, which a batch of blocks shares.
func stepTokens(blocks []*model.Block, translated model.LocaleID) int {
	tokens := 1_500
	for _, b := range blocks {
		if b != nil && (translated == "" || !b.HasTarget(translated)) {
			tokens += 100 + utf8.RuneCountInString(b.SourceText())
		}
	}
	return tokens
}

// mayCall returns ErrOutOfCredits when the running part has used all that it may on
// the platform's key.
func (r *AIRun) mayCall(source SpendSource) error {
	if r == nil || source != SpendPlatformKey {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.part.MayUse > 0 && r.partTokens >= r.part.MayUse {
		return ErrOutOfCredits
	}
	return nil
}

// Admit asks the accountant once per run and source whether the workspace may
// spend that way. A flow with twenty model-backed steps checks it once, and
// StartPart checks the balance again for each part.
func (r *AIRun) Admit(ctx context.Context, source SpendSource) error {
	if r == nil || r.accountant == nil || r.workspaceID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err, asked := r.admitted[source]; asked {
		return err
	}
	err := r.accountant.Admit(ctx, r.workspaceID, source)
	if r.admitted == nil {
		r.admitted = make(map[SpendSource]error, 2)
	}
	r.admitted[source] = err
	return err
}

// Meter wraps a provider so every call it serves lands in this run's
// accumulator under the operation the tool performs and the key that paid. A
// provider that costs nothing (aiprovider.IsMetered) is returned as it is: its
// calls are neither recorded against the quota nor deducted.
func (r *AIRun) Meter(inner aiprovider.LLMProvider, operation string, source SpendSource) aiprovider.LLMProvider {
	return r.meterStep(inner, operation, source, "")
}

// meterStep is Meter for a step that leaves out the blocks with a translation in the
// language translated, when it is set.
func (r *AIRun) meterStep(inner aiprovider.LLMProvider, operation string, source SpendSource, translated model.LocaleID) aiprovider.LLMProvider {
	if r == nil || r.accountant == nil || inner == nil || !aiprovider.IsMetered(inner.Name()) {
		return inner
	}
	if source == SpendPlatformKey {
		r.mu.Lock()
		r.paidSteps = append(r.paidSteps, translated)
		r.mu.Unlock()
	}
	return meteredProvider(inner, r, operation, source)
}

// Observer is what a tool that builds its own provider is given, so the call it
// makes on a key the platform never held is still counted. Nil when this run
// meters nothing.
func (r *AIRun) Observer(operation string, source SpendSource) aitools.ProviderObserver {
	if r == nil || r.accountant == nil {
		return nil
	}
	return func(inner aiprovider.LLMProvider) aiprovider.LLMProvider {
		return r.Meter(inner, operation, source)
	}
}

// add folds one call's usage into the run's accumulator.
func (r *AIRun) add(operation, model string, source SpendSource, usage aiprovider.TokenUsage) {
	if r == nil || usage.TotalTokens() <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.spend == nil {
		r.spend = make(map[operationModel]aiprovider.TokenUsage, 4)
	}
	k := operationModel{operation: operation, model: model, source: source}
	r.spend[k] = r.spend[k].Add(usage)
	r.tokens += usage.TotalTokens()
	if source == SpendPlatformKey {
		r.partTokens += usage.TotalTokens()
	}
}

// SpentTokens is the number of tokens the run has spent. A run that meters
// nothing reports zero.
func (r *AIRun) SpentTokens() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tokens
}

// Settle ends a part of the run. It records what the run spent since it was last
// settled, deducts it once, and releases what StartPart reserved.
//
// Safe on a run that spent nothing and on a run that failed: the tokens a
// failed run burned before it stopped are spent either way, so a step that
// errored halfway is still accounted for. Pass a context that outlives the
// run's own cancellation.
func (r *AIRun) Settle(ctx context.Context) { r.SettleAs(ctx, "") }

// SettleAs is Settle with a reference of the caller's: a part that runs twice under
// the same reference is charged once. Without one, each part gets its own.
func (r *AIRun) SettleAs(ctx context.Context, referenceID string) {
	if r == nil || r.accountant == nil {
		return
	}
	if spend, ok := r.settlement(); ok {
		spend.ReferenceID = cmp.Or(referenceID, spend.ReferenceID)
		r.accountant.Record(ctx, spend)
	}
	r.mu.Lock()
	release := r.part.Release
	r.part, r.paidSteps = AIReservation{}, nil
	r.mu.Unlock()
	if release != nil {
		release(ctx)
	}
}

// settlement folds the accumulator into an AISpend and clears it, so a scope
// settled twice reports its spend once. It reports false when nothing was
// spent.
func (r *AIRun) settlement() (AISpend, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.spend) == 0 {
		return AISpend{}, false
	}
	spend := AISpend{
		WorkspaceID: r.workspaceID,
		ProjectID:   r.projectID,
		RunID:       r.runID,
		ReferenceID: r.referenceID,
		ByOperation: make([]OperationSpend, 0, len(r.spend)),
	}
	for k, usage := range r.spend {
		spend.ByOperation = append(spend.ByOperation, OperationSpend{
			Operation: k.operation,
			Model:     k.model,
			Source:    k.source,
			Usage:     usage,
		})
		spend.Total = spend.Total.Add(usage)
		if k.source == SpendPlatformKey {
			spend.Billable = spend.Billable.Add(usage)
		}
	}
	if r.settled++; r.settled > 1 {
		spend.ReferenceID = fmt.Sprintf("%s:%d", r.referenceID, r.settled)
	}
	// A map iterates in random order and these rows are asserted on and read
	// by a human, so they are ordered before they leave.
	slices.SortFunc(spend.ByOperation, func(a, b OperationSpend) int {
		if c := strings.Compare(a.Operation, b.Operation); c != 0 {
			return c
		}
		if c := strings.Compare(a.Model, b.Model); c != 0 {
			return c
		}
		return strings.Compare(string(a.Source), string(b.Source))
	})
	clear(r.spend)
	return spend, true
}

// flowSpendReference is the billing reference a run settles under: unique per
// run so two runs never collapse into one meter event, and carrying the run it
// belongs to so a deduction can be traced back to the work.
func flowSpendReference(projectID, runID string) string {
	parts := make([]string, 0, 3)
	if projectID != "" {
		parts = append(parts, projectID)
	}
	if runID != "" {
		parts = append(parts, runID)
	}
	return strings.Join(append(parts, id.New()), ":")
}

// aiOperation names the usage operation a tool's model calls are recorded
// under.
//
// These values are persisted and read back by the usage dashboard, so they are
// a rename boundary: "translate" and "qa_check" are the names the editor and
// the worker have always written, and every other tool is recorded under its
// tool id with hyphens as underscores.
func aiOperation(name registry.ToolID) string {
	if name == "qa" {
		return "qa_check"
	}
	return strings.ReplaceAll(string(name), "-", "_")
}
