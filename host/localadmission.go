package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A checkout's writes to its context go through the same admission as the
// server's (contextop.Admit). Every append to a project's log, by the
// context ledger or by the projector, is judged by the actor the surface
// names: a person's write takes effect, an agent's or a tool's governed
// write stands as a suggestion, and a write that names nobody is refused.
// What admission keeps as a suggestion is named by a verdict the checkout
// records beside it (workspace.OpGateVerdict), which stays on this machine
// (projector.LocalKinds).

// AdmittedLog is a workspace's log on which every append is admitted.
// Record and RecordIf judge what they append; every other method is the
// workspace's own.
type AdmittedLog struct {
	*workspace.Workspace
	// actor resolves the actor an append is judged by when the context
	// names none and the operations carry none.
	actor func() (optypes.Actor, error)
	// ledger folds the log, for a write that carries out what it decided
	// (carryingOut).
	ledger func(ctx context.Context) *contextop.Ledger
}

// carrying is a store write that carries out what the log decided about a
// rule: landing it once it is in force, or taking it out once it is not.
type carrying struct {
	id      string
	binding bool
}

type carryingKey struct{}

// carryingOut returns ctx whose store writes carry out the log's decision
// about the rule id: landing it when binding, taking it out otherwise. The
// decision was judged when it was appended, so a write that matches what the
// log now folds the rule to is recorded as following from it, whoever's
// session makes it. One that does not match is judged as any other.
func carryingOut(ctx context.Context, id string, binding bool) context.Context {
	return context.WithValue(ctx, carryingKey{}, carrying{id: id, binding: binding})
}

// applyOrigin is the origin of a store write `kapi apply`'s appliers make
// under ctx: when the write carries out a rule (carryingOut), its Cause names
// the rule, so a reader can tell the write belongs with it.
func applyOrigin(ctx context.Context) projector.Origin {
	origin := projector.Origin{By: "apply"}
	if c, ok := ctx.Value(carryingKey{}).(carrying); ok {
		origin.Cause = c.id
	}
	return origin
}

// follows reports whether the store writes ctx makes carry out what the log
// folds the rule they name to.
func (l *AdmittedLog) follows(ctx context.Context) (bool, error) {
	c, ok := ctx.Value(carryingKey{}).(carrying)
	if !ok || l.ledger == nil {
		return false, nil
	}
	r, err := l.ledger(ctx).Get(ctx, c.id)
	if err != nil {
		return false, err
	}
	return !r.Demoted && (r.Status == optypes.StatusEstablished) == c.binding, nil
}

// WithChangeActor returns ctx naming a change set's sender as the actor the
// store writes it makes are admitted as.
func WithChangeActor(ctx context.Context, actor change.Actor) context.Context {
	return contextop.WithActor(ctx, contextActorOf(actor))
}

// admitAttempts bounds how often an append is judged again after another
// writer appended to the project between the judging and the writing.
const admitAttempts = 8

// AdmittedLog returns the workspace's log as a checkout writes to it: every
// append admitted by the actor its context names (contextop.WithActor), or
// else the actor the operations carry, or else the command's actor.
func (a *App) AdmittedLog(ws *workspace.Workspace) *AdmittedLog {
	return &AdmittedLog{
		Workspace: ws,
		actor: func() (optypes.Actor, error) {
			resolved, err := a.commandActor()
			return resolved.Actor, err
		},
		ledger: func(ctx context.Context) *contextop.Ledger { return a.contextLedger(ctx, ws) },
	}
}

// Record appends operations once admission has judged them.
func (l *AdmittedLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	return l.admit(ctx, nil, ops)
}

// RecordIf appends operations once admission has judged them, while every
// subject expect names is at the head its writer read.
func (l *AdmittedLog) RecordIf(ctx context.Context, expect []workspace.Expect, ops ...workspace.Op) ([]workspace.Op, error) {
	return l.admit(ctx, expect, ops)
}

// admit judges ops and appends them, project by project in the order given.
func (l *AdmittedLog) admit(ctx context.Context, expect []workspace.Expect, ops []workspace.Op) ([]workspace.Op, error) {
	if len(ops) == 0 {
		return nil, nil
	}
	actor, err := l.principal(ctx, ops)
	if err != nil {
		return nil, err
	}
	out := make([]workspace.Op, 0, len(ops))
	for start := 0; start < len(ops); {
		end := start + 1
		for end < len(ops) && ops[end].Project == ops[start].Project {
			end++
		}
		written, err := l.admitProject(ctx, actor, expect, ops[start:end])
		if err != nil {
			return out, err
		}
		out = append(out, written...)
		start = end
	}
	return out, nil
}

// principal is the actor an append is judged by: the actor a context
// operation names in its payload, which the ledger always fills; else the
// actor ctx names; else the command's actor. An actor that names nobody (no
// kind, or a person with no name) gives way to the next.
func (l *AdmittedLog) principal(ctx context.Context, ops []workspace.Op) (optypes.Actor, error) {
	if strings.HasPrefix(ops[0].Kind, contextop.OpKindPrefix) {
		var body struct {
			Actor optypes.Actor `json:"actor"`
		}
		if json.Unmarshal(ops[0].Payload, &body) == nil && names(body.Actor) {
			return body.Actor, nil
		}
	}
	if actor, ok := contextop.ActorFrom(ctx); ok && names(actor) {
		return actor, nil
	}
	if l.actor == nil {
		return optypes.Actor{}, nil
	}
	return l.actor()
}

// names reports whether an actor names somebody.
func names(a optypes.Actor) bool {
	return a.Kind != "" && (a.Kind != optypes.ActorPerson || a.Name != "")
}

// admitProject judges and appends one project's operations, again when
// another writer appended to the project in between.
func (l *AdmittedLog) admitProject(ctx context.Context, actor optypes.Actor, expect []workspace.Expect, ops []workspace.Op) ([]workspace.Op, error) {
	key := ops[0].Project
	for attempt := 1; ; attempt++ {
		head, err := l.SubjectHead(ctx, key, "")
		if err != nil {
			return nil, err
		}
		newest, err := l.NewestOpID(ctx)
		if err != nil {
			return nil, err
		}
		batch := make([]workspace.Op, len(ops))
		now := time.Now().UTC()
		for i, op := range ops {
			if op.ID == "" {
				op.ID = workspace.NewOpID(now, newest)
				// A machine that pulls the write from a remote that does not
				// govern what it holds judges it by who appended it here
				// (projector.JudgePulled). An operation that arrives with an
				// id was read from another log and keeps what it records.
				if op, err = projector.Attribute(op, actor); err != nil {
					return nil, err
				}
			}
			newest = max(newest, op.ID)
			batch[i] = op
		}
		tx := &localLogTx{log: l, key: key, head: head, expect: expect, newest: newest, context: carriesContext(batch)}
		follows, err := l.follows(ctx)
		if err != nil {
			return nil, err
		}
		if follows {
			err = tx.Put(ctx, contextop.Admission{Ops: batch})
		} else {
			_, err = contextop.Admit(ctx, tx, contextop.LocalPrincipal(actor), contextop.AdmitProject{
				Key: key,
				SettingNames: func(ctx context.Context, op workspace.Op) ([]string, error) {
					return projector.SettingNames(ctx, l, op)
				},
				Answer: true,
			}, batch)
		}
		var moved *workspace.HeadMovedError
		if errors.As(err, &moved) && moved.Subject == "" && moved.Project == key && attempt < admitAttempts {
			continue
		}
		if err != nil {
			return nil, err
		}
		return tx.result(batch), nil
	}
}

// localLogTx is one project's log in a checkout, as Admit reads and writes
// it (contextop.LogTx). The write is conditional on the project's log not
// having moved since it was read, which stands in for the transaction a
// venue's store holds.
type localLogTx struct {
	log     *AdmittedLog
	key     workspace.ProjectKey
	head    int64
	expect  []workspace.Expect
	newest  string
	written map[string]workspace.Op
	// context reports that the append holds a context operation, whose
	// judgement reads the operations it acts on.
	context bool
}

// carriesContext reports whether ops hold a context operation.
func carriesContext(ops []workspace.Op) bool {
	for _, op := range ops {
		if strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			return true
		}
	}
	return false
}

// Select implements contextop.LogTx. Admission reads the operations a
// context operation can act on, which are the context operations and the
// verdicts on them. A store write names none and arrives with an id minted
// for it, so an append of store writes alone reads nothing: a content edit
// costs no read of the log.
func (t *localLogTx) Select(ctx context.Context) ([]workspace.Op, error) {
	if !t.context {
		return nil, nil
	}
	var out []workspace.Op
	for _, prefix := range []string{contextop.OpKindPrefix, workspace.OpGateVerdict} {
		ops, err := t.log.Select(ctx, workspace.OpQuery{Project: t.key, KindPrefix: prefix})
		if err != nil {
			return nil, err
		}
		out = append(out, ops...)
	}
	return out, nil
}

// Put implements contextop.LogTx: the operations, and a verdict naming those
// kept as suggestions and those reinstated.
func (t *localLogTx) Put(ctx context.Context, a contextop.Admission) error {
	ops := append([]workspace.Op(nil), a.Ops...)
	if len(a.Demoted) > 0 || len(a.Reinstated) > 0 {
		verdict, err := workspace.GateVerdictOf(t.key, time.Now(), a.Demoted, a.Reinstated)
		if err != nil {
			return err
		}
		verdict.ID = workspace.NewOpID(time.Now(), t.newest)
		ops = append(ops, verdict)
	}
	if len(ops) == 0 {
		return nil
	}
	expect := append(append([]workspace.Expect(nil), t.expect...), workspace.Expect{Project: t.key, Head: t.head})
	written, err := t.log.Workspace.RecordIf(ctx, expect, ops...)
	if err != nil {
		return err
	}
	t.written = make(map[string]workspace.Op, len(written))
	for i, op := range written {
		t.written[ops[i].ID] = op
	}
	return nil
}

// result returns each operation of batch as the log holds it.
func (t *localLogTx) result(batch []workspace.Op) []workspace.Op {
	out := make([]workspace.Op, len(batch))
	for i, op := range batch {
		if w, ok := t.written[op.ID]; ok {
			out[i] = w
		} else {
			out[i] = op
		}
	}
	return out
}
