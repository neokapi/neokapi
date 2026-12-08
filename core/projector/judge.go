package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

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
// A store write that carries out a decision (carriesOut) follows from that
// decision, as it did where it was recorded, whoever's session wrote it. Every other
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
		admitted, err := judgePulledOp(ctx, w, key, log, demoted, op)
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
func judgePulledOp(ctx context.Context, w *workspace.Workspace, key workspace.ProjectKey, log []workspace.Op, demoted map[string]bool, op workspace.Op) (bool, error) {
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
	if !rule.Context() {
		follows, err := carriesOut(ctx, w, op, log, demoted)
		if err != nil {
			return false, err
		}
		if follows {
			return true, nil
		}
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

// carriesOut repeats, on the pulled write, the check the checkout that
// recorded it ran before it recorded the write without a second judgement
// (host.AdmittedLog): the write names its cause in its origin, and the log,
// folded as of the write, holds the cause in force for a write that lands
// something and out of force for one that only takes something out. A write
// that lands a term rule puts only concepts holding the rule's own forms. A
// write that fails any of this is judged by its actor instead.
func carriesOut(ctx context.Context, w *workspace.Workspace, op workspace.Op, log []workspace.Op, demoted map[string]bool) (bool, error) {
	steps, origin, err := decodeSteps(ctx, w, op)
	if err != nil || origin.Cause == "" {
		return false, nil
	}
	landing, removing := false, false
	for _, s := range steps {
		landing = landing || len(s.PutConcepts) > 0 || len(s.PutRelations) > 0 || len(s.WidenRules) > 0 ||
			len(s.CreateProfiles) > 0 || len(s.UpdateProfiles) > 0
		removing = removing || len(s.DeleteConcepts) > 0 || len(s.DeleteRelations) > 0 || len(s.NarrowRules) > 0 ||
			len(s.DeleteProfiles) > 0
	}
	if landing == removing {
		// Nothing written, or a write that both lands and takes out, which
		// carrying out one decision never records.
		return false, nil
	}
	view := &asOfLog{w: w, at: op.ID, ops: log, demoted: demoted}
	r, err := contextop.NewLedger(view, contextop.AdmissionDecides).Get(ctx, origin.Cause)
	if err != nil {
		if errors.Is(err, contextop.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if r.Demoted || r.Project != op.Project || r.ID != origin.Cause {
		return false, nil
	}
	if (r.Status == contextop.StatusEstablished) != landing {
		return false, nil
	}
	if !landing || op.Kind != KindTerms {
		return true, nil
	}
	rule, ok := r.Subject.Rule()
	if !ok {
		return false, nil
	}
	forms := map[string]bool{}
	for _, f := range []string{rule.Term, rule.Replacement} {
		if f != "" {
			forms[strings.ToLower(f)] = true
		}
	}
	for _, s := range steps {
		if len(s.PutRelations) > 0 {
			return false, nil
		}
		for _, c := range s.PutConcepts {
			held := false
			for _, t := range c.Terms {
				held = held || forms[strings.ToLower(t.Text)]
			}
			if !held {
				return false, nil
			}
		}
	}
	return true, nil
}

// asOfLog is the log a pulled write is checked against: the project's
// context operations, held and pulled, accepted at or before the write, with
// every verdict the log holds and one naming what the pull has demoted so
// far. It is read-only.
type asOfLog struct {
	w       *workspace.Workspace
	at      string
	ops     []workspace.Op
	demoted map[string]bool
}

// Record implements contextop.Log. Nothing is recorded through the view.
func (l *asOfLog) Record(context.Context, ...workspace.Op) ([]workspace.Op, error) {
	return nil, errors.New("projector: the log a pulled write is checked against is read-only")
}

// Select implements contextop.Log.
func (l *asOfLog) Select(ctx context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	if q.KindPrefix == workspace.OpForgetProject {
		return l.w.Select(ctx, q)
	}
	var out []workspace.Op
	for _, op := range l.ops {
		if q.Project != "" && op.Project != q.Project || !strings.HasPrefix(op.Kind, q.KindPrefix) {
			continue
		}
		if op.Kind != workspace.OpGateVerdict && op.ID > l.at {
			continue
		}
		out = append(out, op)
	}
	if strings.HasPrefix(workspace.OpGateVerdict, q.KindPrefix) && len(l.demoted) > 0 {
		ids := make([]string, 0, len(l.demoted))
		for id := range l.demoted {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		key := q.Project
		if key == "" && len(l.ops) > 0 {
			key = l.ops[0].Project
		}
		verdict, err := workspace.GateVerdict(key, time.Now(), ids)
		if err != nil {
			return nil, err
		}
		verdict.ID = workspace.NewOpID(time.Now(), l.at)
		out = append(out, verdict)
	}
	return out, nil
}

// pulledTx is the log as JudgePulled reads it for one operation. It writes
// nothing: the workspace records the verdict beside the merge.
type pulledTx struct{ ops []workspace.Op }

// Select implements contextop.LogTx.
func (t *pulledTx) Select(context.Context) ([]workspace.Op, error) { return t.ops, nil }

// Put implements contextop.LogTx.
func (t *pulledTx) Put(context.Context, contextop.Admission) error { return nil }
