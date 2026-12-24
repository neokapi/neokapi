package contextop

import (
	"context"
	"strings"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/workspace"
)

// Rehearsal folds a log together with operations a venue has not recorded
// yet, so a venue can judge an operation by what it does to the log rather
// than by its kind. The payloads are decoded once, and Replies can fold them
// for several choices of what takes effect.
type Rehearsal struct {
	ops []decodedOp
	// writes are the store writes a reset can set aside, which carry no
	// ledger record.
	writes []workspace.Op
	axes   func(workspace.ProjectKey) axis.Space
}

// Rehearse reads the log and adds the operations of ops it does not hold. A
// copy of an operation it holds changes nothing.
func (l *Ledger) Rehearse(ctx context.Context, ops []workspace.Op) (*Rehearsal, error) {
	all, err := l.log.Select(ctx, workspace.OpQuery{})
	if err != nil {
		return nil, err
	}
	held, demoted, err := l.read(ctx)
	if err != nil {
		return nil, err
	}
	out := &Rehearsal{axes: l.axes}
	ids := make(map[string]bool, len(all)+len(ops))
	add := func(op workspace.Op) {
		switch {
		case strings.HasPrefix(op.Kind, OpKindPrefix):
			held = append(held, op)
		case workspace.ResetKind(op.Kind):
			out.writes = append(out.writes, op)
		}
	}
	for _, op := range all {
		ids[op.ID] = true
		if !strings.HasPrefix(op.Kind, OpKindPrefix) {
			add(op)
		}
	}
	for _, op := range ops {
		if !ids[op.ID] {
			ids[op.ID] = true
			add(op)
		}
	}
	out.ops, err = decodeOps(held, demoted)
	return out, err
}

// Reply is how a log answers the suggestion an operation acts on.
type Reply struct {
	// Reached reports that the log still comes from the operation to the
	// suggestion: no reset set aside either of them or one between them. For
	// a store write it reports that no reset set aside the write.
	Reached bool
	// Open reports that the suggestion waits for somebody to decide it. It is
	// false for a store write, whose own store answers that.
	Open bool
	// By names the operations in force that kept, dropped or withdrew the
	// suggestion, oldest first.
	By []string
}

// Replies folds the log and returns the Reply for each operation ids names,
// as if the operations inForce names took effect (true) or stood as
// suggestions (false). Every other operation stands as the log's verdicts
// leave it. An operation the log does not hold has the zero Reply.
func (r *Rehearsal) Replies(inForce map[string]bool, ids []string) map[string]Reply {
	ops := make([]decodedOp, len(r.ops))
	resettable := make([]workspace.Op, 0, len(r.ops)+len(r.writes))
	for i, d := range r.ops {
		if force, ok := inForce[d.op.ID]; ok {
			d.rec.Demoted = !force
		}
		ops[i] = d
		if !d.rec.Demoted {
			resettable = append(resettable, d.op)
		}
	}
	out := make(map[string]Reply, len(ids))
	if len(r.writes) > 0 {
		aside := workspace.SetAside(append(resettable, r.writes...))
		for _, op := range r.writes {
			out[op.ID] = Reply{Reached: !aside[op.ID]}
		}
	}
	byID := map[string]Record{}
	for _, rec := range foldDecoded(ops, r.axes) {
		if rec.Status != optypes.StatusReset {
			byID[rec.ID] = rec
		}
	}
	for _, id := range ids {
		rec, ok := byID[id]
		if ok {
			rec, ok = bearer(byID, rec)
		}
		if ok {
			out[id] = Reply{Reached: true, Open: rec.Status.Advisory(), By: rec.decidedBy}
		}
	}
	return out
}
