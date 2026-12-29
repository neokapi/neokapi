package admission

import (
	"context"
	"slices"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// settleRepeat settles a pushed governance write that says what the project's
// governance says already. Two checkouts of one commit push the same
// kapi.yaml, and each writes it over the head it read. The write admitted
// second was then written over a head the first has replaced, and judged by
// its base alone it is refused (contextop.RefusedStale) with the content of
// its push. The two agree, so there is no conflict to report.
//
// A write whose id sorts after the head counts as written over the head
// (base). A chain's ids rise with the order the log accepts its writes in, so
// one that sorts before the head cannot join it, and the batch leaves it out:
// the log says the same without it. Judge decides every other write: one that
// differs from the head, and one of a batch that carries several.
func (l *logTx) settleRepeat(ctx context.Context) error {
	i := slices.IndexFunc(l.batch.Ops, isGovernance)
	if !l.batch.Pushed || i < 0 || slices.ContainsFunc(l.batch.Ops[i+1:], isGovernance) {
		return nil
	}
	op := l.batch.Ops[i]
	held, err := l.Select(ctx)
	if err != nil {
		return err
	}
	demoted := workspace.Demoted(held)
	head := workspace.Op{}
	for _, h := range held {
		if h.ID == op.ID {
			return nil
		}
		if isGovernance(h) && !demoted[h.ID] {
			head = h
		}
	}
	if head.ID == "" {
		return nil
	}
	pushed, err := projector.GovernanceOf(ctx, l.reader(), op)
	if err != nil {
		return nil //nolint:nilerr // Judge refuses a write that cannot be read, naming it
	}
	current, err := projector.GovernanceOf(ctx, l.reader(), head)
	if err != nil {
		return err
	}
	if pushed.Digest() != current.Digest() {
		return nil
	}
	if op.ID > head.ID {
		l.over = map[string]string{op.ID: head.ID}
		return nil
	}
	if objects, ok := without(l.batch.Objects, l.project.Key, op); ok {
		l.batch.Objects = objects
		l.batch.Ops = slices.Delete(slices.Clone(l.batch.Ops), i, i+1)
		l.repeated = append(l.repeated, op.ID)
	}
	return nil
}

// repeatedAnswers are the answers among those suggested, which stand as
// suggestions, that the logs contain already: every operation of the answer, in
// every part, is one that its batch lists in Batch.Repeats. A part whose log lacks
// the suggestion makes the answer a new one for all parts, so that a person
// decides about it once for every project.
func repeatedAnswers(parts []Part, suggested map[string]bool) map[string]bool {
	again := map[string]bool{}
	for _, part := range parts {
		if !part.Batch.Answer {
			return nil
		}
		for _, id := range part.Batch.Repeats {
			if name := part.Batch.Answers[id]; suggested[name] {
				again[name] = true
			}
		}
	}
	for _, part := range parts {
		repeats := make(map[string]bool, len(part.Batch.Repeats))
		for _, id := range part.Batch.Repeats {
			repeats[id] = true
		}
		for _, op := range part.Batch.Ops {
			if !repeats[op.ID] {
				delete(again, part.Batch.Answers[op.ID])
			}
		}
	}
	return again
}

// leaveOut takes the operations of the answers in again out of the append.
func (l *logTx) leaveOut(j contextop.Judged, a contextop.Admission, again map[string]bool) (contextop.Judged, contextop.Admission) {
	in := func(id string) bool { return again[l.batch.Answers[id]] }
	op := func(op workspace.Op) bool { return in(op.ID) }
	for _, x := range l.batch.Ops {
		if op(x) {
			j.Held = append(j.Held, x.ID)
		}
	}
	l.batch.Ops = slices.DeleteFunc(slices.Clone(l.batch.Ops), op)
	a.Ops = slices.DeleteFunc(slices.Clone(a.Ops), op)
	a.Demoted = slices.DeleteFunc(slices.Clone(a.Demoted), in)
	a.Admitted = slices.DeleteFunc(slices.Clone(a.Admitted), in)
	j.Ops = slices.DeleteFunc(slices.Clone(j.Ops), func(x contextop.Judgement) bool { return in(x.Op.ID) })
	return j, a
}

func isGovernance(op workspace.Op) bool { return op.Kind == projector.KindGovernance }

// without returns a push's objects less the segment that carries op. ok is
// false when op shares its segment with other operations, which an append
// stores as it came. A blob op reads its document from stays: the head read
// from the same base reads the same one.
func without(objects []platstore.ContextObject, key workspace.ProjectKey, op workspace.Op) (_ []platstore.ContextObject, ok bool) {
	for i, obj := range objects {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			continue
		}
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil || !slices.ContainsFunc(ops, func(o workspace.Op) bool { return o.ID == op.ID }) {
			continue
		}
		return slices.Delete(slices.Clone(objects), i, i+1), len(ops) == 1
	}
	return objects, len(objects) == 0
}
