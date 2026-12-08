package termslog

import (
	"context"
	"errors"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Principals resolves the principal a stored write's stamp names, on a
// project of the log's workspace (empty: the workspace):
// bowrain/principal's Resolver.OfPusher.
type Principals func(ctx context.Context, projectID string, by platstore.Pusher) (principal.Principal, error)

// Outcome is what admission decided about the terms writes a context
// carries (WithOutcome).
type Outcome struct {
	suggested bool
}

// Suggested reports that a write stands as a suggestion and left the rows
// as they were. A nil Outcome reports false.
func (o *Outcome) Suggested() bool { return o != nil && o.suggested }

type outcomeKey struct{}

// WithOutcome returns ctx carrying an Outcome that every terms write made
// with it reports into, so the route that made the write can answer a
// suggestion as one.
func WithOutcome(ctx context.Context) (context.Context, *Outcome) {
	o := &Outcome{}
	return context.WithValue(ctx, outcomeKey{}, o), o
}

func outcomeOf(ctx context.Context) *Outcome {
	o, _ := ctx.Value(outcomeKey{}).(*Outcome)
	return o
}

// errNoLogForSuggestion refuses a terms write that would stand as a
// suggestion in a workspace whose rows are not kept from its projects' logs:
// the store wrote the row already, and a suggestion has nowhere to wait.
var errNoLogForSuggestion = errors.New("the workspace's terms are not yet kept from its projects' logs, so the write cannot wait as a suggestion; it needs a person who may manage terms where it lands")

// LockFirst implements sqlterms.LockFirst: the workspace's context lock,
// which admission takes on every append, comes before the terms store's
// lock. A log on another database than the write's locks nothing here.
func (l *Log) LockFirst(ctx context.Context, tx storage.Runner) error {
	if l.Pool != nil || l.WorkspaceID == "" {
		return nil
	}
	return bstore.LockContextWorkspace(ctx, tx, l.WorkspaceID)
}

// admitWrite records a terms write in the log of each bound project of the
// workspace it reaches, through admission (admission.AdmitAnswer), as one
// answer: when any part of it stands as a suggestion, all of it does. It
// reports whether the write stands as a suggestion.
//
// direct reports a workspace whose rows are not folded from the logs: the
// store wrote the rows itself, so the write must take effect as it stands.
// Its author then needs manage_terms where it lands, and a write admission
// would keep as a suggestion is refused.
func (l *Log) admitWrite(ctx context.Context, tx storage.Runner, w sqlterms.Write, direct bool) (bool, error) {
	p, by, resolved, err := l.principalFor(ctx, w)
	if err != nil {
		return false, err
	}
	if direct && !directAllowed(p, w) {
		return false, &contextop.AdmitError{Reason: contextop.RefusedPermission, Kind: projector.KindTerms, Need: contextop.NeedTerms, Err: errNoLogForSuggestion}
	}
	suggested := false
	run := func(ctx context.Context, ctxTx platstore.ContextTx) error {
		listed, err := bstore.LedgerReadsAt(l.runner(tx)).WorkspaceProjects(ctx, l.WorkspaceID)
		if err != nil || len(listed) == 0 {
			return err
		}
		anchor := listed[0].ID
		// What the logs hold decides which logs a removal reaches, so it is
		// read under the workspace's lock and holds until the write commits.
		if err := ctxTx.LockWorkspace(ctx, anchor); err != nil {
			return err
		}
		projects, err := ctxTx.WorkspaceProjects(ctx, anchor)
		if err != nil {
			return err
		}
		held, err := admission.HoldingsOf(ctx, ctxTx, anchor)
		if err != nil {
			return err
		}
		if resolved {
			if p, err = l.elsewhere(ctx, p, by, projects); err != nil {
				return err
			}
		}
		at := time.Now().UTC()
		first := workspace.NewOpID(at, "")
		var parts []admission.Part
		for _, pr := range projects {
			if pr.Key == "" {
				continue
			}
			key := workspace.ProjectKey(pr.Key)
			ops, err := projectOps(w, key, pr.ID, at, first, held)
			if err != nil {
				return err
			}
			if len(ops) > 0 {
				parts = append(parts, admission.Part{Project: admission.Project{ID: pr.ID, Key: key}, Batch: admission.Batch{Ops: ops, Answer: true}})
			}
		}
		judged, err := admission.AdmitAnswer(ctx, ctxTx, p, parts)
		if err != nil {
			return err
		}
		for _, j := range judged {
			if len(j.IDs(contextop.Suggested)) > 0 {
				suggested = true
			}
		}
		if suggested && direct {
			return &contextop.AdmitError{Reason: contextop.RefusedPermission, Kind: projector.KindTerms, Need: contextop.NeedTerms, Err: errNoLogForSuggestion}
		}
		return nil
	}
	if l.Pool != nil {
		err = l.Content.InContextTx(ctx, run)
	} else {
		err = run(ctx, bstore.ContextTxOn(tx))
	}
	if err != nil {
		return false, err
	}
	if o := outcomeOf(ctx); o != nil && suggested {
		o.suggested = true
	}
	return suggested, nil
}

// principalFor is the principal a terms write is judged by: the one ctx
// carries when the write is its own, and otherwise the principal its writer's
// stamp resolves to (Principals). A write with no writer has no principal,
// and admission refuses it. A log that records every write as a tool's
// (Log.Tool) judges each as that tool's.
//
// resolved reports a principal resolved from the stamp, which elsewhere
// completes with what it may do in each project the write reaches.
func (l *Log) principalFor(ctx context.Context, w sqlterms.Write) (p principal.Principal, by platstore.Pusher, resolved bool, err error) {
	by = writerOf(ctx, l.Writer)
	switch carried, ok := principal.FromContext(ctx); {
	case ok && carried.UserID != "" && carried.Pusher() == by:
		p = carried
	case by.Claim != "" && by.UserID == "":
		p = principal.Principal{Kind: principal.Claim, ProjectID: by.Claim}
	case by.UserID == "" || by.Server:
		return principal.Principal{}, by, false, nil
	case l.Principals == nil:
		// No resolver: the member holds nothing, so admission refuses.
		p = principal.Principal{Kind: principal.Person, UserID: by.UserID, Tool: by.Tool, TokenID: by.TokenID}
	default:
		p, err = l.Principals(ctx, limitOf(w), by)
		if err != nil && !errors.Is(err, principal.ErrNoMember) {
			return principal.Principal{}, by, false, err
		}
		resolved = true
	}
	return l.asTool(p), by, resolved, nil
}

// asTool judges a principal as the log's tool, for a log that records every
// write as a tool's (Log.Tool).
func (l *Log) asTool(p principal.Principal) principal.Principal {
	if l.Tool == "" || p.Kind == principal.Claim {
		return p
	}
	p.Kind, p.Tool = principal.Tool, l.Tool
	p.Project &^= principal.ReviewDeniedToTools
	p.Workspace &^= principal.ReviewDeniedToTools
	for id, perm := range p.Elsewhere {
		p.Elsewhere[id] = perm &^ principal.ReviewDeniedToTools
	}
	return p
}

// elsewhere completes a principal resolved from its stamp with what it may
// do in each bound project the write can reach.
func (l *Log) elsewhere(ctx context.Context, p principal.Principal, by platstore.Pusher, projects []platstore.ContextProject) (principal.Principal, error) {
	out := map[string]platauth.Permission{}
	for _, pr := range projects {
		if pr.Key == "" || pr.ID == p.ProjectID {
			continue
		}
		at, err := l.Principals(ctx, pr.ID, by)
		if err != nil && !errors.Is(err, principal.ErrNoMember) {
			return p, err
		}
		out[pr.ID] = at.Project
	}
	p.Elsewhere = out
	return l.asTool(p), nil
}

// directAllowed reports whether a principal may write rows directly: a
// person holding manage_terms where the write lands.
func directAllowed(p principal.Principal, w sqlterms.Write) bool {
	if p.Kind != principal.Person || p.UserID == "" {
		return false
	}
	return p.At(limitOf(w)).Has(platauth.PermManageTerms)
}

// limitOf is the one project every concept a write puts is limited to, and
// empty for a write that reaches further or puts nothing limited.
func limitOf(w sqlterms.Write) string {
	limit := ""
	for _, c := range w.PutConcepts {
		projects := termscope.Projects(c)
		if len(projects) != 1 || (limit != "" && limit != projects[0]) {
			return ""
		}
		limit = projects[0]
	}
	if len(w.DeleteConcepts) > 0 || len(w.PutRelations) > 0 || len(w.DeleteRelations) > 0 {
		return ""
	}
	return limit
}

// projectOps are the operations one project's log records for a write: the
// part of it that reaches the project (scopedIn), and a widening for each
// concept put for the whole workspace, or a narrowing for one the write took
// back from it.
func projectOps(w sqlterms.Write, key workspace.ProjectKey, projectID string, at time.Time, first string, held admission.Holdings) ([]workspace.Op, error) {
	var ops []workspace.Op
	id := first
	add := func(op workspace.Op, err error) error {
		if err != nil {
			return err
		}
		op.ID = id
		id = workspace.NewOpID(at, id)
		ops = append(ops, op)
		return nil
	}
	origin := projector.Origin{By: Writer}
	if change := scopedIn(w, projectID, held); !change.Empty() {
		if err := add(projector.TermsWrite(key, at, origin, change)); err != nil {
			return nil, err
		}
	}
	prior := map[string]bool{}
	for _, c := range w.Prior {
		prior[c.ID] = termscope.Workspace(c)
	}
	for _, c := range w.PutConcepts {
		wasWide, held := prior[c.ID]
		switch {
		case termscope.Workspace(c) && (!held || !wasWide):
			if err := add(projector.WidenConcept(key, at, origin, c.ID)); err != nil {
				return nil, err
			}
		case !termscope.Workspace(c) && held && wasWide:
			if err := add(projector.NarrowConcept(key, at, origin, c.ID)); err != nil {
				return nil, err
			}
		}
	}
	return ops, nil
}

// scopedIn is the part of a write a project's log records: the concepts put
// that apply in the project, removals of those that no longer do, the
// relations put whose two concepts both apply, and removals of those that no
// longer join two. A removal reaches only a project whose log holds what it
// removes, since it changes nothing elsewhere.
func scopedIn(w sqlterms.Write, projectID string, held admission.Holdings) projector.TermsChange {
	out := projector.TermsChange{Stream: w.Stream}
	for _, id := range w.DeleteConcepts {
		if held.ConceptIn(id, projectID) {
			out.DeleteConcepts = append(out.DeleteConcepts, id)
		}
	}
	for _, id := range w.DeleteRelations {
		if held.RelationIn(id, projectID) {
			out.DeleteRelations = append(out.DeleteRelations, id)
		}
	}
	for _, c := range w.PutConcepts {
		switch {
		case termscope.AppliesIn(c, projectID):
			out.PutConcepts = append(out.PutConcepts, c)
		case held.ConceptIn(c.ID, projectID):
			out.DeleteConcepts = append(out.DeleteConcepts, c.ID)
		}
	}
	applies := map[string]bool{}
	for _, c := range w.Endpoints {
		applies[c.ID] = termscope.AppliesIn(c, projectID)
	}
	for _, rel := range w.PutRelations {
		switch {
		case applies[rel.SourceID] && applies[rel.TargetID]:
			out.PutRelations = append(out.PutRelations, rel)
		case held.RelationIn(rel.ID, projectID):
			out.DeleteRelations = append(out.DeleteRelations, rel.ID)
		}
	}
	return out
}
