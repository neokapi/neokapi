package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/venue"
)

// Proposed source approvals, the push's side.
//
// A source approval the venue does not accept from the pusher is recorded as a
// proposal (store.SourceApprovalFiler) on the push's own transaction, so the
// proposal lands with the source it approves or not at all. The push report
// counts it as sent for review. An approval a token pushed is no proposal: a
// token does not show who approved. An approval a reviewer declined at the
// same revision is refused and named, so the checkout drops its record and
// sends it no more.

// prepareProposals reads, on the push's transaction, which of the source
// approvals this push carries a reviewer already declined, and turns on
// proposals when the transaction can record them.
func (g *pushGovernor) prepareProposals(ctx context.Context, tx platstore.PushApplier, projectID, stream string, staged []stagedGroup, decisions []venue.UnitDecision) error {
	filer, ok := tx.(platstore.SourceApprovalFiler)
	if !ok || !g.judging() || g.viaToken {
		return nil
	}
	g.proposing = true
	var keys []platstore.SourceApprovalKey
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil || !claimsSourceApproval(b) {
				continue
			}
			keys = append(keys, platstore.SourceApprovalKey{
				ItemName: group.ItemName, Unit: convergence.BlockKey(b), Revision: venue.SourceRevision(b, g.source),
			})
		}
	}
	for _, d := range decisions {
		if g.isSourceDecision(d) && d.CarriesVerdict() {
			keys = append(keys, platstore.SourceApprovalKey{ItemName: d.ItemName, Unit: d.Unit, Revision: d.Basis})
		}
	}
	if len(keys) == 0 {
		return nil
	}
	declined, err := filer.DeclinedSourceApprovals(ctx, projectID, stream, keys)
	if err != nil {
		return err
	}
	g.declined = declined
	return nil
}

// fileProposals records the source approvals this push sends for review, on
// the push's transaction, after its blocks are stored.
func (g *pushGovernor) fileProposals(ctx context.Context, tx platstore.PushApplier, projectID, stream, jobID string) error {
	if !g.proposing {
		return nil
	}
	filer, ok := tx.(platstore.SourceApprovalFiler)
	if !ok {
		return nil
	}
	var proposals []platstore.SourceApprovalProposal
	for _, r := range g.refusedSources {
		if r.Reason == venue.RefusedTokenApproval || r.Reason == venue.RefusedSourceApprovalDeclined {
			continue
		}
		proposals = append(proposals, platstore.SourceApprovalProposal{
			WorkspaceID: g.workspaceID, ProjectID: projectID, Stream: stream,
			ItemName: r.ItemName, Unit: r.Unit, Revision: r.Revision,
			Proposer: r.Pusher, PushJobID: jobID, WroteSource: r.WroteSource,
		})
	}
	if len(proposals) == 0 {
		return nil
	}
	filed, err := filer.FileSourceApprovals(ctx, proposals)
	if err != nil {
		return fmt.Errorf("record the source approvals sent for review: %w", err)
	}
	g.filed = filed
	return nil
}

// proposedReport is the per-language count of approvals sent for review.
func (g *pushGovernor) proposedReport() []venue.ProposedApprovals {
	if len(g.proposed) == 0 {
		return nil
	}
	out := make([]venue.ProposedApprovals, 0, len(g.proposed))
	for locale, n := range g.proposed {
		out = append(out, venue.ProposedApprovals{Locale: locale, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Locale < out[j].Locale })
	return out
}

// emitProposals files, once the push has committed, the audit events of the
// proposals the push filed or refreshed, of the proposals its source writes
// lapsed, and the record of the governance it materialized. The server's
// source-approval summons reads the first to put a new proposal in front of
// the people who may decide it.
//
// A push whose transaction recorded these events (stageAudit) publishes the
// recorded ones instead, with the ids its outbox rows carry.
func (g *pushGovernor) emitProposals(ctx context.Context, deps *WorkerDeps, projectID, stream string, lapses *platstore.SourceApprovalLapses) {
	if deps.EventBus == nil {
		return
	}
	if g.staged != nil {
		for _, ev := range g.staged {
			deps.EventBus.Publish(ev)
		}
		logLapses(ctx, lapses.All())
		return
	}
	for _, ev := range g.proposalEvents(projectID, stream) {
		deps.EventBus.Publish(ev)
	}
	for _, ev := range g.governance {
		deps.EventBus.Publish(ev)
	}
	for _, ev := range g.retired {
		deps.EventBus.Publish(ev)
	}
	EmitSourceApprovalLapses(ctx, deps.EventBus, "sync-worker", g.actor, lapses)
}

// proposalEvents are the source.approval.proposed records of the proposals
// this push filed or refreshed: one per proposer and SourceApprovalBatch
// proposals (platev.SourceApprovalEvents), rather than one per proposal.
func (g *pushGovernor) proposalEvents(projectID, stream string) []platev.Event {
	var proposers []string
	byProposer := map[string][]platev.SourceApprovalRef{}
	pushJob := map[string]string{}
	for _, f := range g.filed {
		if _, seen := byProposer[f.Proposer]; !seen {
			proposers = append(proposers, f.Proposer)
		}
		byProposer[f.Proposer] = append(byProposer[f.Proposer], platev.SourceApprovalRef{
			ProposalID: f.ID, BlockID: f.BlockID, Item: f.ItemName, Unit: f.Unit,
			Revision: f.Revision, Proposer: f.Proposer, WroteSource: f.WroteSource, New: f.New,
		})
		pushJob[f.Proposer] = f.PushJobID
	}
	var out []platev.Event
	for _, proposer := range proposers {
		out = append(out, platev.SourceApprovalEvents(platev.Event{
			Type:      platev.EventSourceApprovalProposed,
			Source:    "sync-worker",
			ProjectID: projectID,
			Actor:     proposer,
			Data: map[string]string{
				"push_job_id": pushJob[proposer],
				"stream":      stream,
				"locale":      string(g.source),
				"via":         "push",
			},
		}, byProposer[proposer])...)
	}
	return out
}

// EmitSourceApprovalLapses files the audit events of the proposed approvals a
// committed write lapsed. actor is whoever made the write.
func EmitSourceApprovalLapses(ctx context.Context, bus platev.EventBus, source, actor string, lapses *platstore.SourceApprovalLapses) {
	EmitLapsedSourceApprovals(ctx, bus, source, actor, lapses.All())
}

// EmitLapsedSourceApprovals is EmitSourceApprovalLapses over a list, as the
// store hands one to its OnSourceApprovalsLapsed hook.
func EmitLapsedSourceApprovals(ctx context.Context, bus platev.EventBus, source, actor string, lapsed []platstore.LapsedSourceApproval) {
	if bus == nil {
		return
	}
	for _, ev := range LapsedSourceApprovalEvents(source, actor, lapsed) {
		bus.Publish(ev)
	}
	logLapses(ctx, lapsed)
}

// LapsedSourceApprovalEvents are the source.approval.lapsed records of the
// proposed approvals a write lapsed, and the source.proposal.settled records of
// the wordings it brought: one per project, stream and
// SourceApprovalBatch lapses (platev.SourceApprovalEvents), rather than one
// per lapse. actor is whoever made the write.
func LapsedSourceApprovalEvents(source, actor string, lapsed []platstore.LapsedSourceApproval) []platev.Event {
	if actor == "" {
		actor = "system"
	}
	type scope struct {
		project, stream string
		settled         bool
	}
	var scopes []scope
	byScope := map[scope][]platev.SourceApprovalRef{}
	for _, l := range lapsed {
		k := scope{l.ProjectID, l.Stream, l.Settled}
		if _, seen := byScope[k]; !seen {
			scopes = append(scopes, k)
		}
		byScope[k] = append(byScope[k], platev.SourceApprovalRef{
			ProposalID: l.ID, BlockID: l.BlockID, Item: l.ItemName, Unit: l.Unit,
			Revision: l.Revision, Current: l.Current, Proposer: l.Proposer,
		})
	}
	var out []platev.Event
	for _, k := range scopes {
		typ := platev.EventSourceApprovalLapsed
		if k.settled {
			typ = platev.EventSourceProposalSettled
		}
		out = append(out, platev.SourceApprovalEvents(platev.Event{
			Type:      typ,
			Source:    source,
			ProjectID: k.project,
			Actor:     actor,
			Data:      map[string]string{"stream": k.stream},
		}, byScope[k])...)
	}
	return out
}

func logLapses(ctx context.Context, lapsed []platstore.LapsedSourceApproval) {
	for _, l := range lapsed {
		msg := "a proposed source approval lapsed: its source changed before anyone decided it"
		if l.Settled {
			msg = "a proposed source change is settled: its wording was written before anyone decided it"
		}
		slog.InfoContext(ctx, msg,
			"project", l.ProjectID, "proposal", l.ID, "unit", l.Unit)
	}
}
