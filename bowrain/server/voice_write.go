package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// writeVoiceProfile writes a workspace voice profile and records the write
// on the context ledger of every project in the workspace whose context is
// bound (voicewrite.Apply). Every server surface that writes a voice profile
// calls it; a push writes through the same function in the worker.
//
// Where the voice store and the content store, which holds the ledger's
// segments, share one database, the profile and its record are written in
// one transaction. Otherwise voicewrite.Apply writes the profile first and
// the record after it: a record that fails then leaves a write with no
// author and returns the error, where the other order could leave a record
// of a write that never happened.
func (s *Server) writeVoiceProfile(ctx context.Context, wsID string, w voicewrite.Write) (voicewrite.Result, error) {
	who, err := s.voicePrincipal(ctx, w)
	if err != nil {
		return voicewrite.Result{}, err
	}
	objects, hasLedger := s.contextObjects()
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if hasLedger && vok && cok && vs.DB() == cs.DB() {
		var res voicewrite.Result
		err := vs.DB().Transition(ctx, func(tx storage.Runner) error {
			applier := cs.Bind(tx)
			voice := vs.Bind(tx).InWorkspace(wsID)
			// Every read the write makes runs on this transaction, never a
			// second pooled connection.
			ledger := &workspaceVoiceLedger{wsID: wsID, reads: cs.LedgerReadsOn(tx), principal: who, everywhere: s.judgedEverywhere,
				admit: func(ctx context.Context, p principal.Principal, parts []admission.Part) error {
					_, err := admission.AdmitAnswer(ctx, applier.ContextTx(), p, parts)
					return err
				},
				log: s.voiceLog(wsID, cs), voice: voice}
			var err error
			res, err = voicewrite.Apply(ctx, voice, ledger, w)
			return err
		})
		return res, err
	}
	var ledger voicewrite.Ledger
	if hasLedger {
		// The logs live apart from the voice rows: the record is admitted on
		// a transaction of the content store's own, after the row.
		txs, ok := platstore.ContextTxs(s.ContentStore)
		if !ok {
			return voicewrite.Result{}, errNoContextTx
		}
		ledger = &workspaceVoiceLedger{wsID: wsID, reads: pooledLedgerReads{ContentStore: s.ContentStore, ContextObjectStore: objects}, principal: who, everywhere: s.judgedEverywhere,
			admit: func(ctx context.Context, p principal.Principal, parts []admission.Part) error {
				return txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
					_, err := admission.AdmitAnswer(ctx, tx, p, parts)
					return err
				})
			}}
	}
	return voicewrite.Apply(ctx, s.voiceIn(wsID), ledger, w)
}

// voiceLog is the voice read model of a workspace, over the logs the content
// store holds.
func (s *Server) voiceLog(wsID string, cs *bstore.PostgresStore) *voicelog.Log {
	return &voicelog.Log{WorkspaceID: wsID, Content: cs}
}

// resetUnmarkedRows rebuilds the terms and voice rows of each workspace whose
// logs keep objects under the server's writer name that no reader admits
// (UntrustedServerWorkspaces): stored with no server mark before the server
// marked its own, forged by a claim token's push, or seeds of rows the server
// recorded on its own account before it stopped seeding. Those objects are
// never admitted, so the rows are rebuilt from the admitted,
// judged operations alone and a row no such operation accounts for is
// dropped (termslog.Log.MaterializeStore, voicelog.Log.MaterializeStore).
// Nothing is recorded in the logs. A workspace already rebuilt drops nothing.
// A failure is logged and leaves that workspace's rows as they are.
func (s *Server) resetUnmarkedRows() {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	workspaces, err := cs.UntrustedServerWorkspaces(ctx)
	if err != nil {
		slog.Error("list the workspaces holding untrusted server objects", "error", err)
		return
	}
	for _, wsID := range workspaces {
		s.materializeWorkspaceLogs(ctx, wsID)
	}
}

// materializeVoice brings a workspace's voice rows to what its projects' logs
// fold to, after something was recorded straight in a log (a push, a review
// decision). A deployment whose voice store and logs do not share a database
// does nothing.
func (s *Server) materializeVoice(ctx context.Context, wsID string) error {
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if !vok || !cok || vs.DB() != cs.DB() || wsID == "" {
		return nil
	}
	return s.voiceLog(wsID, cs).MaterializeStore(ctx, vs)
}

// voiceIn is the voice store reading and writing the profiles of one
// workspace. A profile id is its name slug, unique only within a workspace.
func (s *Server) voiceIn(wsID string) coreprofile.Store {
	return platvoice.In(s.VoiceStore, wsID)
}

// projectVoice is the voice store of a project's workspace. A project that
// cannot be read gets a store that names no workspace, which finds no profile.
func (s *Server) projectVoice(ctx context.Context, projectID string) coreprofile.Store {
	wsID := ""
	if s.ContentStore != nil {
		if p, err := s.ContentStore.GetProject(ctx, projectID); err == nil && p != nil {
			wsID = p.WorkspaceID
		}
	}
	return s.voiceIn(wsID)
}

// voiceHeld reports whether the workspace of projectID holds a voice profile
// under id (bowsync.VoiceHeld). Without a voice store nothing can be checked,
// and every id counts as held.
func (s *Server) voiceHeld(ctx context.Context, projectID, id string) (bool, error) {
	if s.VoiceStore == nil {
		return true, nil
	}
	p, err := s.projectVoice(ctx, projectID).GetProfile(ctx, id)
	switch {
	case errors.Is(err, platvoice.ErrProfileNotFound), errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	return p != nil, nil
}

// requestVoice is the voice store of the workspace a request addresses.
func (s *Server) requestVoice(c *echo.Context) coreprofile.Store {
	wsID, _ := c.Get("workspace_id").(string)
	return s.voiceIn(wsID)
}

// memberVoiceWrite is a write of a voice profile by the actor a request acts
// as: a signed-in member, or a tool under a member's tool token.
func memberVoiceWrite(a requestActor, before, after *coreprofile.VoiceProfile, note string) voicewrite.Write {
	return memberVoiceUpdate(a, before, after, "", note)
}

// memberVoiceUpdate is memberVoiceWrite for an update based on revision base.
func memberVoiceUpdate(a requestActor, before, after *coreprofile.VoiceProfile, base, note string) voicewrite.Write {
	if after != nil {
		after.UpdatedBy = a.UserID
	}
	return voicewrite.Write{
		Before:   before,
		After:    after,
		Base:     base,
		Actor:    a.contextActor(),
		PushedBy: a.pusher(),
		Note:     note,
	}
}

// postgresContentStore finds the PostgreSQL content store behind a content
// store, looking through any decorator that names what it wraps.
func postgresContentStore(cs platstore.ContentStore) (*bstore.PostgresStore, bool) {
	for cs != nil {
		if pg, ok := cs.(*bstore.PostgresStore); ok {
			return pg, true
		}
		inner, ok := cs.(interface{ Unwrap() platstore.ContentStore })
		if !ok {
			return nil, false
		}
		cs = inner.Unwrap()
	}
	return nil, false
}

// workspaceVoiceLedger records a voice profile write in the ledger of every
// project of a workspace whose context is bound to a project key. A voice
// profile belongs to the workspace, so each project that may bind it holds
// the record of who wrote it.
type workspaceVoiceLedger struct {
	wsID  string
	reads voiceLedgerReads
	// principal is who writes, and admit stores a write's segments through
	// admission (admission.AdmitAnswer).
	principal principal.Principal
	admit     func(ctx context.Context, p principal.Principal, parts []admission.Part) error
	// everywhere refuses a principal that was not resolved in each of the
	// projects (Server.judgedEverywhere).
	everywhere func(p principal.Principal, projects []voicewrite.Project) error
	// log and voice, when set, keep the workspace's voice rows as a read
	// model of the logs, on the write's transaction (voicewrite.Projection).
	log   *voicelog.Log
	voice *platvoice.PostgresVoiceStore
}

var _ voicewrite.Projection = (*workspaceVoiceLedger)(nil)

// ReadModel implements voicewrite.Projection.
func (l *workspaceVoiceLedger) ReadModel() bool { return l.log != nil && l.voice != nil }

// Lock implements voicewrite.Projection.
func (l *workspaceVoiceLedger) Lock(ctx context.Context) error { return l.voice.Lock(ctx) }

// Materialize implements voicewrite.Projection.
func (l *workspaceVoiceLedger) Materialize(ctx context.Context) error {
	return l.log.Materialize(ctx, l.voice)
}

// voiceLedgerReads is what the ledger of a voice write reads.
type voiceLedgerReads interface {
	ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error)
	ContextKey(ctx context.Context, projectID string) (string, error)
	voicewrite.ContextObjectReader
}

// pooledLedgerReads is the ledger reads through the pool, for a write that
// runs in no transaction of its own.
type pooledLedgerReads struct {
	platstore.ContentStore
	platstore.ContextObjectStore
}

// ListWorkspaceProjects resolves the method both embedded stores could offer.
func (r pooledLedgerReads) ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error) {
	return r.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
}

var _ voicewrite.Ledger = (*workspaceVoiceLedger)(nil)

// Projects implements voicewrite.Ledger. It refuses a principal whose rights in
// one of the projects were not read, so a write is judged everywhere or not made.
func (l *workspaceVoiceLedger) Projects(ctx context.Context) ([]voicewrite.Project, error) {
	projects, err := l.bound(ctx)
	if err != nil {
		return nil, err
	}
	return projects, l.everywhere(l.principal, projects)
}

// bound lists the workspace's projects whose context is bound to a project key.
func (l *workspaceVoiceLedger) bound(ctx context.Context) ([]voicewrite.Project, error) {
	if l.wsID == "" {
		return nil, nil
	}
	projects, err := l.reads.ListWorkspaceProjects(ctx, l.wsID)
	if err != nil {
		return nil, err
	}
	var out []voicewrite.Project
	for _, p := range projects {
		if p == nil {
			continue
		}
		key, err := l.reads.ContextKey(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if key != "" {
			out = append(out, voicewrite.Project{ID: p.ID, Key: workspace.ProjectKey(key)})
		}
	}
	return out, nil
}

// Find implements voicewrite.Ledger.
func (l *workspaceVoiceLedger) Find(ctx context.Context, p voicewrite.Project, opID string) (voicewrite.HeldOp, bool, error) {
	return voicewrite.FindStored(ctx, l.reads, p, opID)
}

// Principal implements voicewrite.Ledger. Apply asks for it before it writes
// anything, so a principal that Projects refuses is refused here.
func (l *workspaceVoiceLedger) Principal(ctx context.Context) (principal.Principal, error) {
	_, err := l.Projects(ctx)
	return l.principal, err
}

// Admit implements voicewrite.Ledger.
func (l *workspaceVoiceLedger) Admit(ctx context.Context, p principal.Principal, parts []admission.Part) error {
	return l.admit(ctx, p, parts)
}

// voicePrincipal is the principal a voice write is judged by: the one the
// request resolved. A server with an auth store that resolved none refuses
// the write; one with no auth store judges it by unguardedPrincipal.
func (s *Server) voicePrincipal(ctx context.Context, w voicewrite.Write) (principal.Principal, error) {
	if p, ok := principal.FromContext(ctx); ok && p.UserID != "" && p.Pusher() == w.PushedBy {
		return p, nil
	}
	if s.AuthStore == nil {
		return unguardedPrincipal(requestActor{UserID: w.PushedBy.UserID, Tool: w.PushedBy.Tool, TokenID: w.PushedBy.TokenID}, ""), nil
	}
	return principal.Principal{}, errNoPrincipal
}
