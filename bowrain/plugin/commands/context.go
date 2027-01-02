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
	pulled, err := app.PullProjectContext(ctx, proj.Layout.RecipePath)
	switch {
	case keepsNoContext(err):
		report.Skipped = noServerContext
		return report, nil
	case err != nil:
		report.NotRead = contextReason(err)
		return report, err
	}
	report.Read, report.Waiting = pulled.Merged, pulled.Waiting
	return report, nil
}

// readContextToSend is readProjectContext before a push or a run: what is
// sent rests on the context the server holds, so a context that cannot be
// read stops the command before it sends anything. A dry run sends nothing, so
// it goes on with the context this machine read last, and the report says why
// (NotRead).
func readContextToSend(ctx context.Context, proj *bproject.Project, dryRun bool) (*connector.ContextExchange, error) {
	report, err := readProjectContext(ctx, proj)
	if err != nil && !dryRun {
		return nil, &ContextReadError{Err: err}
	}
	return report, nil
}

// joinExchanges is the one report of a run that exchanged context twice: at
// its opening push and at its closing pull, which says what somebody still has
// to choose.
func joinExchanges(opening, closing *connector.ContextExchange) *connector.ContextExchange {
	if opening == nil || closing == nil {
		return cmp.Or(closing, opening)
	}
	out := *closing
	out.Read += opening.Read
	out.Sent += opening.Sent
	out.Waiting = slices.Concat(opening.Waiting, closing.Waiting)
	out.LeftToReview = slices.Concat(opening.LeftToReview, closing.LeftToReview)
	out.OutsideRegion = slices.Concat(opening.OutsideRegion, closing.OutsideRegion)
	out.InEffect = slices.Concat(opening.InEffect, closing.InEffect)
	return &out
}

// planPush reads the project's context and then plans the terminology part of
// a push over it, so the plan holds this checkout's edits and no edit of
// another member. It refuses with a *connector.BothChangedError while somebody
// has to choose between two versions.
func planPush(ctx context.Context, proj *bproject.Project, dryRun bool) (*apiclient.TermsEdits, *bproject.TermsProposal, *connector.ContextExchange, error) {
	if err := proj.Recipe.RefuseRedactedPush(); err != nil {
		return nil, nil, nil, err
	}
	report, err := readContextToSend(ctx, proj, dryRun)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := app.RefuseOpenChoices(ctx, proj.Root); err != nil {
		return nil, nil, nil, err
	}
	edits, proposal, err := conceptEdits(ctx, proj)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("terminology: %w", err)
	}
	return edits, proposal, report, nil
}

// countSent adds to report the operations a push's transaction stored, the
// answers of theirs it left to a reviewer, the terms either part put outside the
// pusher's region, and what took effect without a reviewer. A push the server has not confirmed applying
// adds none.
func countSent(report *connector.ContextExchange, pr *transfer.PushResult) {
	if report == nil || pr.PartsPending {
		return
	}
	if pr.Ledger != nil {
		report.Sent += pr.Ledger.Operations
		report.LeftToReview = append(report.LeftToReview, pr.Ledger.LeftToReview...)
		report.OutsideRegion = append(report.OutsideRegion, pr.Ledger.OutsideRegion...)
		report.InEffect = append(report.InEffect, pr.Ledger.InEffect...)
	}
	if pr.Terms != nil {
		report.OutsideRegion = append(report.OutsideRegion, pr.Terms.OutsideRegion...)
	}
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
// the operations stay here and the next push sends them. They wait as well
// while somebody has to choose between two versions.
func sendProjectContext(ctx context.Context, proj *bproject.Project, report *connector.ContextExchange) {
	if report.Skipped != "" || len(report.Conflicts) > 0 {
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
	report.InEffect = append(report.InEffect, pushed.InEffect...)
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
		return nil, err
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
	}
	if c := out.Context; c != nil {
		if c.Conflicts, err = app.NamedContextConflicts(ctx, proj.Root); err != nil {
			return nil, err
		}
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

// logPosition is the workspace log's local position now (workspace.Op.Seq).
func logPosition(ctx context.Context) (int64, error) {
	ws, err := app.Workspace(ctx)
	if err != nil {
		return 0, err
	}
	return ws.Head(ctx)
}

// baselineWithArrivals is baseline with every terms write from another member
// that the log received since the snapshot was taken, the snapshot's own copies
// among them. A push compares the local terms with it, so it sends what this
// checkout changed and not what another member did. Nil stays nil.
func baselineWithArrivals(ctx context.Context, proj *bproject.Project, baseline *bproject.ConceptBaseline) (*bproject.ConceptBaseline, error) {
	if baseline == nil {
		return nil, nil
	}
	theirs, err := theirTerms(ctx, proj)
	if err != nil || theirs == nil {
		return baseline, err
	}
	ws, err := app.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	after := baseline.LogPosition
	if head, err := ws.Head(ctx); err != nil {
		return nil, err
	} else if head < after {
		// The position is of a log this workspace no longer holds.
		after = 0
	}
	w, err := app.Projector(ctx, proj.Root)
	if err != nil {
		return nil, err
	}
	pulled, err := ws.PulledOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	out := &bproject.ConceptBaseline{
		Concepts:    maps.Clone(baseline.Concepts),
		Relations:   maps.Clone(baseline.Relations),
		LogPosition: baseline.LogPosition,
	}
	if out.Concepts == nil {
		out.Concepts = map[string]bproject.BaselineConcept{}
	}
	if out.Relations == nil {
		out.Relations = map[string]bproject.BaselineRelation{}
	}
	arrived := theirs.Arrived(after, pulled)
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

// theirTerms is the project's terms without what this checkout changed and has
// not sent, nil for a project whose writes no log holds.
func theirTerms(ctx context.Context, proj *bproject.Project) (*projector.Theirs, error) {
	w, err := app.Projector(ctx, proj.Root)
	if err != nil || !w.Logged() {
		return nil, err
	}
	ws, err := app.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	known, err := ws.RemoteOps(ctx, w.Key())
	if err != nil {
		return nil, err
	}
	return projector.TheirTerms(ctx, ws, w.Key(), projector.Unsent(known))
}
