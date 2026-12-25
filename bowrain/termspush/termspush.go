// Package termspush applies the terminology part of a push.
//
// A push carries the project's terminology edits beside its content
// (host/venue/client.TermsEdits): ordinary edits that apply directly, and
// governed ones bundled into one change-set for review. The commit handler
// checks them before it accepts the push (Validate, AssertRef), and the push
// worker applies them (Apply) on the transaction that stores the content, so
// a push lands whole or not at all.
//
// Direct edits follow the concept routes' review policy (terms.GovernedEdit).
// Adding a REPLACED_BY relation needs review too. A change-set supersedes
// the one its author has open from the same project, unless both hold the same
// operations. Other people's proposals stay open.
//
// A new concept or relation keeps the id the project gave it. The id comes
// from a client, so it is looked up in the workspace's own terms store and
// nowhere else, and a create under an id that store holds is an edit, under
// the rules of an edit.
package termspush

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
)

// ErrGoverned refuses a direct edit that makes a governed transition. Such an
// edit travels in the proposal instead.
var ErrGoverned = errors.New("governed change requires a change-set")

// Validate checks what can be checked of edits without reading a store: no
// direct edit makes a governed transition the request itself shows, every
// relation names its target, and every proposed operation is well formed. What
// a concept edit makes of the concept is checked where it is written (edit).
func Validate(edits *apiclient.TermsEdits) error {
	if edits.Empty() {
		return nil
	}
	for i, c := range edits.Creates {
		if !wellFormedID(c.ID) {
			return fmt.Errorf("concept %d is created under a malformed id", i+1)
		}
		if err := errors.Join(termsinput.IDs(c.ID), termDates(c.Terms)); err != nil {
			return fmt.Errorf("concept %d: %w", i+1, err)
		}
		if c.DoNotTranslate {
			return fmt.Errorf("%w: concept %d is created with its do-not-translate flag set", ErrGoverned, i+1)
		}
		if slices.ContainsFunc(c.Terms, func(t apiclient.TermInfo) bool { return terms.IsGovernedTerm(t.Term()) }) {
			return fmt.Errorf("%w: concept %d is created with a forbidden or preferred term, or a rival's name", ErrGoverned, i+1)
		}
	}
	for _, u := range edits.Updates {
		if u.ConceptID == "" {
			return errors.New("a concept edit names no concept")
		}
		if err := termsinput.IDs(u.ConceptID); err != nil {
			return fmt.Errorf("a concept edit: %w", err)
		}
	}
	for _, a := range edits.RelationAdds {
		if !wellFormedID(a.Relation.ID) {
			return fmt.Errorf("a relation from %s is added under a malformed id", a.SourceID)
		}
		if a.SourceID == "" || a.Relation.TargetID == "" {
			return errors.New("a relation names no source or no target")
		}
		if err := errors.Join(termsinput.IDs(a.Relation.ID, a.SourceID, a.Relation.TargetID), termsinput.Validity(a.Relation.Validity)); err != nil {
			return fmt.Errorf("a relation: %w", err)
		}
		if a.Relation.RelationType == graph.LabelReplacedBy {
			return fmt.Errorf("%w: a REPLACED_BY relation from %s", ErrGoverned, a.SourceID)
		}
	}
	for _, r := range edits.RelationRemoves {
		if r.RelationID == "" {
			return errors.New("a relation removal names no relation")
		}
		if err := termsinput.IDs(r.RelationID, r.SourceID); err != nil {
			return fmt.Errorf("a relation removal: %w", err)
		}
	}
	if p := edits.Proposal; p != nil && len(p.Ops) > 0 {
		// The server names a pushed proposal by its author and project
		// (propose). A plugin sends the one name every push once shared.
		if p.Origin != knowledge.LegacyPushOrigin && knowledge.ReservedOrigin(p.Origin) {
			return fmt.Errorf("%w: %q", knowledge.ErrReservedOrigin, p.Origin)
		}
		for _, in := range p.Ops {
			if err := knowledge.ValidateOp(knowledge.ChangeSetOp{Op: knowledge.OpType(in.Op), Payload: in.Payload, BaseRev: in.BaseRev}); err != nil {
				return fmt.Errorf("proposed operation %q: %w", in.Op, err)
			}
		}
	}
	return nil
}

// termDates checks the validity windows of the terms an edit carries.
func termDates(infos []apiclient.TermInfo) error {
	var err error
	for _, t := range infos {
		err = errors.Join(err, termsinput.Validity(t.Validity))
	}
	return err
}

// AssertRef refuses a proposal whose operations were computed against
// terminology that has moved since: the terms component tb reads now must be
// the one the project last observed. A push that proposes nothing, or that
// observed nothing, asserts nothing.
func AssertRef(ctx context.Context, tb terms.Store, edits *apiclient.TermsEdits) error {
	if edits == nil || edits.Proposal == nil || len(edits.Proposal.Ops) == 0 ||
		edits.Proposal.ExpectedTermsRef == "" || tb == nil {
		return nil
	}
	current, err := bowsync.TermsComponentOf(ctx, tb)
	if err != nil {
		return err
	}
	return ref.Assert(ref.ComponentTerms, edits.Proposal.ExpectedTermsRef, current)
}

// Stores are the stores Apply writes, bound to the push's transaction.
type Stores struct {
	Terms     terms.Store
	Knowledge knowledge.Store
}

// Params name where the edits apply and who made them.
type Params struct {
	// WorkspaceID scopes the change-set; the terms store is the workspace's.
	WorkspaceID string
	// ProjectID is the project the push is of.
	ProjectID string
	// Stream is the stream the push targets. A concept created on a stream
	// other than main is filed under it.
	Stream string
	// Actor authored the edits, and OnBehalfOf names the person accountable
	// when Actor is a machine identity.
	Actor      string
	OnBehalfOf string
	// Carried is what the push's context ledger carries of the same edits.
	Carried Carried
	// Release reads what of the project's context log waits for review from
	// this push's author, nil when nothing does. It travels in the change-set
	// the push proposes, so the change-set's merge puts it in force. Apply
	// calls it after the direct edits: the reviewer approves what the change
	// does to the terms as this push leaves them.
	Release func(ctx context.Context) (*knowledge.LogReleasePayload, error)
	// Settle, when set, brings the terms store to what the logs hold with the
	// push's own ledger. The edits land on that, and a proposal is checked
	// against the terminology from before it (AssertRef).
	Settle func(ctx context.Context) error
}

// Result is what Apply did: the outcome the push reports, the events to
// publish once the transaction commits, and a digest of the change-set it
// proposed, for those events.
type Result struct {
	Outcome *venue.PushTermsOutcome
	Events  []knowledge.MergeEvent
	Digest  *knowledge.ChangeSetDigest
	// Submitted is the change-set this push put in review, nil when it
	// proposed nothing or the one in review already held the same operations.
	Submitted *knowledge.ChangeSet
	// Governed reports whether Submitted touches governed state.
	Governed bool
}

// Apply writes edits through st. Every write runs on the stores' transaction,
// so an error leaves nothing for the caller to undo: it rolls back.
func Apply(ctx context.Context, st Stores, p Params, edits *apiclient.TermsEdits) (*Result, error) {
	res := &Result{Outcome: &venue.PushTermsOutcome{}}
	settle := func() error {
		if p.Settle == nil {
			return nil
		}
		return p.Settle(ctx)
	}
	if edits.Empty() {
		if err := settle(); err != nil {
			return nil, err
		}
		return res, propose(ctx, st, p, nil, res)
	}
	if st.Terms == nil {
		return nil, errors.New("terms: the workspace's terms store is unavailable")
	}
	if err := Validate(edits); err != nil {
		return nil, err
	}
	if err := AssertRef(ctx, st.Terms, edits); err != nil {
		return nil, err
	}
	if err := settle(); err != nil {
		return nil, err
	}
	event := func(t knowledge.EventType, conceptID string) {
		res.Events = append(res.Events, knowledge.MergeEvent{
			Type: t, WorkspaceID: p.WorkspaceID, ConceptID: conceptID, Actor: p.Actor, OnBehalfOf: p.OnBehalfOf,
		})
	}
	ap := &applier{st: st.Terms, p: p, out: res.Outcome, event: event, now: time.Now()}
	if len(edits.Creates)+len(edits.Updates) > 0 {
		writer, ok := st.Terms.(sqlterms.ConceptWriter)
		if !ok {
			return nil, errors.New("terms: the workspace's terms store cannot write a concept at a revision")
		}
		ap.writer = writer
	}
	res.Outcome.KeepsIDs = true
	if err := ap.creates(ctx, edits.Creates); err != nil {
		return nil, err
	}
	for _, u := range edits.Updates {
		existing, base, ok, err := ap.writer.GetConceptAt(ctx, u.ConceptID)
		if err != nil {
			return nil, fmt.Errorf("read concept %s: %w", u.ConceptID, err)
		}
		if !ok {
			return nil, fmt.Errorf("edit concept %s: the workspace holds no such concept", u.ConceptID)
		}
		if err := ap.update(ctx, existing, base, u); err != nil {
			return nil, err
		}
	}
	if err := ap.relations(ctx, edits.RelationAdds); err != nil {
		return nil, err
	}

	if err := ap.removes(ctx, edits.RelationRemoves); err != nil {
		return nil, err
	}

	if err := propose(ctx, st, p, edits.Proposal, res); err != nil {
		return nil, err
	}
	return res, nil
}

// waitingName is the name a push gives the change-set that holds only what
// its context log sent for review.
const waitingName = "Terms that wait for review"

// propose records the governed operations that the terms do not hold yet
// (knowledge.Outstanding), and the release of what the project's context log
// holds for review, as one change-set and submits it. It does nothing where
// there is neither.
func propose(ctx context.Context, stores Stores, p Params, in *apiclient.TermsProposal, res *Result) error {
	var release *knowledge.LogReleasePayload
	if p.Release != nil {
		var err error
		if release, err = p.Release(ctx); err != nil {
			return fmt.Errorf("read what waits for review: %w", err)
		}
	}
	if in == nil {
		in = &apiclient.TermsProposal{Name: waitingName}
	}
	ops := make([]*knowledge.ChangeSetOp, 0, len(in.Ops))
	for _, o := range in.Ops {
		ops = append(ops, &knowledge.ChangeSetOp{
			WorkspaceID: p.WorkspaceID, Op: knowledge.OpType(o.Op), Payload: o.Payload, BaseRev: o.BaseRev, CreatedBy: p.Actor,
		})
	}
	ops, err := knowledge.Outstanding(ctx, stores.Terms, p.ProjectID, ops)
	if err != nil {
		return fmt.Errorf("read what the terms hold: %w", err)
	}
	if release == nil && len(ops) == 0 {
		return nil
	}
	ks := stores.Knowledge
	if ks == nil {
		return errors.New("terms: governed edits need the workspace's knowledge store, which is unavailable")
	}
	if p.WorkspaceID == "" {
		return errors.New("terms: governed edits need a workspace")
	}
	if p.ProjectID == "" || p.Actor == "" {
		return errors.New("terms: governed edits need the project and the author they come from")
	}
	cs := &knowledge.ChangeSet{
		WorkspaceID: p.WorkspaceID,
		Name:        in.Name,
		Description: in.Description,
		Status:      knowledge.ChangeSetDraft,
		CreatedBy:   p.Actor,
	}
	cs.ProposeFromPush(p.ProjectID, p.OnBehalfOf)
	if err := ks.CreateChangeSet(ctx, cs); err != nil {
		return fmt.Errorf("create change-set: %w", err)
	}
	proposed := len(ops)
	for _, op := range ops {
		op.ChangesetID = cs.ID
		// A deletion is of the concept as the push found it.
		if err := knowledge.PinDeleteRevision(ctx, stores.Terms, op); err != nil {
			return err
		}
		if err := ks.AppendOp(ctx, op); err != nil {
			return fmt.Errorf("append change-set operation %q: %w", op.Op, err)
		}
	}
	if release != nil {
		payload, err := json.Marshal(release)
		if err != nil {
			return err
		}
		op := &knowledge.ChangeSetOp{
			WorkspaceID: p.WorkspaceID, ChangesetID: cs.ID, Op: knowledge.OpLogRelease, Payload: payload, CreatedBy: p.Actor,
		}
		if err := ks.AppendOp(ctx, op); err != nil {
			return fmt.Errorf("append the release of waiting operations: %w", err)
		}
		ops = append(ops, op)
		res.Outcome.Waiting = waitingNames(release.Changes)
	}
	engine := knowledge.NewEngine(nil, stores.Terms, ks)
	submitted, err := engine.SubmitChangeSet(ctx, cs, ops)
	if err != nil {
		return fmt.Errorf("submit change-set: %w", err)
	}
	changeset := func(t knowledge.EventType, csID string) {
		res.Events = append(res.Events, knowledge.MergeEvent{
			Type: t, WorkspaceID: p.WorkspaceID, ChangesetID: csID, Actor: p.Actor, OnBehalfOf: p.OnBehalfOf,
		})
	}
	res.Outcome.ConceptsProposed = proposed
	res.Outcome.ChangesetID = submitted.ID
	res.Outcome.ChangesetUnchanged = submitted.Unchanged
	audience, err := engine.AudienceOf(ctx, *cs, ops)
	if err != nil {
		return fmt.Errorf("resolve who may read change-set %q: %w", cs.ID, err)
	}
	res.Digest = knowledge.DigestChangeSet(cs.Name, ops, audience)
	if !submitted.Unchanged {
		changeset(knowledge.EventChangeSetCreated, cs.ID)
	}
	res.Events = append(res.Events, submitted.RetirementEvents(p.Actor, p.OnBehalfOf)...)
	if submitted.Unchanged {
		return nil
	}
	changeset(knowledge.EventChangeSetSubmitted, cs.ID)
	res.Submitted = cs
	values := make([]knowledge.ChangeSetOp, 0, len(ops))
	for _, op := range ops {
		values = append(values, *op)
	}
	res.Governed, _ = knowledge.ChangeSetIsGoverned(values)
	return nil
}

// waitingNames names what a release changes, each once: a term by its text,
// and a recorded rule by what it says unless a term the release also changes
// already names it. The ids stand in only when no change has text.
func waitingNames(changes []knowledge.LogReleaseChange) []string {
	var named, ids []string
	for _, c := range changes {
		if c.Text != "" && c.Kind != string(admission.RuleLedger) && !slices.Contains(named, c.Text) {
			named = append(named, c.Text)
		}
		if c.ID != "" && !slices.Contains(ids, c.ID) {
			ids = append(ids, c.ID)
		}
	}
	words := slices.Clone(named)
	for _, c := range changes {
		if c.Text == "" || c.Kind != string(admission.RuleLedger) || slices.Contains(named, c.Text) {
			continue
		}
		if !slices.ContainsFunc(words, func(term string) bool {
			return strings.Contains(strings.ToLower(c.Text), strings.ToLower(strconv.Quote(term)))
		}) {
			named = append(named, c.Text)
		}
	}
	if len(named) > 0 {
		return named
	}
	return ids
}
