package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// A remote that does not govern what it holds (a directory, a git ref, a
// bucket) carries no verdict a checkout may trust: anyone who can write to
// it could write one, and the checkout that judged an operation keeps its
// verdict to itself (LocalKinds). So a checkout judges what it pulls from
// such a remote again, by the actor each operation records, with the
// admission its own writes go through (contextop.Judge with
// contextop.LocalPrincipal). A person's write takes effect. An agent's or a
// tool's governed write stands as a suggestion, as it did on the machine
// that recorded it. A governed write that names nobody, or that cannot be
// judged, stands as a suggestion too: the judgement fails closed.

// Attribute returns op with the actor who appended it recorded in its
// payload, for a store write that governs content (terms, voice, rules,
// settings). A context operation records its actor itself, and an operation
// of any other kind is returned as it is.
func Attribute(op workspace.Op, actor contextop.Actor) (workspace.Op, error) {
	rule, err := contextop.RuleOf(op.Kind)
	if err != nil || !rule.Governs() || rule.Context() || rule.System {
		return op, nil
	}
	body := map[string]json.RawMessage{}
	if len(op.Payload) > 0 {
		if err := json.Unmarshal(op.Payload, &body); err != nil {
			return op, fmt.Errorf("projector: read %s %s: %w", op.Kind, workspace.ShortOpID(op.ID), err)
		}
	}
	who, err := json.Marshal(actor)
	if err != nil {
		return op, err
	}
	body["actor"] = who
	if op.Payload, err = json.Marshal(body); err != nil {
		return op, fmt.Errorf("projector: encode %s: %w", op.Kind, err)
	}
	return op, nil
}

// recordedActor reads the actor an operation records: a context operation's
// author, or the appender of a store write (Attribute). The zero Actor, which
// names nobody, when it records none.
func recordedActor(op workspace.Op) contextop.Actor {
	var body struct {
		Actor contextop.Actor `json:"actor"`
	}
	if len(op.Payload) == 0 || json.Unmarshal(op.Payload, &body) != nil {
		return contextop.Actor{}
	}
	return body.Actor
}

// JudgePulled judges operations pulled from a remote that does not govern
// what it holds (workspace.SyncOptions.Judge) and returns the ids of those
// that stand as suggestions. It reads the project's context operations and
// verdicts from w and judges the pulled operations in id order, each against
// the log as it holds the ones before it. The workspace passes only
// operations the log does not hold: a judgement is never downgraded.
//
// A store write that carries out a decision (Origin.Cause naming a governed
// context operation that takes effect) follows from that decision, as it
// did where it was recorded, whoever's session wrote it. Every other
// governed operation is judged by its recorded actor, and one the checkout's
// admission would refuse is named with the suggestions too. An operation of
// a kind that governs nothing is left to take effect; one of a kind the
// registry does not list is named with the suggestions.
func JudgePulled(ctx context.Context, w *workspace.Workspace, pulled []workspace.Op) ([]string, error) {
	if len(pulled) == 0 {
		return nil, nil
	}
	byProject := map[workspace.ProjectKey][]workspace.Op{}
	var keys []workspace.ProjectKey
	for _, op := range pulled {
		if _, ok := byProject[op.Project]; !ok {
			keys = append(keys, op.Project)
		}
		byProject[op.Project] = append(byProject[op.Project], op)
	}
	var out []string
	for _, key := range keys {
		demoted, err := judgeProject(ctx, w, key, byProject[key])
		if err != nil {
			return nil, err
		}
		out = append(out, demoted...)
	}
	return out, nil
}

// judgeProject is JudgePulled for one project's operations.
func judgeProject(ctx context.Context, w *workspace.Workspace, key workspace.ProjectKey, pulled []workspace.Op) ([]string, error) {
	var log []workspace.Op
	for _, prefix := range []string{contextop.OpKindPrefix, workspace.OpGateVerdict} {
		ops, err := w.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: prefix})
		if err != nil {
			return nil, err
		}
		log = append(log, ops...)
	}
	held := make(map[string]workspace.Op, len(log))
	for _, op := range log {
		held[op.ID] = op
	}
	demoted := workspace.Demoted(log)
	ordered := slices.Clone(pulled)
	slices.SortFunc(ordered, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	var out []string
	for _, op := range ordered {
		if _, ok := held[op.ID]; ok {
			continue
		}
		admitted, err := judgePulledOp(ctx, w, key, log, held, demoted, op)
		if err != nil {
			return nil, err
		}
		held[op.ID] = op
		if strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			log = append(log, op)
		}
		if !admitted {
			demoted[op.ID] = true
			out = append(out, op.ID)
		}
	}
	return out, nil
}

// judgePulledOp reports whether one pulled operation takes effect.
func judgePulledOp(ctx context.Context, w *workspace.Workspace, key workspace.ProjectKey, log []workspace.Op, held map[string]workspace.Op, demoted map[string]bool, op workspace.Op) (bool, error) {
	rule, err := contextop.RuleOf(op.Kind)
	if err != nil {
		return false, nil
	}
	if !rule.Governs() {
		// A write that governs nothing has no suggestion form: content
		// edits and memory pairs record no actor of the admission's kind,
		// and admission demotes none of them where they are recorded.
		return true, nil
	}
	if !rule.Context() && carriesOut(op, held, demoted) {
		return true, nil
	}
	tx := &pulledTx{ops: log}
	j, _, err := contextop.Judge(ctx, tx, contextop.LocalPrincipal(recordedActor(op)), contextop.AdmitProject{
		Key: key,
		SettingNames: func(ctx context.Context, op workspace.Op) ([]string, error) {
			return SettingNames(ctx, w, op)
		},
	}, []workspace.Op{op})
	if err != nil {
		if errors.Is(err, contextop.ErrRefused) {
			return false, nil
		}
		return false, err
	}
	outcome, ok := j.Outcome(op.ID)
	return ok && outcome == contextop.Admitted, nil
}

// carriesOut reports whether a store write carries out a decision that takes
// effect: its origin names, as its cause, a governed context operation the
// log holds and no verdict demotes.
func carriesOut(op workspace.Op, held map[string]workspace.Op, demoted map[string]bool) bool {
	var body payload
	if len(op.Payload) == 0 || json.Unmarshal(op.Payload, &body) != nil || body.Origin.Cause == "" {
		return false
	}
	cause, ok := held[body.Origin.Cause]
	if !ok || demoted[cause.ID] || cause.Project != op.Project {
		return false
	}
	rule, err := contextop.RuleOf(cause.Kind)
	return err == nil && rule.Context() && rule.Governs()
}

// pulledTx is the log as JudgePulled reads it for one operation. It writes
// nothing: the workspace records the verdict beside the merge.
type pulledTx struct{ ops []workspace.Op }

// Select implements contextop.LogTx.
func (t *pulledTx) Select(context.Context) ([]workspace.Op, error) { return t.ops, nil }

// Put implements contextop.LogTx.
func (t *pulledTx) Put(context.Context, contextop.Admission) error { return nil }
