package termslog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Principals resolves the principal a stored write's stamp names on each
// project of the log's workspace (empty: the workspace):
// bowrain/principal's Resolver.PusherPrincipals.
type Principals func(ctx context.Context, by platstore.Pusher) (func(projectID string) (principal.Principal, error), error)

// Outcome is what admission decided about the terms writes a context
// carries (WithOutcome).
type Outcome struct {
	waits   map[string]bool
	repeats map[string]bool
	outside []string

	suggested bool
}

// Suggested reports that a write stands as a suggestion and left the rows
// as they were. A nil Outcome reports false.
func (o *Outcome) Suggested() bool { return o != nil && o.suggested }

// Waits reports that a write of the concept stands as a suggestion. The other
// concepts written with it are in force. A nil Outcome reports false.
func (o *Outcome) Waits(conceptID string) bool { return o != nil && o.waits[conceptID] }

// Repeats reports that a write of the concept was left out, because a suggestion
// with the same content waits already (sqlterms.Write.Once). A nil Outcome reports false.
func (o *Outcome) Repeats(conceptID string) bool { return o != nil && o.repeats[conceptID] }

// Outside names what the writes put outside the region their writer manages
// terms in (contextop.Judgement.Outside), each once. A nil Outcome names
// nothing.
func (o *Outcome) Outside() []string {
	if o == nil {
		return nil
	}
	return o.outside
}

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

// ErrNoProject refuses a terms write that reaches no project with a log: the
// workspace holds no project, or the write is limited to projects that hold
// no context key. The workspace's terms are what its projects' logs fold to,
// so such a write would take no effect, and the store writes no row of its
// own.
var ErrNoProject = errors.New("the write reaches no project with a log to record it in; create a project in the workspace first")

// UnreachedError is ErrNoProject for one concept of several writes, where
// others reach a project.
type UnreachedError struct{ Concept string }

func (e *UnreachedError) Error() string {
	return fmt.Sprintf("concept %s is limited to projects that have no log to record it in", e.Concept)
}

func (e *UnreachedError) Unwrap() error { return ErrNoProject }

// LockFirst implements sqlterms.LockFirst: the workspace's context lock,
// which admission takes on every append, comes before the terms store's
// lock. A log on another database than the write's locks nothing here.
func (l *Log) LockFirst(ctx context.Context, tx storage.Runner) error {
	if l.Pool != nil || l.WorkspaceID == "" {
		return nil
	}
	return bstore.LockContextWorkspace(ctx, tx, l.WorkspaceID)
}

// admitWrites records terms writes in the log of each bound project of the
// workspace they reach, through admission (admission.AdmitAnswer), in one append.
// Each write is one answer: when any part of it stands as a suggestion, all of it
// does, and the other writes stay as they were judged. A write that is recorded
// once (sqlterms.Write.Once) and would repeat a suggestion that waits is left out.
// An error of one write records none of them.
func (l *Log) admitWrites(ctx context.Context, tx storage.Runner, writes []sqlterms.Write) error {
	p, by, err := l.principalFor(ctx, writes)
	if err != nil {
		return err
	}
	writes = slices.DeleteFunc(slices.Clone(writes), func(w sqlterms.Write) bool { return w.Empty() })
	suggested := false
	var outside []string
	waits, repeats := map[string]bool{}, map[string]bool{}
	run := func(ctx context.Context, ctxTx platstore.ContextTx) error {
		listed, err := bstore.LedgerReadsAt(l.runner(tx)).WorkspaceProjects(ctx, l.WorkspaceID)
		if err != nil {
			return err
		}
		if len(listed) == 0 {
			if len(writes) == 0 {
				return nil
			}
			return ErrNoProject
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
		logs, err := admission.ReadShared(ctx, ctxTx, anchor)
		if err != nil {
			return err
		}
		if p, err = l.elsewhere(ctx, p, by, projects); err != nil {
			return err
		}
		at := time.Now().UTC()
		next := logs.NextID(at)
		var parts []admission.Part
		for _, pr := range projects {
			if pr.Key != "" {
				parts = append(parts, admission.Part{Project: admission.Project{ID: pr.ID, Key: workspace.ProjectKey(pr.Key)},
					Batch: admission.Batch{Answer: true, Answers: map[string]string{}}})
			}
		}
		var unreached []sqlterms.Write
		writeOf := map[string]int{}
		open := waitingTerms{logs: logs, in: map[string]*waitingIn{}}
		for i, w := range writes {
			// A write has one id in every log it reaches, so that it is one
			// suggestion where it waits (admission.Reading.Copies).
			first, reached := next, false
			for j := range parts {
				project, batch := parts[j].Project, &parts[j].Batch
				ops, more, reaches, err := projectOps(w, project.Key, project.ID, at, first, held, logs)
				if err != nil {
					return err
				}
				reached = reached || reaches
				batch.Ops = append(batch.Ops, ops...)
				if w.Once {
					again, err := open.contain(ctx, ctxTx, project.ID, w.PutConcepts[0].ID, ops)
					if err != nil {
						return err
					}
					if again {
						for _, op := range ops {
							batch.Repeats = append(batch.Repeats, op.ID)
						}
					}
				}
				for _, op := range ops {
					writeOf[op.ID] = i
					if len(writes) > 1 {
						batch.Answers[op.ID] = strconv.Itoa(i)
					}
					if decidedAlone(ctx) && !slices.Contains(more, op.ID) {
						batch.Alone = append(batch.Alone, op.ID)
					}
					next = max(next, workspace.NewOpID(at, op.ID))
				}
			}
			if !reached {
				unreached = append(unreached, w)
			}
		}
		if len(unreached) > 0 {
			if puts := unreached[0].PutConcepts; len(puts) > 0 && len(unreached) < len(writes) {
				return &UnreachedError{Concept: puts[0].ID}
			}
			return ErrNoProject
		}
		parts = slices.DeleteFunc(parts, func(p admission.Part) bool { return len(p.Batch.Ops) == 0 })
		judged, err := admission.AdmitAnswer(ctx, ctxTx, p, parts)
		if err != nil {
			return err
		}
		for _, j := range judged {
			for _, op := range j.IDs(contextop.Suggested) {
				suggested = true
				for _, c := range writes[writeOf[op]].PutConcepts {
					waits[c.ID] = true
				}
			}
			for _, op := range j.Held {
				suggested = true
				for _, c := range writes[writeOf[op]].PutConcepts {
					waits[c.ID], repeats[c.ID] = true, true
				}
			}
			outside = append(outside, j.Outside()...)
		}
		return nil
	}
	if l.Pool != nil {
		err = l.Content.InContextTx(ctx, run)
	} else {
		err = run(ctx, bstore.ContextTxOn(tx))
	}
	if err != nil {
		return err
	}
	if o := outcomeOf(ctx); o != nil && suggested {
		o.suggested = true
		if o.waits == nil {
			o.waits, o.repeats = map[string]bool{}, map[string]bool{}
		}
		maps.Copy(o.waits, waits)
		maps.Copy(o.repeats, repeats)
		o.outside = slices.Compact(slices.Sorted(slices.Values(slices.Concat(o.outside, outside))))
	}
	return nil
}

// principalFor is the principal terms writes are judged by: the one ctx
// carries when the writes are its own, and otherwise the principal their writer's
// stamp resolves to (Principals). A write with no writer has no principal,
// and admission refuses it. A log that records every write as a tool's
// (Log.Tool) judges each as that tool's.
//
// A system principal ctx carries is the write's principal, whatever writer it
// names.
//
// What the principal may do in each project the write reaches, elsewhere
// completes.
func (l *Log) principalFor(ctx context.Context, writes []sqlterms.Write) (p principal.Principal, by platstore.Pusher, err error) {
	carried, ok := principal.FromContext(ctx)
	if ok && carried.Kind == principal.System {
		// Server code acting on its own account, as the context scan files
		// its candidates: admission admits only the closed set of system
		// writes (admission.checkSystemBatch).
		return carried, carried.Pusher(), nil
	}
	by = writerOf(ctx, l.Writer)
	switch {
	case ok && carried.UserID != "" && carried.Pusher() == by:
		p = carried
	case by.Claim != "" && by.UserID == "":
		p = principal.ClaimOf(by.Claim)
	case by.UserID == "" || by.Server:
		return principal.Principal{}, by, nil
	case l.Principals == nil:
		// No resolver: the member holds nothing, so admission refuses.
		p = principal.Principal{Kind: principal.Person, UserID: by.UserID, Tool: by.Tool, TokenID: by.TokenID}
	default:
		at, err := l.standing(ctx, by)
		if err != nil {
			return principal.Principal{}, by, err
		}
		if p, err = at(limitOf(writes)); err != nil && !errors.Is(err, principal.ErrNoMember) {
			return principal.Principal{}, by, err
		}
	}
	return l.asTool(p), by, nil
}

// standing is Principals, where a writer with no standing in the workspace
// has none on any of its projects.
func (l *Log) standing(ctx context.Context, by platstore.Pusher) (func(projectID string) (principal.Principal, error), error) {
	at, err := l.Principals(ctx, by)
	if errors.Is(err, principal.ErrNoMember) {
		nobody := principal.Principal{Kind: principal.Person, UserID: by.UserID, Tool: by.Tool, TokenID: by.TokenID}
		if by.Tool != "" {
			nobody.Kind = principal.Tool
		}
		return func(string) (principal.Principal, error) { return nobody, principal.ErrNoMember }, nil
	}
	return at, err
}

// asTool judges a principal as the log's tool, for a log that records every
// write as a tool's (Log.Tool).
func (l *Log) asTool(p principal.Principal) principal.Principal {
	if l.Tool == "" || p.Kind == principal.Claim {
		return p
	}
	p.Kind, p.Tool = principal.Tool, l.Tool
	return p.Without(principal.ReviewDeniedToTools)
}

// elsewhere completes a member's principal with what it holds in each bound
// project the write can reach, where the principal does not say. A claim and
// the system hold nothing there.
func (l *Log) elsewhere(ctx context.Context, p principal.Principal, by platstore.Pusher, projects []platstore.ContextProject) (principal.Principal, error) {
	if p.UserID == "" || l.Principals == nil {
		return p, nil
	}
	var bound []string
	for _, pr := range projects {
		if _, known := p.Elsewhere[pr.ID]; pr.Key != "" && !known && pr.ID != p.ProjectID {
			bound = append(bound, pr.ID)
		}
	}
	if len(bound) == 0 {
		return p, nil
	}
	at, err := l.standing(ctx, by)
	if err != nil {
		return p, err
	}
	if p, err = p.InProjects(bound, at); err != nil {
		return p, err
	}
	return l.asTool(p), nil
}

// limitOf is the one project every concept the writes put is limited to, and
// empty for writes that reach further or put nothing limited.
func limitOf(writes []sqlterms.Write) string {
	limit := ""
	for _, w := range writes {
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
	}
	return limit
}

// projectOps are the operations one project's log records for a write: the
// part of it that reaches the project (scopedIn) and changes something there,
// with the fields it changes in what the log has in force
// (projector.TermsChange.Over), and a widening for each concept put for the
// whole workspace, or a narrowing for one the write took back from it. reaches
// is false for a write that has no part in the project.
//
// A log can hold another version of a concept than the row the write was made
// over, or none. The write then brings it that version too. more names each
// operation that does, whose cause is the operation that wrote the version, or
// the concept where no log says which one did.
func projectOps(w sqlterms.Write, key workspace.ProjectKey, projectID string, at time.Time, first string, held admission.Holdings, logs *admission.Shared) (ops []workspace.Op, more []string, reaches bool, err error) {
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
	origin, written := projector.Origin{By: Writer}, projector.Origin{By: Writer}
	concepts := logs.Concepts(projectID)
	change, bringsMore := scopedIn(w, projectID, held), false
	reaches = !change.Empty()
	prior := map[string]termtypes.Concept{}
	for _, c := range w.Prior {
		prior[c.ID] = c
	}
	for i, c := range change.PutConcepts {
		// A row says in which projects a concept applies, and a log needn't,
		// since it holds the concept. That difference is no change of the
		// write, and nor is another project that joins or leaves.
		was, inRows := prior[c.ID]
		logged, inLog := concepts[c.ID]
		if inRows && inLog && termscope.Workspace(c) == termscope.Workspace(was) {
			change.PutConcepts[i] = admission.PlacedAs(c, logged)
		}
		if inRows && !(inLog && terms.SameConcept(admission.PlacedAs(was, logged), logged)) {
			bringsMore = true
			written.Cause = cmp.Or(logs.WrittenBy(c.ID), written.Cause, c.ID)
		}
	}
	// Over copies what it is given, so it gets the concepts of this write alone:
	// those it puts, and those it removes.
	over := make(map[string]termtypes.Concept, len(change.PutConcepts)+len(change.DeleteConcepts))
	for _, c := range change.PutConcepts {
		if logged, ok := concepts[c.ID]; ok {
			over[c.ID] = logged
		}
	}
	for _, id := range change.DeleteConcepts {
		if logged, ok := concepts[id]; ok {
			over[id] = logged
		}
	}
	if change, err = change.Over(over); err != nil {
		return nil, nil, false, err
	}
	if !change.Empty() {
		if err := add(projector.TermsWrite(key, at, written, change)); err != nil {
			return nil, nil, false, err
		}
		if bringsMore {
			more = append(more, ops[0].ID)
		}
	}
	for _, c := range w.PutConcepts {
		was, held := prior[c.ID]
		wasWide := termscope.Workspace(was)
		switch {
		case termscope.Workspace(c) && (!held || !wasWide):
			if err := add(projector.WidenConcept(key, at, origin, c.ID)); err != nil {
				return nil, nil, false, err
			}
		case !termscope.Workspace(c) && held && wasWide:
			if err := add(projector.NarrowConcept(key, at, origin, c.ID)); err != nil {
				return nil, nil, false, err
			}
		}
	}
	return ops, more, reaches || len(ops) > 0, nil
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
		case termscope.Joins(projectID, c):
			out.PutConcepts = append(out.PutConcepts, c)
		case held.ConceptIn(c.ID, projectID):
			out.DeleteConcepts = append(out.DeleteConcepts, c.ID)
		}
	}
	endpoints := map[string]termtypes.Concept{}
	for _, c := range w.Endpoints {
		endpoints[c.ID] = c
	}
	joins := func(rel termtypes.ConceptRelation) bool {
		source, sok := endpoints[rel.SourceID]
		target, tok := endpoints[rel.TargetID]
		return sok && tok && termscope.Joins(projectID, source, target)
	}
	for _, rel := range w.PutRelations {
		switch {
		case joins(rel):
			out.PutRelations = append(out.PutRelations, rel)
		case held.RelationIn(rel.ID, projectID):
			out.DeleteRelations = append(out.DeleteRelations, rel.ID)
		}
	}
	return out
}
