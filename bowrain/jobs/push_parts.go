package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/contextchange"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The terminology and context ledger parts of a push.
//
// Both ride in the manifest beside the content and apply inside the push's
// transition, after the content: a refused terminology edit or ledger object
// rolls the content back with it, and the other way round. The commit handler
// checked both before it accepted the push (permissions, the shape of the
// edits, the reach of every ledger operation), so what can still fail here is
// what moved between the commit and the worker: a concept removed, a name
// taken, terminology that changed under a proposal.

// pushLedger is the context ledger part as the commit handler accepted it.
type pushLedger struct {
	Objects []apiclient.ContextObjectWire
	// Key is the project key the push binds the project's context to, empty
	// when the context was already bound when the handler checked.
	Key string
	// Operations counts the ledger operations the project did not hold when
	// the handler checked.
	Operations int
}

func (l pushLedger) empty() bool { return len(l.Objects) == 0 }

// storedLedger is what the ledger part of a push did: the outcome the
// producer is told, what the ledger puts in the terms store, and what it
// changed of the project's context.
type storedLedger struct {
	Outcome *venue.PushLedgerOutcome
	Carried termspush.Carried
	Change  platev.ContextChange
	// Answered reports that its answers are about changes that waited for review
	// (admission.AdmitPush).
	Answered bool
}

// applyPushLedger stores the ledger objects and binds the project's context
// on tx.
func applyPushLedger(ctx context.Context, tx store.PushApplier, projectID, actor string, people admission.People, others admission.Others, l pushLedger) (storedLedger, error) {
	var none storedLedger
	if l.empty() {
		return none, nil
	}
	out := &venue.PushLedgerOutcome{Objects: len(l.Objects), Operations: l.Operations}
	if l.Key != "" {
		now, err := tx.BindContextKey(ctx, projectID, l.Key)
		if err != nil {
			return none, fmt.Errorf("bind the project's context: %w", err)
		}
		if now != l.Key {
			return none, fmt.Errorf("this project's context belongs to project key %s, and the push has project key %s", now, l.Key)
		}
		out.Bound = true
	}
	key := workspace.ProjectKey(l.Key)
	if key == "" {
		raw, err := tx.ContextTx().ContextKey(ctx, projectID)
		if err != nil {
			return none, fmt.Errorf("read the project's context key: %w", err)
		}
		key = workspace.ProjectKey(raw)
	}
	batch := make([]store.ContextObject, 0, len(l.Objects))
	var ops []workspace.Op
	for _, obj := range l.Objects {
		// The commit handler refuses a segment under the server's writer
		// name and an admitted marker; one that reaches the worker anyway is
		// refused here too.
		if strings.HasPrefix(obj.Name, workspace.RemoteJudgedDir) ||
			strings.HasPrefix(obj.Name, workspace.RemoteLogDir) && workspace.SegmentWriter(obj.Name) == store.ServerWriter {
			return none, fmt.Errorf("%s is named under writer %s, which only the server writes under", obj.Name, store.ServerWriter)
		}
		held, err := tx.ContextTx().GetContextObject(ctx, projectID, obj.Name)
		switch {
		case err == nil && !bytes.Equal(held.Data, obj.Data):
			return none, fmt.Errorf("the project already has context object %s with other bytes", obj.Name)
		case err != nil && !errors.Is(err, store.ErrNoContextObject):
			return none, fmt.Errorf("read context object %s: %w", obj.Name, err)
		}
		if strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			if key == "" {
				return none, fmt.Errorf("segment %s arrived for a project whose context is bound to no key", obj.Name)
			}
			decoded, err := workspace.DecodeSegment(obj.Data, key)
			if err != nil {
				return none, fmt.Errorf("segment %s does not read as operations of project key %s: %w", obj.Name, key, err)
			}
			ops = append(ops, decoded...)
		}
		batch = append(batch, store.ContextObject{Name: obj.Name, Data: obj.Data})
	}
	p, err := pushPrincipal(ctx, projectID, actor)
	if err != nil {
		return none, err
	}
	// Admission judges each operation by the principal the server resolved
	// for the request that committed the push, and records the judgement on
	// the push's transaction.
	judged, answered, err := admission.AdmitPush(ctx, tx.ContextTx(), p, admission.Project{ID: projectID, Key: key},
		admission.Batch{Ops: ops, Objects: batch, Pushed: true, People: people, Others: others})
	if err != nil {
		if exists, ok := errors.AsType[*store.ContextObjectExistsError](err); ok {
			return none, fmt.Errorf("the project already has context object %s with other bytes", exists.Name)
		}
		if held, ok := errors.AsType[*store.ContextWriterHeldError](err); ok {
			return none, errors.New(held.Explain())
		}
		return none, fmt.Errorf("store the context ledger: %w", err)
	}
	if out.LeftToReview, err = termspush.LeftToReview(ctx, tx.ContextTx(), admission.Project{ID: projectID, Key: key}, judged); err != nil {
		return none, fmt.Errorf("name what the context ledger left to a reviewer: %w", err)
	}
	out.OutsideRegion = judged.Outside()
	if out.InEffect, err = termspush.InEffect(ctx, tx.ContextTx(), admission.Project{ID: projectID, Key: key}, judged); err != nil {
		return none, fmt.Errorf("name what took effect without a reviewer: %w", err)
	}
	subjects := contextchange.SubjectsIn(ops)
	if contextchange.ActsOnHeld(ops) {
		entries, err := admission.ReadProjectLog(ctx, tx.ContextTx(), projectID, key)
		if err != nil {
			return none, fmt.Errorf("read the project's log: %w", err)
		}
		log := make([]workspace.Op, 0, len(entries))
		for _, e := range entries {
			log = append(log, e.Op)
		}
		subjects = contextchange.SubjectsIn(log)
	}
	carried, err := carriedTerms(ctx, l, ops)
	if err != nil {
		return none, fmt.Errorf("read the context ledger's terms: %w", err)
	}
	return storedLedger{
		Outcome:  out,
		Carried:  carried,
		Change:   contextchange.Pushed(judged, ops, subjects, out.Bound),
		Answered: len(answered) > 0,
	}, nil
}

// contextEventData is the data of the event that tells change, made by a
// push into a workspace: the change, who pushed, and the tool the push came
// through. It is nil when the push changed nothing of the context.
func contextEventData(ctx context.Context, change platev.ContextChange, workspaceSlug, actorName string) map[string]string {
	if change.Counts.Total() == 0 {
		return nil
	}
	change.WorkspaceSlug = workspaceSlug
	change.BySignedIn(actorName)
	return platev.StampTool(ctx, change.Data())
}

// pushRelease is what of a project's context log waits for review and was
// sent by the pusher actor, with what it changes of the governed rules in
// force, read on the push's transaction. It is nil when nothing waits.
func pushRelease(ctx context.Context, tx store.PushApplier, projectID, actor string) (*knowledge.LogReleasePayload, error) {
	raw, err := tx.ContextTx().ContextKey(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("read the project's context key: %w", err)
	}
	if raw == "" {
		return nil, nil
	}
	p, err := pushPrincipal(ctx, projectID, actor)
	if err != nil {
		return nil, err
	}
	return termspush.WaitingRelease(ctx, tx.ContextTx(), admission.Project{ID: projectID, Key: workspace.ProjectKey(raw)}, p.Pusher().UserID)
}

// carriedTerms is what the ledger's operations leave in the terms store: the
// last version of each concept and relation they put and do not delete, and the
// relations they remove.
func carriedTerms(ctx context.Context, l pushLedger, ops []workspace.Op) (termspush.Carried, error) {
	out := termspush.Carried{Concepts: map[string]termtypes.Concept{}, Relations: map[string]termtypes.ConceptRelation{}, Removed: map[string]bool{}}
	sorted := slices.Clone(ops)
	workspace.SortOps(sorted)
	for _, op := range sorted {
		if op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, ledgerBlobs(l.Objects), op)
		if errors.Is(err, workspace.ErrNoBlob) {
			// The project holds the blob from an earlier push, which carried
			// this operation's edits then.
			continue
		}
		if err != nil {
			return termspush.Carried{}, err
		}
		// Admission refuses a new operation that names a reserved id or a date
		// out of range. One the project held already is not matched to.
		if termsinput.Change(change) != nil {
			continue
		}
		for _, c := range change.PutConcepts {
			out.Concepts[c.ID] = c
		}
		for _, r := range change.PutRelations {
			out.Relations[r.ID] = r
			delete(out.Removed, r.ID)
		}
		for _, id := range change.DeleteConcepts {
			delete(out.Concepts, id)
		}
		for _, id := range change.DeleteRelations {
			delete(out.Relations, id)
			out.Removed[id] = true
		}
	}
	return out, nil
}

// ledgerBlobs reads the blobs a push's ledger carries.
type ledgerBlobs []apiclient.ContextObjectWire

func (b ledgerBlobs) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) {
	return nil, errors.New("a push's ledger is read by segment")
}

func (b ledgerBlobs) Blob(_ context.Context, digest string) ([]byte, error) {
	name := workspace.BlobObjectName(digest)
	for _, obj := range b {
		if obj.Name == name {
			return obj.Data, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
}

// errNoPushPrincipal refuses a push whose manifest recorded no principal for
// the member who committed it.
var errNoPushPrincipal = errors.New("the push recorded no principal to judge its context operations by")

// pushPrincipal is the principal a push's ledger is judged by: the one the
// commit handler resolved and the manifest recorded, or the claim of a
// claim token's push. A push that recorded neither is refused.
//
// A claim is ClaimOf the project it claims, whatever permissions the manifest
// recorded beside it, and only for that project. A recorded principal with no
// member behind it that is not a claim (the system's, or one with its member
// removed) is never taken.
func pushPrincipal(ctx context.Context, projectID, actor string) (principal.Principal, error) {
	if p, ok := principal.FromContext(ctx); ok {
		switch {
		case p.Kind == principal.Claim:
			if actor == "" && p.ProjectID != "" && p.ProjectID == projectID {
				return principal.ClaimOf(projectID), nil
			}
			return principal.Principal{}, errNoPushPrincipal
		case p.UserID != "" && p.UserID == actor:
			return p, nil
		}
	}
	if actor == "" {
		if claim := claimOf(ctx); claim != "" && claim == projectID {
			return principal.ClaimOf(claim), nil
		}
	}
	return principal.Principal{}, errNoPushPrincipal
}

// pushTerms is the terminology part as the commit handler accepted it.
type pushTerms struct {
	Edits      *apiclient.TermsEdits
	Author     string
	OnBehalfOf string
	// Actor is the member who committed the push, whose principal the
	// edits are judged by.
	Actor string
	// Carried is what the push's context ledger carries of the same edits.
	Carried termspush.Carried
	// Release reads what of the project's log waits for the pusher's review
	// (termspush.Params.Release), nil for a push with no context ledger.
	Release func(context.Context) (*knowledge.LogReleasePayload, error)
	// Ledger reports that the push carried a context ledger, whose terms the
	// workspace's store takes in before the edits.
	Ledger bool
}

// applyPushTerms brings the workspace's terms to what the push's ledger left,
// and applies the terminology edits, on the transition's terms and knowledge
// stores.
func applyPushTerms(ctx context.Context, st PushStores, workspaceID, projectID, stream string, t pushTerms) (*termspush.Result, error) {
	if t.Release != nil && (st.Terms == nil || st.Knowledge == nil || workspaceID == "") {
		// No change-set can be proposed here: what waits is reviewed on the
		// project's suggestions instead.
		t.Release = nil
	}
	settle := func(ctx context.Context) error {
		if !t.Ledger {
			return nil
		}
		return materializePushedTerms(ctx, st, workspaceID)
	}
	if t.Edits.Empty() {
		if err := settle(ctx); err != nil || t.Release == nil {
			return nil, err
		}
		release, err := t.Release(ctx)
		if err != nil || release == nil {
			return nil, err
		}
		settle = nil
		t.Release = func(context.Context) (*knowledge.LogReleasePayload, error) { return release, nil }
	}
	if st.Terms == nil {
		return nil, errors.New("this worker cannot apply terminology edits in a push's transaction")
	}
	if workspaceID == "" {
		return nil, errors.New("terminology edits need the project to be in a workspace")
	}
	tb, err := st.Terms(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("open the workspace's terms store: %w", err)
	}
	// The edits are recorded as the pusher's, and admission judges each by
	// the principal the push recorded: a tool's edits are the tool's,
	// whatever author identity the push names.
	ctx = termslog.WithWriter(ctx, pusherOf(ctx, t.Actor))
	return termspush.Apply(ctx, termspush.Stores{Terms: tb, Knowledge: st.Knowledge}, termspush.Params{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Stream:      stream,
		Actor:       t.Author,
		OnBehalfOf:  t.OnBehalfOf,
		Carried:     t.Carried,
		Release:     t.Release,
		Settle:      settle,
	}, t.Edits)
}

// materializePushedTerms brings the workspace's terms rows to what its
// projects' logs fold to, after a push stored ledger segments that may carry
// terms operations. A deployment whose terms are not recorded does nothing.
func materializePushedTerms(ctx context.Context, st PushStores, workspaceID string) error {
	if st.Terms == nil || workspaceID == "" {
		return nil
	}
	tb, err := st.Terms(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("open the workspace's terms store: %w", err)
	}
	pg, ok := tb.(*sqlterms.PostgresStore)
	if !ok {
		return nil
	}
	rec, ok := pg.RecorderOf().(*termslog.Log)
	if !ok {
		return nil
	}
	return rec.MaterializeStore(ctx, pg)
}

// recordPushParts writes what the terms and ledger parts did on the job row,
// where the producer reads it back through the status endpoint.
func recordPushParts(ctx context.Context, deps *WorkerDeps, jobID string, parts venue.PushParts) {
	if parts.Empty() || deps.JobStore == nil {
		return
	}
	payload, err := json.Marshal(parts)
	if err != nil {
		slog.WarnContext(ctx, "could not render the push parts report", "job_id", jobID, "error", err)
		return
	}
	if err := deps.JobStore.SetPushParts(ctx, jobID, string(payload)); err != nil {
		slog.WarnContext(ctx, "could not record what the push's terms and context parts did; the producer will not be told",
			"job_id", jobID, "error", err)
	}
}

// publishPushParts publishes the events the terms and ledger parts produced,
// once the transition has committed: the knowledge events of each concept
// and change-set the push touched, the context change the ledger made, and
// that its answers are about changes that waited for review.
func publishPushParts(deps *WorkerDeps, projectID, workspaceID, slug, actor string, rec pushApplyRecord) {
	if deps.EventBus == nil {
		return
	}
	now := time.Now().UTC()
	contextEvent := rec.ContextEvent
	if terms := rec.termsResult(); terms != nil {
		// The feed tells of the terms with the context change, which is part of
		// the same decision.
		if decision := knowledge.OneDecision(terms.Events); decision != "" && len(contextEvent) > 0 {
			contextEvent = maps.Clone(contextEvent)
			contextEvent["decision_id"] = decision
		}
		for _, ev := range terms.Events {
			var digest *knowledge.ChangeSetDigest
			if terms.Submitted != nil && ev.ChangesetID == terms.Submitted.ID {
				digest = terms.Digest
			}
			deps.EventBus.Publish(knowledge.PlatformEvent(ev, "sync-worker", slug, actor, digest, now))
		}
	}
	if len(contextEvent) > 0 {
		deps.EventBus.Publish(platev.Event{
			Type:         platev.EventContextRecorded,
			Source:       "sync-worker",
			ProjectID:    projectID,
			WorkspaceID:  workspaceID,
			Actor:        actor,
			Data:         contextEvent,
			ResourceType: contextchange.ResourceType,
			ResourceID:   projectID,
			Timestamp:    now,
		})
	}
	if rec.Answered {
		deps.EventBus.Publish(platev.Event{
			Type:         platev.EventContextAnswered,
			Source:       "sync-worker",
			ProjectID:    projectID,
			WorkspaceID:  workspaceID,
			Actor:        actor,
			Data:         map[string]string{"workspace_slug": slug},
			ResourceType: contextchange.ResourceType,
			ResourceID:   projectID,
			Timestamp:    now,
		})
	}
}
