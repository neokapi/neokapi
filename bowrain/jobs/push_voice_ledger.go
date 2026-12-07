package jobs

import (
	"context"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/workspace"
)

// contextObjectPutter stores ledger segments on a push's transaction.
type contextObjectPutter interface {
	PutContextObjects(ctx context.Context, projectID string, pushedBy store.Pusher, batch []store.ContextObject) (int, error)
}

// pushVoiceLedger records a push's voice profile writes in the pushed
// project's ledger, on the push's transaction (voicewrite.Ledger).
//
// The push's own ledger objects are stored after the collections are
// reconciled, so an operation the client recorded for a voice profile write
// is looked for among them as well as in what the project already holds.
type pushVoiceLedger struct {
	tx      contextObjectPutter
	held    voicewrite.ContextObjectReader
	project voicewrite.Project
	pushed  []store.ContextObject
	// pusher is the member whose push carries pushed, and the tool when a
	// tool token made the push.
	pusher store.Pusher
	// log and voice, when set, keep the workspace's voice rows as a read
	// model of the logs, on the push's transaction (voicewrite.Projection).
	log   *voicelog.Log
	voice *voicepg.PostgresVoiceStore
	// verdicts records the review gate's verdict on the operations a write
	// stored, on the push's transaction (PushStores.Verdicts).
	verdicts func(ctx context.Context, projectID string, fresh []string) error
}

var _ voicewrite.Projection = (*pushVoiceLedger)(nil)
var _ voicewrite.Judger = (*pushVoiceLedger)(nil)

// Judge implements voicewrite.Judger.
func (l *pushVoiceLedger) Judge(ctx context.Context, projectID string, opIDs []string) error {
	if l.verdicts == nil {
		return nil
	}
	return l.verdicts(ctx, projectID, opIDs)
}

// bindProjection binds the voice read model of the pushed project's
// workspace, and the review gate that judges the writes, when the push's
// stores offer them.
func (l *pushVoiceLedger) bindProjection(st PushStores, workspaceID string) {
	if st.Verdicts != nil {
		l.verdicts = func(ctx context.Context, projectID string, fresh []string) error {
			return st.Verdicts(ctx, projectID, workspaceID, fresh)
		}
	}
	vs, ok := st.Voice.(*voicepg.PostgresVoiceStore)
	if !ok || st.VoiceLog == nil || workspaceID == "" {
		return
	}
	l.log = st.VoiceLog(workspaceID)
	l.voice = vs.InWorkspace(workspaceID)
}

// Projected implements voicewrite.Projection.
func (l *pushVoiceLedger) Projected(ctx context.Context) (bool, error) {
	if l.log == nil {
		return false, nil
	}
	return l.log.Projected(ctx, l.voice.Runner())
}

// Lock implements voicewrite.Projection.
func (l *pushVoiceLedger) Lock(ctx context.Context) error { return l.voice.Lock(ctx) }

// Materialize implements voicewrite.Projection.
func (l *pushVoiceLedger) Materialize(ctx context.Context) error {
	return l.log.Materialize(ctx, l.voice)
}

// materialize brings the workspace's voice rows to its logs once the push's
// own ledger objects are stored, when they are a read model of the logs.
func (l *pushVoiceLedger) materialize(ctx context.Context) error {
	projected, err := l.Projected(ctx)
	if err != nil || !projected {
		return err
	}
	if err := l.Lock(ctx); err != nil {
		return err
	}
	return l.Materialize(ctx)
}

// pusherOf is the stamp of what a push job stores for the member userID: the
// stamp of the principal the job's context carries when it is that member's
// (principal.WithContext), and otherwise the member, with the tool the job's
// context carries when a tool token made the push (platev.WithTool), or the
// claim token when one made it (withClaim). It never carries the server's
// mark: what a push stores is the pusher's.
func pusherOf(ctx context.Context, userID string) store.Pusher {
	if pr, ok := principal.FromContext(ctx); ok && pr.UserID == userID {
		return pr.Pusher()
	}
	p := store.Pusher{UserID: userID}
	if t, ok := platev.ToolFromContext(ctx); ok {
		p.Tool, p.TokenID = t.Name, t.TokenID
	}
	if userID == "" {
		p.Claim = claimOf(ctx)
	}
	return p
}

type claimKey struct{}

// withClaim returns ctx naming the unclaimed project whose claim token made
// the push the job applies.
func withClaim(ctx context.Context, projectID string) context.Context {
	if projectID == "" {
		return ctx
	}
	return context.WithValue(ctx, claimKey{}, projectID)
}

// claimOf is the claim withClaim named, empty for a member's push.
func claimOf(ctx context.Context) string {
	id, _ := ctx.Value(claimKey{}).(string)
	return id
}

var _ voicewrite.Ledger = (*pushVoiceLedger)(nil)

// newPushVoiceLedger is the ledger a push records its voice profile writes
// in: the project's, under the key the push binds or the key the project's
// context is already bound to. A project with neither holds no ledger, and
// the writes are recorded nowhere.
func newPushVoiceLedger(ctx context.Context, deps *WorkerDeps, tx contextObjectPutter, projectID, pusher string, l pushLedger) *pushVoiceLedger {
	out := &pushVoiceLedger{tx: tx, pusher: pusherOf(ctx, pusher), project: voicewrite.Project{ID: projectID, Key: workspace.ProjectKey(l.Key)}}
	// The ledger is read on the push's own transaction where it offers the
	// reads, so a push holding locks never waits on the pool for a second
	// connection.
	type keyedReader interface {
		voicewrite.ContextObjectReader
		ContextKey(ctx context.Context, projectID string) (string, error)
	}
	var reads keyedReader
	if onTx, ok := tx.(interface{ LedgerReads() bstore.LedgerReads }); ok {
		reads = onTx.LedgerReads()
	} else if objects, ok := store.ContextObjects(deps.ContentStore); ok {
		reads = objects
	}
	if reads != nil {
		out.held = reads
		if out.project.Key == "" {
			if key, err := reads.ContextKey(ctx, projectID); err == nil {
				out.project.Key = workspace.ProjectKey(key)
			}
		}
	}
	for _, obj := range l.Objects {
		out.pushed = append(out.pushed, store.ContextObject{Name: obj.Name, Data: obj.Data})
	}
	return out
}

// Projects implements voicewrite.Ledger.
func (l *pushVoiceLedger) Projects(context.Context) ([]voicewrite.Project, error) {
	if l.project.Key == "" {
		return nil, nil
	}
	return []voicewrite.Project{l.project}, nil
}

// Find implements voicewrite.Ledger: the push carries the operation, pushed
// by the pusher, or the project held it before the push.
func (l *pushVoiceLedger) Find(ctx context.Context, p voicewrite.Project, opID string) (voicewrite.HeldOp, bool, error) {
	if held, ok := voicewrite.FindIn(l.pushed, p.Key, opID); ok {
		held.PushedBy = l.pusher
		return held, true, nil
	}
	if l.held == nil {
		return voicewrite.HeldOp{}, false, nil
	}
	return voicewrite.FindStored(ctx, l.held, p, opID)
}

// Put implements voicewrite.Ledger.
func (l *pushVoiceLedger) Put(ctx context.Context, projectID string, pushedBy store.Pusher, obj store.ContextObject) error {
	_, err := l.tx.PutContextObjects(ctx, projectID, pushedBy, []store.ContextObject{obj})
	return err
}
