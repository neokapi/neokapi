package jobs

import (
	"cmp"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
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
	// the handler checked, and Fresh names them.
	Operations int
	Fresh      []string
}

func (l pushLedger) empty() bool { return len(l.Objects) == 0 }

// applyPushLedger stores the ledger objects and binds the project's context
// on tx. It returns what the ledger puts in the terms store beside the
// outcome, and fills held with what the ledger leaves waiting for a review.
func applyPushLedger(ctx context.Context, tx store.PushApplier, projectID, actor string, people admission.People, l pushLedger, held *admission.Held) (*venue.PushLedgerOutcome, termspush.Carried, error) {
	var none termspush.Carried
	if l.empty() {
		return nil, none, nil
	}
	out := &venue.PushLedgerOutcome{Objects: len(l.Objects), Operations: l.Operations}
	if l.Key != "" {
		now, err := tx.BindContextKey(ctx, projectID, l.Key)
		if err != nil {
			return nil, none, fmt.Errorf("bind the project's context: %w", err)
		}
		if now != l.Key {
			return nil, none, fmt.Errorf("this project's context belongs to project key %s, and the push carries project key %s", now, l.Key)
		}
		out.Bound = true
	}
	key := workspace.ProjectKey(l.Key)
	if key == "" {
		raw, err := tx.ContextTx().ContextKey(ctx, projectID)
		if err != nil {
			return nil, none, fmt.Errorf("read the project's context key: %w", err)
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
			return nil, none, fmt.Errorf("%s is named under writer %s, which only the server writes under", obj.Name, store.ServerWriter)
		}
		held, err := tx.ContextTx().GetContextObject(ctx, projectID, obj.Name)
		switch {
		case err == nil && !bytes.Equal(held.Data, obj.Data):
			return nil, none, fmt.Errorf("the project already holds context object %s with other bytes", obj.Name)
		case err != nil && !errors.Is(err, store.ErrNoContextObject):
			return nil, none, fmt.Errorf("read context object %s: %w", obj.Name, err)
		}
		if strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			if key == "" {
				return nil, none, fmt.Errorf("segment %s arrived for a project whose context is bound to no key", obj.Name)
			}
			decoded, err := workspace.DecodeSegment(obj.Data, key)
			if err != nil {
				return nil, none, fmt.Errorf("segment %s does not read as operations of project key %s: %w", obj.Name, key, err)
			}
			ops = append(ops, decoded...)
		}
		batch = append(batch, store.ContextObject{Name: obj.Name, Data: obj.Data})
	}
	p, err := pushPrincipal(ctx, projectID, actor)
	if err != nil {
		return nil, none, err
	}
	// Admission judges each operation by the principal the server resolved
	// for the request that committed the push, and records the judgement on
	// the push's transaction.
	if _, err := admission.Admit(ctx, tx.ContextTx(), p, admission.Project{ID: projectID, Key: key},
		admission.Batch{Ops: ops, Objects: batch, Pushed: true, People: people, Held: held}); err != nil {
		if exists, ok := errors.AsType[*store.ContextObjectExistsError](err); ok {
			return nil, none, fmt.Errorf("the project already holds context object %s with other bytes", exists.Name)
		}
		return nil, none, fmt.Errorf("store the context ledger: %w", err)
	}
	carried, err := carriedTerms(ctx, l, ops)
	if err != nil {
		return nil, none, fmt.Errorf("read the context ledger's terms: %w", err)
	}
	return out, carried, nil
}

// carriedTerms is what the ledger's operations leave in the terms store: the
// last version of each concept and relation they put and do not delete.
func carriedTerms(ctx context.Context, l pushLedger, ops []workspace.Op) (termspush.Carried, error) {
	out := termspush.Carried{Concepts: map[string]termtypes.Concept{}, Relations: map[string]termtypes.ConceptRelation{}}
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
		}
		for _, id := range change.DeleteConcepts {
			delete(out.Concepts, id)
		}
		for _, id := range change.DeleteRelations {
			delete(out.Relations, id)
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
	// Held is what the ledger leaves waiting for a review.
	Held admission.Held
}

// applyPushTerms applies the terminology edits on the transition's terms and
// knowledge stores.
func applyPushTerms(ctx context.Context, st PushStores, at pushPlace, t pushTerms) (*termspush.Result, error) {
	if t.Edits.Empty() {
		return nil, nil
	}
	stores, params, err := t.open(ctx, st, at)
	if err != nil {
		return nil, err
	}
	// The edits are recorded as the pusher's, and admission judges each by
	// the principal the push recorded: a tool's edits are the tool's,
	// whatever author identity the push names.
	return termspush.Apply(termslog.WithWriter(ctx, pusherOf(ctx, t.Actor)), stores, params, t.Edits)
}

// proposePushTerms puts the push's governed changes in review, once its
// ordinary ones are in the terms store. It returns res, or a new result when
// the push carried its terms in the ledger alone.
func proposePushTerms(ctx context.Context, st PushStores, at pushPlace, t pushTerms, res *termspush.Result) (*termspush.Result, error) {
	var in *apiclient.TermsProposal
	if t.Edits != nil {
		in = t.Edits.Proposal
	}
	if (in == nil || len(in.Ops) == 0) && len(t.Held.Ops) == 0 {
		return res, nil
	}
	stores, params, err := t.open(ctx, st, at)
	if err != nil {
		return nil, err
	}
	if res == nil {
		res = &termspush.Result{Outcome: &venue.PushTermsOutcome{}}
	}
	return res, termspush.Propose(ctx, stores, params, in, res)
}

// pushPlace is where a push's terms apply.
type pushPlace struct {
	Slug, WorkspaceID, ProjectID, Stream string
}

// open binds the stores and the parameters a push's terms are written with.
func (t pushTerms) open(ctx context.Context, st PushStores, at pushPlace) (termspush.Stores, termspush.Params, error) {
	if st.Terms == nil {
		return termspush.Stores{}, termspush.Params{}, errors.New("this worker cannot apply terminology edits in a push's transaction")
	}
	if at.Slug == "" {
		return termspush.Stores{}, termspush.Params{}, errors.New("terminology edits need the project to be in a workspace")
	}
	tb, err := st.Terms(ctx, at.Slug, at.WorkspaceID)
	if err != nil {
		return termspush.Stores{}, termspush.Params{}, fmt.Errorf("open the workspace's terms store: %w", err)
	}
	params := termspush.Params{
		WorkspaceID: at.WorkspaceID, ProjectID: at.ProjectID, Stream: at.Stream,
		Actor: cmp.Or(t.Author, t.Actor), OnBehalfOf: t.OnBehalfOf, Carried: t.Carried, Held: t.Held,
	}
	if e := t.Edits; st.Content != nil && (len(t.Held.Ops) > 0 || (e != nil && len(e.RelationAdds)+len(e.Updates) > 0)) {
		out, err := admission.NotInForce(ctx, st.Content.ContextTx(), at.ProjectID)
		if err != nil {
			return termspush.Stores{}, termspush.Params{}, fmt.Errorf("read the terms that wait for a review: %w", err)
		}
		params.Waits = func(id string) bool { return out[id] }
	}
	return termspush.Stores{Terms: tb, Knowledge: st.Knowledge}, params, nil
}

// materializePushedTerms brings the workspace's terms rows to what its
// projects' logs fold to, after a push stored ledger segments that may carry
// terms operations. A deployment whose terms are not recorded does nothing.
func materializePushedTerms(ctx context.Context, st PushStores, slug, workspaceID string) error {
	if st.Terms == nil || slug == "" || workspaceID == "" {
		return nil
	}
	tb, err := st.Terms(ctx, slug, workspaceID)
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
// and change-set the push touched, and the context change the ledger made.
func publishPushParts(deps *WorkerDeps, projectID, workspaceID, slug, actor string, terms *termspush.Result, contextEvent map[string]string) {
	if deps.EventBus == nil {
		return
	}
	now := time.Now().UTC()
	if terms != nil {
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
			ResourceType: "context",
			ResourceID:   projectID,
			Timestamp:    now,
		})
	}
}
