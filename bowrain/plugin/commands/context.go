package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/host/venue/transfer"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Why a project exchanges no context with its server.
const (
	noWorkspaceContext = "the project is in no workspace on the server, and a project's context is shared through its workspace. Claim it with `kapi auth claim` once you are signed in"
	noServerContext    = "this server does not keep a project's context; update the server to share it"
)

// readProjectContext reads the context the project's other members shared
// through the server and applies it to this machine's stores. Skipped is set,
// with no error, for a project in no workspace and for a server that keeps no
// context. On any other failure nothing changed here, and the error comes
// back beside the report that names it in NotRead.
func readProjectContext(ctx context.Context, proj *bproject.Project) (*connector.ContextExchange, error) {
	report := &connector.ContextExchange{}
	client, err := knowledgeClient(proj)
	if err != nil {
		report.NotRead = contextReason(err)
		return report, err
	}
	if client == nil {
		report.Skipped = noWorkspaceContext
		return report, nil
	}
	before, err := logPosition(ctx)
	if err != nil {
		report.NotRead = contextReason(err)
		return report, err
	}
	pulled, err := app.PullProjectContext(ctx, proj.Layout.RecipePath)
	switch {
	case keepsNoContext(err):
		report.Skipped = noServerContext
		return report, nil
	case err != nil:
		report.NotRead = contextReason(err)
		return report, err
	}
	report.Read = pulled.Merged
	if pulled.Merged > 0 {
		if report.Conflicts, err = contextConflicts(ctx, proj, before); err != nil {
			report.NotRead = contextReason(err)
			return report, err
		}
	}
	return report, nil
}

// readContextToSend is readProjectContext before a push or a run: what is
// sent rests on the context the server holds, so a context that cannot be
// read stops the command before it sends anything.
func readContextToSend(ctx context.Context, proj *bproject.Project) (*connector.ContextExchange, error) {
	report, err := readProjectContext(ctx, proj)
	if err != nil {
		return nil, &ContextReadError{Err: err}
	}
	return report, nil
}

// joinExchanges is the one report of a run that exchanged context twice: at
// its opening push and at its closing pull.
func joinExchanges(opening, closing *connector.ContextExchange) *connector.ContextExchange {
	if opening == nil || closing == nil {
		return cmp.Or(closing, opening)
	}
	out := *closing
	out.Read += opening.Read
	out.Sent += opening.Sent
	out.Conflicts = slices.Concat(opening.Conflicts, closing.Conflicts)
	out.LeftToReview = slices.Concat(opening.LeftToReview, closing.LeftToReview)
	out.OutsideRegion = slices.Concat(opening.OutsideRegion, closing.OutsideRegion)
	return &out
}

// planPush reads the project's context and then plans the terminology part of
// a push over it, so the plan holds this checkout's edits and no edit of
// another member.
func planPush(ctx context.Context, proj *bproject.Project) (*apiclient.TermsEdits, *bproject.TermsProposal, *connector.ContextExchange, error) {
	report, err := readContextToSend(ctx, proj)
	if err != nil {
		return nil, nil, nil, err
	}
	edits, proposal, err := conceptEdits(ctx, proj)
	if err != nil {
		return nil, nil, nil, withConflicts(fmt.Errorf("terminology: %w", err), report)
	}
	return edits, proposal, report, nil
}

// countSent adds to report the operations a push's transaction stored, the
// answers of theirs it left to a reviewer, and the terms either part put
// outside the pusher's region. A push the server has not confirmed applying
// adds none.
func countSent(report *connector.ContextExchange, pr *transfer.PushResult) {
	if report == nil || pr.PartsPending {
		return
	}
	if pr.Ledger != nil {
		report.Sent += pr.Ledger.Operations
		report.LeftToReview = append(report.LeftToReview, pr.Ledger.LeftToReview...)
		report.OutsideRegion = append(report.OutsideRegion, pr.Ledger.OutsideRegion...)
	}
	if pr.Terms != nil {
		report.OutsideRegion = append(report.OutsideRegion, pr.Terms.OutsideRegion...)
	}
}

// withConflicts adds the conflicts of exchange to err, for a command that
// fails after it read the context. The read that brought another member's
// change here is the only one that reports it, so the failure states it.
func withConflicts(err error, exchange *connector.ContextExchange) error {
	if err == nil || exchange == nil || len(exchange.Conflicts) == 0 {
		return err
	}
	var b strings.Builder
	connector.WriteContext(&b, &connector.ContextExchange{Conflicts: exchange.Conflicts})
	return fmt.Errorf("%w\n%s", err, strings.TrimSuffix(b.String(), "\n"))
}

// ContextReadError stops a push whose project context could not be read.
type ContextReadError struct{ Err error }

func (e *ContextReadError) Error() string {
	return "nothing was sent, because the project's context could not be read from the server first: " + contextReason(e.Err)
}

func (e *ContextReadError) Unwrap() error { return e.Err }

// contextReason is why the context could not be read or sent, as a report
// beside the content states it. The advice a context sync adds after the first
// line is left out, because the next pull, push or up exchanges the context
// again, except for a log kept under another project's key: no later exchange
// reads it, so the id: to set is kept.
func contextReason(err error) string {
	line, advice, _ := strings.Cut(err.Error(), "\n")
	if _, foreign := errors.AsType[*workspace.ForeignProjectError](err); foreign && advice != "" {
		return line + ". " + strings.TrimSpace(advice)
	}
	// The same sentinel covers a server that is down and a sign-in it did not
	// accept, so the cause after it is what is reported.
	return strings.TrimPrefix(line, workspace.ErrRemoteUnreachable.Error()+": ")
}

// keepsNoContext reports an answer from a server without the context routes:
// a 404 that carries none of the codes those routes answer with.
func keepsNoContext(err error) bool {
	refused, ok := errors.AsType[*apiclient.ContextObjectError](err)
	return ok && refused.StatusCode == http.StatusNotFound && refused.Code == ""
}

// refreshRulesFiles rewrites the project's rules files from the context just
// read and names each file it changed in report. A context that was not read
// leaves them as they are.
func refreshRulesFiles(ctx context.Context, proj *bproject.Project, report *connector.ContextExchange) {
	if report == nil || report.Skipped != "" || report.NotRead != "" {
		return
	}
	files, err := app.RefreshRulesFiles(ctx, proj.Layout.RecipePath)
	if err != nil {
		report.RulesFilesError = err.Error()
	}
	for _, f := range files.Changed() {
		report.RulesFiles = append(report.RulesFiles, connector.RulesFileChange{Path: f.Path, Action: string(f.Action)})
	}
}

// sendProjectContext sends the context this machine recorded and the server
// does not hold, in report. A failed send is reported and is not an error:
// the operations stay here and the next push sends them.
func sendProjectContext(ctx context.Context, proj *bproject.Project, report *connector.ContextExchange) {
	if report.Skipped != "" {
		return
	}
	pushed, err := app.PushProjectContext(ctx, proj.Layout.RecipePath)
	if err != nil {
		report.SendError = contextReason(err)
		return
	}
	report.Sent += pushed.Pushed
	report.LeftToReview = append(report.LeftToReview, pushed.LeftToReview...)
	report.OutsideRegion = append(report.OutsideRegion, pushed.OutsideRegion...)
}

// ProjectPull is what PullProject did.
type ProjectPull struct {
	*transfer.PullResult
	// Context is the context exchange, nil when the pull made none: a dry
	// run, or a pull of a release tag or a published bundle.
	Context *connector.ContextExchange
	// Concepts is the terminology snapshot, nil when none was taken.
	Concepts *PullConceptsResult
	// ConceptsError is why the terminology could not be read. The
	// translations were pulled.
	ConceptsError error
}

// PullProject is the one pull of a project, whichever route it arrives by:
// `kapi pull`, the daemon that serves it, the MCP tool, an automation, and
// the end of a server run. It reads the project's context, pulls the
// translations through conn, reads the workspace's terminology when the
// server answered, and then refreshes the rules files. Context that cannot
// be read never fails the pull. The caller owns conn and runs the recipe's
// automations.
func PullProject(ctx context.Context, proj *bproject.Project, conn *source.Connector, opts connector.PullOptions) (*ProjectPull, error) {
	out := &ProjectPull{}
	if !opts.DryRun && opts.At == "" && opts.Bundle == "" {
		out.Context, _ = readProjectContext(ctx, proj)
	}
	var err error
	if out.PullResult, err = transfer.PullWith(ctx, conn, opts); err != nil {
		return nil, withConflicts(err, out.Context)
	}
	// With the venue's context read, a recipe that holds the venue's
	// governance agrees with it, so an edit made after this pull is sent as
	// a governance write over that head.
	if c := out.Context; c != nil && c.NotRead == "" && c.Skipped == "" {
		if err := transfer.AgreeGovernanceAfterPull(ctx, app, proj, conn); err != nil {
			return nil, err
		}
	}
	// A pull that could not reach the server reads nothing more from it: the
	// terminology waits for the next pull that reaches it.
	if out.Level == connector.LevelLive {
		out.Concepts, out.ConceptsError = pullConceptsInto(ctx, proj, conn, opts.DryRun)
		withoutKept(out.Context, out.Concepts)
	}
	refreshRulesFiles(ctx, proj, out.Context)
	return out, nil
}

// pullConceptsInto reads the workspace's terminology into the project's terms
// and hands the new baseline to conn, whose Close saves it.
func pullConceptsInto(ctx context.Context, proj *bproject.Project, conn *source.Connector, dryRun bool) (*PullConceptsResult, error) {
	res, baseline, err := conceptPull(ctx, proj, dryRun)
	if err != nil {
		return nil, err
	}
	if baseline != nil {
		conn.SetConceptBaseline(baseline)
	}
	if res != nil {
		conn.ObserveTermsRef(res.TermsRef)
	}
	return res, nil
}

// withoutKept takes out of the exchange's conflicts each concept where the pull
// of the terminology kept what both changed: they changed different parts.
func withoutKept(exchange *connector.ContextExchange, res *PullConceptsResult) {
	if exchange == nil || res == nil {
		return
	}
	exchange.Conflicts = slices.DeleteFunc(exchange.Conflicts, func(x connector.ContextConflict) bool { return res.Kept[x.ConceptID] })
}

// logPosition is the workspace log's local position now (workspace.Op.Seq).
func logPosition(ctx context.Context) (int64, error) {
	ws, err := app.Workspace(ctx)
	if err != nil {
		return 0, err
	}
	return ws.Head(ctx)
}

// baselineWithArrivals is baseline with every terms write from another member
// that the log received since the snapshot was taken. A push compares the
// local terms with it, so it sends what this checkout changed and not what
// another member did. Nil stays nil.
func baselineWithArrivals(ctx context.Context, proj *bproject.Project, baseline *bproject.ConceptBaseline) (*bproject.ConceptBaseline, error) {
	if baseline == nil {
		return nil, nil
	}
	w, err := app.Projector(ctx, proj.Root)
	if err != nil {
		return nil, err
	}
	if !w.Logged() {
		return baseline, nil
	}
	ws, err := app.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	after, copied := baseline.LogPosition, baseline.CopiedPosition
	if head, err := ws.Head(ctx); err != nil {
		return nil, err
	} else if head < after {
		// The positions are of a log this workspace no longer holds.
		after, copied = 0, 0
	}
	pulled, err := ws.PulledOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	arrived, err := projector.TermsArrived(ctx, ws, w.Key(), after, copied, pulled)
	if err != nil {
		return nil, err
	}
	out := &bproject.ConceptBaseline{
		Concepts:    maps.Clone(baseline.Concepts),
		Relations:   maps.Clone(baseline.Relations),
		LogPosition: baseline.LogPosition, CopiedPosition: baseline.CopiedPosition,
	}
	if out.Concepts == nil {
		out.Concepts = map[string]bproject.BaselineConcept{}
	}
	if out.Relations == nil {
		out.Relations = map[string]bproject.BaselineRelation{}
	}
	var concepts []termtypes.Concept
	for id, c := range arrived.Concepts {
		if c == nil {
			delete(out.Concepts, id)
			continue
		}
		concepts = append(concepts, *c)
	}
	var relations []termtypes.ConceptRelation
	for id, r := range arrived.Relations {
		if r == nil {
			delete(out.Relations, id)
			continue
		}
		relations = append(relations, *r)
	}
	put := buildBaseline(concepts, relations)
	maps.Copy(out.Concepts, put.Concepts)
	maps.Copy(out.Relations, put.Relations)
	return out, nil
}

// unsentTerms is what this checkout changed in the project's terms and has not
// pushed yet, nil for a project whose writes no log holds.
func unsentTerms(ctx context.Context, proj *bproject.Project) (*projector.UnsentTerms, error) {
	w, err := app.Projector(ctx, proj.Root)
	if err != nil || !w.Logged() {
		return nil, err
	}
	ws, err := app.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	pulled, err := ws.PulledOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	known, err := ws.RemoteOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	return projector.TermsUnsent(ctx, ws, w.Key(), pulled, known)
}

// contextConflicts lists the concepts that the context read since the log
// position before changed, and that this checkout had changed without sending
// it.
func contextConflicts(ctx context.Context, proj *bproject.Project, before int64) ([]connector.ContextConflict, error) {
	w, err := app.Projector(ctx, proj.Root)
	if err != nil || !w.Logged() {
		return nil, err
	}
	ws, err := app.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	pulled, err := ws.PulledOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	known, err := ws.RemoteOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	found, err := projector.TermsConflicts(ctx, ws, w.Key(), before, pulled, known)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	tb, err := projectTerms(ctx, proj)
	if err != nil {
		return nil, err
	}
	out := make([]connector.ContextConflict, 0, len(found))
	for _, f := range found {
		x := connector.ContextConflict{Concept: f.ConceptID, ConceptID: f.ConceptID, Kept: connector.KeptTheirs}
		if f.Mine {
			x.Kept = connector.KeptYours
		}
		if tb != nil {
			if c, held, err := tb.GetConcept(ctx, f.ConceptID); err == nil && held && len(c.Terms) > 0 {
				x.Concept = c.Terms[0].Text
			}
		}
		out = append(out, x)
	}
	return out, nil
}
