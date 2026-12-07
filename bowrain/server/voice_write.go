package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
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
			log := s.voiceLog(wsID, cs)
			gate := s.workspaceGate(wsID)
			if log.GateOn != nil {
				gate = log.GateOn(tx)
			}
			ledger := &workspaceVoiceLedger{wsID: wsID, reads: cs.LedgerReadsOn(tx),
				put: func(ctx context.Context, projectID string, pushedBy platstore.Pusher, obj platstore.ContextObject) error {
					_, err := applier.PutContextObjects(ctx, projectID, pushedBy, []platstore.ContextObject{obj})
					return err
				},
				judge: func(ctx context.Context, projectID string, opIDs []string) error {
					_, err := termslog.RecordVerdicts(ctx, tx, gate, projectID, opIDs)
					return err
				},
				log: log, voice: voice}
			var err error
			res, err = voicewrite.Apply(ctx, voice, ledger, w)
			return err
		})
		return res, err
	}
	var ledger voicewrite.Ledger
	if hasLedger {
		ledger = &workspaceVoiceLedger{wsID: wsID, reads: pooledLedgerReads{ContentStore: s.ContentStore, ContextObjectStore: objects},
			put: func(ctx context.Context, projectID string, pushedBy platstore.Pusher, obj platstore.ContextObject) error {
				return objects.PutContextObjects(ctx, projectID, pushedBy, []platstore.ContextObject{obj})
			}}
		// The logs live in PostgreSQL apart from the voice rows: the verdict
		// is recorded right after the operations, on the content store.
		if cs, ok := postgresContentStore(s.ContentStore); ok {
			gate := s.workspaceGate(wsID)
			ledger.(*workspaceVoiceLedger).judge = func(ctx context.Context, projectID string, opIDs []string) error {
				_, err := termslog.RecordVerdicts(ctx, cs.DB(), gate, projectID, opIDs)
				return err
			}
		}
	}
	return voicewrite.Apply(ctx, s.voiceIn(wsID), ledger, w)
}

// voiceLog is the voice read model of a workspace, over the logs the content
// store holds.
func (s *Server) voiceLog(wsID string, cs *bstore.PostgresStore) *voicelog.Log {
	l := &voicelog.Log{WorkspaceID: wsID, Content: cs, Gate: s.workspaceGate(wsID)}
	if as, ok := s.AuthStore.(*auth.PostgresAuthStore); ok && as.DB() == cs.DB() {
		l.GateOn = func(q storage.Runner) *termslog.Gate {
			bound := as.Bind(q)
			return &termslog.Gate{
				Project:   termslog.MemberPermissions(bound, wsID),
				Workspace: termslog.WorkspaceRolePermissions(bound, wsID),
			}
		}
	}
	return l
}

// workspaceGate is the review gate of a workspace: each member's permissions
// on a project, and on the workspace for a widening.
func (s *Server) workspaceGate(wsID string) *termslog.Gate {
	if s.AuthStore == nil {
		return &termslog.Gate{Unguarded: true}
	}
	return &termslog.Gate{
		Project:   termslog.MemberPermissions(s.AuthStore, wsID),
		Workspace: termslog.WorkspaceRolePermissions(s.AuthStore, wsID),
	}
}

// backfillJudgements judges every operation the logs hold that no judgement
// names (termslog.BackfillJudgements). A failure is logged; the operations
// it left stand as suggestions until the next start.
func (s *Server) backfillJudgements() {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := termslog.BackfillJudgements(ctx, cs.DB(), s.workspaceGate); err != nil {
		slog.Error("judge the operations accepted before judgements were recorded", "error", err)
	}
}

// resetUnmarkedRows rebuilds the terms and voice rows of each workspace whose
// logs keep objects stored under the server's writer name with no server
// mark (UnmarkedServerWorkspaces): written before the server marked its own,
// or forged by a claim token's push, and nothing tells them apart. Those
// objects are never admitted, so the rows are rebuilt from the admitted,
// judged operations alone and a row no such operation accounts for is
// dropped (termslog.Log.Reset, voicelog.Log.Reset). Nothing is re-recorded
// under the server's mark. Run after backfillJudgements, so every member's
// operation is judged first. A workspace already reset drops nothing. A
// failure is logged and leaves that workspace's rows as they are.
func (s *Server) resetUnmarkedRows() {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	workspaces, err := cs.UnmarkedServerWorkspaces(ctx)
	if err != nil {
		slog.Error("list the workspaces holding unmarked server objects", "error", err)
		return
	}
	for _, wsID := range workspaces {
		if slug := s.workspaceSlug(ctx, "", wsID); slug != "" {
			if tb, rec, ok, err := s.workspaceTermsLog(ctx, slug); err != nil {
				slog.Error("rebuild the terms rows from admitted operations", "workspace", wsID, "error", err)
			} else if ok {
				dropped, err := rec.Reset(ctx, tb)
				if err != nil {
					slog.Error("rebuild the terms rows from admitted operations", "workspace", wsID, "error", err)
				} else if dropped > 0 {
					slog.Warn("dropped terms rows no admitted operation accounts for", "workspace", wsID, "concepts", dropped)
				}
			}
		}
		vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
		if !vok || vs.DB() != cs.DB() {
			continue
		}
		dropped, err := s.voiceLog(wsID, cs).Reset(ctx, vs)
		if err != nil {
			slog.Error("rebuild the voice rows from admitted operations", "workspace", wsID, "error", err)
		} else if dropped > 0 {
			slog.Warn("dropped voice rows no admitted operation accounts for", "workspace", wsID, "profiles", dropped)
		}
	}
}

// seedLegacyVoice moves the voice profiles a server kept under server ids,
// before profile ids were name slugs, into its projects' logs and its rows
// under slug ids (voicelog.SeedAll). A failure is logged and leaves the
// legacy rows for the next start or a rebuild.
func (s *Server) seedLegacyVoice() {
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if !vok || !cok || vs.DB() != cs.DB() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := voicelog.SeedAll(ctx, vs, cs, s.workspaceGate); err != nil {
		slog.Error("seed the voice profiles kept under server ids", "error", err)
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
	put   func(ctx context.Context, projectID string, pushedBy platstore.Pusher, obj platstore.ContextObject) error
	// judge records the review gate's verdict on the operations a write
	// stored in a project (termslog.RecordVerdicts).
	judge func(ctx context.Context, projectID string, opIDs []string) error
	// log and voice, when set, keep the workspace's voice rows as a read
	// model of the logs, on the write's transaction (voicewrite.Projection).
	log   *voicelog.Log
	voice *platvoice.PostgresVoiceStore
}

var _ voicewrite.Projection = (*workspaceVoiceLedger)(nil)

// Projected implements voicewrite.Projection.
func (l *workspaceVoiceLedger) Projected(ctx context.Context) (bool, error) {
	if l.log == nil || l.voice == nil {
		return false, nil
	}
	return l.log.Projected(ctx, l.voice.Runner())
}

// Lock implements voicewrite.Projection.
func (l *workspaceVoiceLedger) Lock(ctx context.Context) error { return l.voice.Lock(ctx) }

// Materialize implements voicewrite.Projection.
func (l *workspaceVoiceLedger) Materialize(ctx context.Context) error {
	return l.log.Materialize(ctx, l.voice)
}

// voiceLedgerReads is what the ledger of a voice write reads.
type voiceLedgerReads interface {
	ListProjects(ctx context.Context) ([]*platstore.Project, error)
	ContextKey(ctx context.Context, projectID string) (string, error)
	voicewrite.ContextObjectReader
}

// pooledLedgerReads is the ledger reads through the pool, for a write that
// runs in no transaction of its own.
type pooledLedgerReads struct {
	platstore.ContentStore
	platstore.ContextObjectStore
}

// ListProjects resolves the method both embedded stores could offer.
func (r pooledLedgerReads) ListProjects(ctx context.Context) ([]*platstore.Project, error) {
	return r.ContentStore.ListProjects(ctx)
}

var _ voicewrite.Ledger = (*workspaceVoiceLedger)(nil)

// Projects implements voicewrite.Ledger.
func (l *workspaceVoiceLedger) Projects(ctx context.Context) ([]voicewrite.Project, error) {
	if l.wsID == "" {
		return nil, nil
	}
	projects, err := l.reads.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	var out []voicewrite.Project
	for _, p := range projects {
		if p == nil || p.WorkspaceID != l.wsID {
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

// Put implements voicewrite.Ledger.
func (l *workspaceVoiceLedger) Put(ctx context.Context, projectID string, pushedBy platstore.Pusher, obj platstore.ContextObject) error {
	return l.put(ctx, projectID, pushedBy, obj)
}

var _ voicewrite.Judger = (*workspaceVoiceLedger)(nil)

// Judge implements voicewrite.Judger: the review gate judges the write once,
// on the write's transaction, and records what it refuses.
func (l *workspaceVoiceLedger) Judge(ctx context.Context, projectID string, opIDs []string) error {
	if l.judge == nil {
		return nil
	}
	return l.judge(ctx, projectID, opIDs)
}
