package admission

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Held is what one pushed append leaves waiting for a review.
type Held struct {
	// Ops are the governed changes the waiting operations make, as a
	// change-set holds them, with the relations that join a waiting concept.
	Ops []knowledge.ChangeSetOp
	// IDs are the operations Ops decides: the waiting terms writes and
	// resets, and the ledger decisions the writes carry out.
	IDs []string
	// Rules are the waiting decisions on term rules that no change-set holds,
	// because they make no terms write. A second person decides them in the
	// project's context review.
	Rules []venue.WaitingTerm
}

// Empty reports that nothing waits.
func (h Held) Empty() bool { return len(h.Ops) == 0 && len(h.Rules) == 0 }

// newestID is an operation's id moved after every id a log holds. Ids keep
// their order among themselves, and stay distinct.
func newestID(id string) string { return "z" + id[min(1, len(id)):] }

// fill reports what waits once the append is judged. texts are the terms of
// the concepts the waiting terms writes change: a decision on a rule for one
// of them is carried out by the write, so the change-set decides both. The
// write itself need not name the decision (kapi records it as an apply).
func (r *review) fill(out *Held, governed []knowledge.ChangeSetOp, texts map[string]bool) {
	if out == nil {
		return
	}
	out.Ops = governed
	for _, op := range r.waiting {
		out.IDs = append(out.IDs, op.ID)
	}
	for _, op := range r.decisions {
		term := r.ruleTerm(op)
		if texts[term] {
			out.IDs = append(out.IDs, op.ID)
			continue
		}
		out.Rules = append(out.Rules, venue.WaitingTerm{Change: op.Kind, Term: term})
	}
	slices.Sort(out.IDs)
	out.IDs = slices.Compact(out.IDs)
}

func addTexts(out map[string]bool, concepts ...termtypes.Concept) {
	for _, c := range concepts {
		for _, t := range c.Terms {
			out[t.Text] = true
		}
	}
}

// ruleTerm is the term a waiting decision is about, "" when its rule states
// none.
func (r *review) ruleTerm(op workspace.Op) string {
	for _, from := range []workspace.Op{op, r.bearers[op.ID]} {
		var body struct {
			Subject struct {
				Term struct {
					Term string `json:"term"`
				} `json:"term"`
			} `json:"subject"`
		}
		if json.Unmarshal(from.Payload, &body) == nil && body.Subject.Term.Term != "" {
			return body.Subject.Term.Term
		}
	}
	return ""
}

// noteBearer keeps the operation that states the rule op decides.
func (r *review) noteBearer(op string, bearer workspace.Op) {
	if r.bearers == nil {
		r.bearers = map[string]workspace.Op{}
	}
	r.bearers[op] = bearer
}

// NotInForce names the concepts a project's log puts that are not in force
// in the workspace: each waits for a review, or was declined.
func NotInForce(ctx context.Context, tx platstore.ContextTx, projectID string) (map[string]bool, error) {
	raw, err := tx.ContextKey(ctx, projectID)
	if err != nil || raw == "" {
		return nil, err
	}
	key := workspace.ProjectKey(raw)
	entries, err := ReadProjectLog(ctx, tx, projectID, key)
	if err != nil {
		return nil, err
	}
	view := &termsView{tx: tx, project: projectID}
	var want footprint
	for _, e := range entries {
		if e.Op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, view.blobs(projectID), e.Op)
		if err != nil {
			return nil, err
		}
		for _, c := range change.PutConcepts {
			want.concepts = append(want.concepts, c.ID)
		}
	}
	held, err := view.at(ctx, want, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, id := range want.concepts {
		if _, ok := held.concepts[id]; !ok {
			out[id] = true
		}
	}
	return out, nil
}

// GovernedOps reads what a suggestion would change under review if it took
// effect now, nil when it changes nothing governed.
func GovernedOps(ctx context.Context, tx platstore.ContextTx, projectID string, op workspace.Op) ([]knowledge.ChangeSetOp, error) {
	r := &review{view: &termsView{tx: tx, project: projectID}}
	want, err := r.footprint(ctx, op)
	if err != nil {
		return nil, err
	}
	before, err := r.view.at(ctx, want, nil)
	if err != nil {
		return nil, err
	}
	// A keep records the suggestion's steps again, after everything in the
	// log, so it is judged as the newest operation.
	kept := op
	kept.ID = newestID(op.ID)
	after, err := r.view.at(ctx, want, []workspace.Op{kept})
	if err != nil {
		return nil, err
	}
	change, err := diffStates(before, after)
	return change.governed, err
}

// Establish reinstates the ledger decisions and resets among ids whose effect
// on the terms is in force once a change-set with them merged. A terms write
// is never reinstated: the merge made the change itself, and the write could
// bring back older values. A decision whose rule is not in force, because a
// later push replaced it in the change-set, stays a suggestion. Doing it
// again changes nothing.
func Establish(ctx context.Context, tx platstore.ContextTx, project Project, ids []string, by string) error {
	if err := tx.LockWorkspace(ctx, project.ID); err != nil {
		return err
	}
	if err := tx.LockContext(ctx, project.ID); err != nil {
		return err
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	byID := map[string]workspace.Op{}
	var verdicts []workspace.Op
	latest := ""
	for _, e := range entries {
		byID[e.Op.ID] = e.Op
		latest = max(latest, e.Op.ID)
		if SystemWrite(e) && e.Op.Kind == workspace.OpGateVerdict {
			verdicts = append(verdicts, e.Op)
		}
	}
	demoted := workspace.Demoted(verdicts)
	r := &review{view: &termsView{tx: tx, project: project.ID}}
	met := map[string]bool{}
	// open holds, for each term a write among ids is about, whether the write
	// would still change something governed.
	open := map[string]bool{}
	for _, id := range ids {
		op, ok := byID[id]
		if !ok || (op.Kind != projector.KindTerms && op.Kind != workspace.OpContextReset) {
			continue
		}
		if op.Kind == projector.KindTerms {
			op.ID = newestID(op.ID)
		}
		leaves, err := r.leaves(ctx, op)
		if err != nil {
			return err
		}
		if op.Kind == workspace.OpContextReset {
			met[id] = !leaves
			continue
		}
		texts, err := r.textsOf(ctx, op, byID)
		if err != nil {
			return err
		}
		for text := range texts {
			open[text] = open[text] || leaves
		}
	}
	for _, id := range ids {
		op, ok := byID[id]
		if rule, err := contextop.RuleOf(op.Kind); !ok || err != nil || !rule.Context() || op.Kind == workspace.OpContextReset {
			continue
		}
		if _, bearer := ledgerRule(op, byID); bearer != "" {
			r.noteBearer(id, byID[bearer])
		}
		leaves, written := open[r.ruleTerm(op)]
		met[id] = written && !leaves
	}
	var out []string
	for _, id := range ids {
		if met[id] && demoted[id] {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	seg, err := VerdictSegment(project.Key, latest, nil, out, by)
	if err != nil {
		return err
	}
	marker, err := JudgementObject(out)
	if err != nil {
		return err
	}
	if err := tx.PutContextObjects(ctx, project.ID, platstore.ServerPusher(), []platstore.ContextObject{seg, marker}); err != nil {
		return fmt.Errorf("admission: establish what a merged change-set decided in project %s: %w", project.ID, err)
	}
	return nil
}

// textsOf is the terms the concepts a write touches have held in any version
// the log has of them.
func (r *review) textsOf(ctx context.Context, op workspace.Op, log map[string]workspace.Op) (map[string]bool, error) {
	touched, err := r.footprint(ctx, op)
	if err != nil {
		return nil, err
	}
	ids, out := setOf(touched.concepts), map[string]bool{}
	for _, o := range log {
		if o.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, r.view.blobs(r.view.project), o)
		if err != nil {
			return nil, err
		}
		for _, c := range change.PutConcepts {
			if ids[c.ID] {
				addTexts(out, c)
			}
		}
	}
	return out, nil
}

// leaves reports whether op would still make a governed change.
func (r *review) leaves(ctx context.Context, op workspace.Op) (bool, error) {
	want, err := r.footprint(ctx, op)
	if err != nil {
		return false, err
	}
	why, err := r.judge(ctx, op, want)
	return why != "", err
}

// footprint is what an operation touches in the terms.
func (r *review) footprint(ctx context.Context, op workspace.Op) (footprint, error) {
	switch op.Kind {
	case projector.KindTerms:
		change, err := projector.TermsChangeOf(ctx, r.view.blobs(r.view.project), op)
		if err != nil {
			return footprint{}, err
		}
		return footprintOf(change), nil
	case workspace.OpContextReset:
		return r.view.undone(ctx, op, r.applied)
	}
	return footprint{}, nil
}
