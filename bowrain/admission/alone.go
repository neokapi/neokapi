package admission

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A change to a governed rule waits until another member approves it. Where
// nobody else could, waiting asks the owner of the workspace to approve their
// own decision. So what the owner decided takes effect at once then, and the
// server records that nobody else could approve it (workspace.VerdictAlone).
//
// The question is asked of each change, when it is admitted: once a second
// member may approve a change like it, the next one waits. What is in force
// stays in force.

// Others lists the members of a workspace besides owner who may decide something
// in it or in one of its projects, as tx sees them (DecidingPermissions). What
// each may decide is asked of the thing to decide (AskOthers). owns is false when
// owner does not own the workspace. Without tx it reads on a connection of its
// own.
type Others func(ctx context.Context, tx platstore.ContextTx, workspaceID, owner string) (others []principal.Member, owns bool, err error)

// DecidingPermissions are the permissions of which a member needs one to decide
// anything about the terms, the voices or the content memory.
const DecidingPermissions = platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory

// OthersIn is Others over the members that the store on returns for a
// transaction holds. An append that asks holds the workspace's lock, so the
// store reads on that transaction.
func OthersIn(on func(tx platstore.ContextTx) principal.MemberStore) Others {
	return func(ctx context.Context, tx platstore.ContextTx, workspaceID, owner string) ([]principal.Member, bool, error) {
		return principal.Others(ctx, on(tx), workspaceID, owner, DecidingPermissions)
	}
}

// ReadOnce is others with its first answer for a member kept, for a caller that
// asks about many items at one time.
func ReadOnce(others Others) Others {
	if others == nil {
		return nil
	}
	type answer struct {
		members []principal.Member
		owns    bool
		err     error
	}
	read := map[[2]string]answer{}
	return func(ctx context.Context, tx platstore.ContextTx, workspaceID, owner string) ([]principal.Member, bool, error) {
		of := [2]string{workspaceID, owner}
		a, ok := read[of]
		if !ok {
			a.members, a.owns, a.err = others(ctx, tx, workspaceID, owner)
			read[of] = a
		}
		return a.members, a.owns, a.err
	}
}

// OthersMay is what the reviewers of a workspace besides its owner may approve
// of one change.
type OthersMay struct {
	// Whole reports one who may approve all of it, and Edits for each edit
	// whether one may approve that.
	Whole bool
	Edits []bool
}

// Nothing reports that no other reviewer may approve any edit, which is when
// the owner of the workspace answers for their own work.
func (o OthersMay) Nothing() bool { return !o.Whole && !slices.Contains(o.Edits, true) }

// AskOthers answers for each of n changes what the reviewers of a workspace
// besides owner may approve, where may is what one of them may do about each
// edit of each change. owns is false, and nothing is asked, for anybody who
// does not own the workspace.
//
// It fails closed: when the members, or the rights of one, cannot be read,
// somebody else is taken to be able to approve everything.
func AskOthers(ctx context.Context, others Others, tx platstore.ContextTx, workspaceID, owner string, n int, may func(ctx context.Context, member principal.Member) ([][]bool, error)) (out []OthersMay, owns bool) {
	out = make([]OthersMay, n)
	if others == nil || workspaceID == "" || owner == "" {
		return out, false
	}
	everything := func(member string, err error) []OthersMay {
		slog.WarnContext(ctx, "cannot read what the other reviewers may approve, so the owner does not decide alone",
			"workspace_id", workspaceID, "user_id", member, "error", err)
		for i := range out {
			out[i].Whole = true
		}
		return out
	}
	members, owns, err := others(ctx, tx, workspaceID, owner)
	if err != nil {
		return everything("", err), owns
	}
	if !owns {
		return out, false
	}
	for _, member := range members {
		answers, err := may(ctx, member)
		if err != nil {
			return everything(member.UserID, err), true
		}
		for i, edits := range answers {
			out[i].Whole = out[i].Whole || !slices.Contains(edits, false)
			if out[i].Edits == nil {
				out[i].Edits = make([]bool, len(edits))
			}
			for j, one := range edits {
				out[i].Edits[j] = out[i].Edits[j] || one
			}
		}
		if !slices.ContainsFunc(out, func(o OthersMay) bool { return !o.Whole }) {
			break
		}
	}
	return out, true
}

// ByAPerson reports an operation that a person decided, as its writer
// recorded. kapi names the actor of every write it records, and an MCP client
// or a session under an agent as an agent, so an operation that names nobody
// counts as no person's. A person who worked in an agent's shell is not told
// from the agent.
func ByAPerson(op workspace.Op) bool {
	actor := contextop.PayloadActor(op)
	return actor.Kind == optypes.ActorPerson && actor.AgentHost == ""
}

// decidesAlone returns the operations of a push, among those that wait, that p
// decides without another member: p owns the workspace, a person decided them, p
// may approve them, and no other member may approve one of them. An answer and
// the write of the terms that carries it out are decided together.
func (l *logTx) decidesAlone(ctx context.Context, p principal.Principal, entries []Entry, logs []ProjectLog, waits map[string]string) (map[string]bool, error) {
	var ask []workspace.Op
	for _, op := range l.batch.Ops {
		if waits[op.ID] != "" && ByAPerson(op) {
			ask = append(ask, op)
		}
	}
	if len(ask) == 0 || p.Kind != principal.Person {
		return nil, nil
	}
	mine, err := l.mayPutInForce(ctx, p, entries, ask)
	if err != nil {
		return nil, err
	}
	ask = slices.DeleteFunc(ask, func(op workspace.Op) bool { return !mine[op.ID] })
	if len(ask) == 0 {
		return nil, nil
	}
	theirs, owns := AskOthers(ctx, l.batch.Others, l.tx, p.WorkspaceID, p.UserID, len(ask), func(ctx context.Context, member principal.Member) ([][]bool, error) {
		other, err := l.member(ctx, member)
		if err != nil {
			return nil, err
		}
		may, err := l.mayPutInForce(ctx, other, entries, ask)
		if err != nil {
			return nil, err
		}
		out := make([][]bool, len(ask))
		for i, op := range ask {
			out[i] = []bool{may[op.ID]}
		}
		return out, nil
	})
	if !owns {
		return nil, nil
	}
	alone := map[string]bool{}
	for i, op := range ask {
		if theirs[i].Nothing() {
			alone[op.ID] = true
		}
	}
	return alone, l.keepTogether(ctx, logs, waits, alone)
}

// member is another member's principal in the project, with what they hold on
// each project of the workspace whose log a write can land in.
func (l *logTx) member(ctx context.Context, m principal.Member) (principal.Principal, error) {
	p, err := m.At(l.project.ID)
	if err != nil {
		return p, err
	}
	bound, err := l.tx.WorkspaceProjects(ctx, l.project.ID)
	if err != nil {
		return p, err
	}
	ids := make([]string, 0, len(bound))
	for _, b := range bound {
		ids = append(ids, b.ID)
	}
	return p.InProjects(ids, m.At)
}

// mayPutInForce answers which of ops, operations of this append, p could put in
// force: admission would let each take effect had p sent the append, and p
// reviews wherever it lands.
func (l *logTx) mayPutInForce(ctx context.Context, p principal.Principal, entries []Entry, ops []workspace.Op) (map[string]bool, error) {
	out := map[string]bool{}
	if !p.At(l.project.ID).Has(ReviewPermission) {
		return out, nil
	}
	reading, err := l.logs.read(ctx, l.project)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]workspace.Op, len(entries)+len(l.batch.Ops))
	for _, e := range entries {
		byID[e.Op.ID] = e.Op
	}
	for _, op := range l.batch.Ops {
		byID[op.ID] = op
	}
	asked := map[string]bool{}
	for _, op := range ops {
		asked[op.ID] = true
	}
	// Where an operation lands depends on what the ones before it put, so the
	// whole append is read in its order.
	hold := &holder{logs: l.logs, reading: reading, project: l.project, p: p, byID: byID, batch: &logTx{
		tx: l.tx, project: l.project, pusher: l.pusher, batch: l.batch, logs: l.logs, limited: p.Limited(),
		canRead: l.canRead, history: l.history, kinds: l.kinds,
	}}
	for _, op := range l.batch.Ops {
		may, _, err := hold.may(ctx, []workspace.Op{op})
		if err != nil {
			return nil, err
		}
		if may && asked[op.ID] {
			out[op.ID] = true
		}
	}
	return out, nil
}

// keepTogether takes out of alone an answer whose write of the terms waits, and
// a write whose answer does: a rule and the terms that carry it out come into
// force together. An answer that came without its write waits too, since the
// approval of an answer writes its terms (carryRelease). waits are the operations
// that would wait.
func (l *logTx) keepTogether(ctx context.Context, logs []ProjectLog, waits map[string]string, alone map[string]bool) error {
	ix, err := newIndex(ctx, logs)
	if err != nil {
		return err
	}
	about := map[string][]string{}
	apart, err := l.withoutTerms(ctx, logs, waits, alone)
	if err != nil {
		return err
	}
	for _, op := range l.batch.Ops {
		if !maySteer(op.Kind) || op.Kind == workspace.OpForgetProject {
			continue
		}
		t, err := ix.touches(ctx, op)
		if err != nil {
			return err
		}
		rules := slices.Collect(maps.Keys(t.subjects))
		if t.cause != "" {
			rules = append(rules, t.cause)
		}
		for _, rule := range rules {
			about[rule] = append(about[rule], op.ID)
			apart[rule] = apart[rule] || waits[op.ID] != "" && !alone[op.ID]
		}
	}
	for rule, ids := range about {
		if apart[rule] {
			for _, id := range ids {
				delete(alone, id)
			}
		}
	}
	return nil
}

// withoutTerms names the rules that the operations of alone decide and that the
// terms would not say, had the append taken effect as alone has it.
func (l *logTx) withoutTerms(ctx context.Context, logs []ProjectLog, waits map[string]string, alone map[string]bool) (map[string]bool, error) {
	missing := map[string]bool{}
	var ops []workspace.Op
	for _, op := range l.batch.Ops {
		if waits[op.ID] == "" || alone[op.ID] {
			ops = append(ops, op)
		}
	}
	if !slices.ContainsFunc(ops, func(op workspace.Op) bool { return alone[op.ID] && decidesRules(op) }) {
		return missing, nil
	}
	c, err := newCarrier(ctx, l.tx, logs, nil)
	if err != nil {
		return nil, err
	}
	writes, err := c.writes(ctx, ops)
	if _, refused := errors.AsType[*contextop.AdmitError](err); refused {
		// The terms cannot hold one of them, which its approval says.
		clear(alone)
		return missing, nil
	}
	if err != nil {
		return nil, err
	}
	for _, op := range writes {
		origin, err := projector.OriginOf(op)
		if err != nil {
			return nil, err
		}
		missing[origin.Cause] = true
	}
	return missing, nil
}
