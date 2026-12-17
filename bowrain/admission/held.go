package admission

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Held is what one pushed append leaves waiting for a review.
type Held struct {
	// Ops are the governed changes the waiting operations make, as a
	// change-set holds them, with the relations that join a waiting concept.
	Ops []knowledge.ChangeSetOp
	// IDs are the operations Ops decides: the waiting terms writes and
	// resets, and the ledger decisions the writes carry out.
	IDs []string
}

// newestID is an operation's id moved after every id a log holds. Ids keep
// their order among themselves, and stay distinct.
func newestID(id string) string { return "z" + id[min(1, len(id)):] }

// fill reports what waits once the append is judged.
func (r *review) fill(out *Held, governed []knowledge.ChangeSetOp) {
	if out == nil || len(r.waiting) == 0 {
		return
	}
	out.Ops = governed
	for _, op := range r.waiting {
		out.IDs = append(out.IDs, op.ID)
		if cause := causeOf(op.Op); cause != "" {
			out.IDs = append(out.IDs, cause)
		}
	}
	slices.Sort(out.IDs)
	out.IDs = slices.Compact(out.IDs)
}

// causeOf is the context operation a store write carries out, "" when it
// names none.
func causeOf(op workspace.Op) string {
	var body struct {
		Origin projector.Origin `json:"origin"`
	}
	if json.Unmarshal(op.Payload, &body) != nil {
		return ""
	}
	return body.Origin.Cause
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
	for _, id := range ids {
		op, ok := byID[id]
		if !ok {
			continue
		}
		subject := id
		if op.Kind == projector.KindTerms {
			if subject = causeOf(op); subject == "" {
				continue
			}
			op.ID = newestID(op.ID)
		} else if op.Kind != workspace.OpContextReset {
			continue
		}
		governed, err := r.leaves(ctx, op)
		if err != nil {
			return err
		}
		if was, seen := met[subject]; seen {
			met[subject] = was && !governed
		} else {
			met[subject] = !governed
		}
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
