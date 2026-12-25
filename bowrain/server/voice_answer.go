package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// The suggestions a project's log holds that a person is asked about, and
// answering the ones that edit a voice (core/rulesview/waiting.go).

// errVoiceApart is an accepted edit on a server that keeps its voices and its
// projects' logs in different databases.
var errVoiceApart = errors.New("this server does not keep its voices from the projects' logs, so the suggestion cannot be accepted here; make the change in the voice itself")

// waitingIn reads which suggestions of a project reader is asked about. It
// reads the voices, and the voice writes that wait in the project's log, only
// when a suggested edit of a voice waits.
func (s *Server) waitingIn(ctx context.Context, reader principal.Principal, proj *platstore.Project, key workspace.ProjectKey, records []contextop.Record) (rulesview.Waiting, error) {
	var voices rulesview.Voices
	if rulesview.AsksVoice(records, key) {
		var err error
		if voices.Held, voices.Partial, err = s.voicesReadBy(ctx, reader, proj); err != nil {
			return rulesview.Waiting{}, fmt.Errorf("read the workspace's voices: %w", err)
		}
		if voices.Writes, err = s.suggestedVoiceWrites(ctx, proj.ID, key); err != nil {
			return rulesview.Waiting{}, err
		}
	}
	return rulesview.WaitingIn(records, key, voices), nil
}

// voicesReadBy is the voices of a project's workspace that reader may read:
// every one with the permission to view content in the workspace, which GET
// /voice-profiles takes, and otherwise the ones the project follows. partial
// reports a reader who may not read every one.
func (s *Server) voicesReadBy(ctx context.Context, reader principal.Principal, proj *platstore.Project) (held []*coreprofile.VoiceProfile, partial bool, err error) {
	// A server without accounts resolves nobody, and has nobody to hide from.
	partial = !reader.At("").Has(platauth.PermViewContent) && (s.AuthStore != nil || reader.Kind != "")
	if s.VoiceStore == nil {
		return nil, partial, nil
	}
	if held, err = s.voiceIn(proj.WorkspaceID).ListProfiles(ctx, proj.WorkspaceID); err != nil || !partial {
		return held, partial, err
	}
	bound, err := s.boundVoiceProfiles(ctx, deckSource{project: proj})
	if err != nil {
		return nil, true, err
	}
	follows := map[string]bool{}
	for _, p := range bound {
		follows[p.ID] = true
	}
	return slices.DeleteFunc(held, func(p *coreprofile.VoiceProfile) bool { return !follows[p.ID] }), true, nil
}

// suggestedVoiceWrites reads the voice writes that wait in a project's log. A
// write whose content the log does not hold, or that does not decode, asks
// nothing anybody could answer: it is left out and logged, so the others are
// still asked. A read that failed is an error.
func (s *Server) suggestedVoiceWrites(ctx context.Context, projectID string, key workspace.ProjectKey) ([]rulesview.VoiceWrite, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, nil
	}
	log, err := termslog.ReadGated(ctx, objects, &termslog.Gate{}, projectID, key)
	if err != nil {
		return nil, fmt.Errorf("read the suggested voices: %w", err)
	}
	reads := &storeReads{LogReader: log.Reader}
	var out []rulesview.VoiceWrite
	for _, op := range log.Suggestions {
		if op.Kind != projector.KindVoice {
			continue
		}
		w, ok, err := projector.VoiceSuggestionOf(ctx, reads, op)
		if err != nil {
			if reads.failed != nil {
				return nil, fmt.Errorf("read the suggested voices: %w", reads.failed)
			}
			slog.WarnContext(ctx, "a suggested voice cannot be read, so nobody is asked about it",
				"project", projectID, "op", op.ID, "error", err)
			continue
		}
		if ok {
			out = append(out, rulesview.VoiceWrite{ID: w.ID, At: w.At, Put: w.Put, Remove: w.Remove})
		}
	}
	return out, nil
}

// recordVoiceAnswer records an answer to a suggested edit of a voice. plan is
// what the answer records in the project's log (keepPlan, dropPlan), and
// accept whether the voice is to read as q.After.
//
// A voice belongs to the workspace, and a write of it is recorded in the log
// of every bound project. So the answer is too: the same suggestion in another
// project's log is settled with it, and a project whose log does not hold the
// suggestion records the write as an edit. Whether it is the same is read from
// what it says (contextop.SameOp), since whoever pushes an operation chooses
// its id. The records and the voice change together, or nothing does. An
// answer that admission leaves waiting changes no voice.
func (s *Server) recordVoiceAnswer(ctx context.Context, st *decideState, plan []contextop.Record, q rulesview.VoiceQuestion, accept bool) (recordedPlan, error) {
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if !vok || !cok || vs.DB() != cs.DB() {
		if accept {
			return recordedPlan{}, errVoiceApart
		}
		return s.recordPlan(ctx, st, plan)
	}
	answer, err := s.stagePlan(ctx, st, plan)
	if err != nil {
		return recordedPlan{}, err
	}
	if len(answer) != len(plan) {
		return recordedPlan{}, fmt.Errorf("record an answer about a voice: %d operations for %d records", len(answer), len(plan))
	}
	wsID := st.project.WorkspaceID
	var out recordedPlan
	err = vs.DB().Transition(ctx, func(tx storage.Runner) error {
		out = recordedPlan{ops: answer, voice: q.Sentence()}
		voice := vs.Bind(tx).InWorkspace(wsID)
		if err := voice.Lock(ctx); err != nil {
			return err
		}
		reads := cs.LedgerReadsOn(tx)
		projects, err := (&workspaceVoiceLedger{wsID: wsID, reads: reads, principal: st.member.admissionPrincipal(st.project.ID), everywhere: s.judgedEverywhere}).Projects(ctx)
		if err != nil {
			return err
		}
		own, err := termslog.ReadProjectLog(ctx, reads, st.project.ID, st.key)
		if err != nil {
			return err
		}
		a := voiceAnswer{plan: plan, answer: answer, q: q, accept: accept, by: optypes.Actor{Kind: optypes.ActorPerson, Name: st.reader.Name}}
		a.asked = a.settles(own)
		ctxTx := cs.Bind(tx).ContextTx()
		logs, err := admission.ReadShared(ctx, ctxTx, st.project.ID)
		if err != nil {
			return err
		}
		var parts []admission.Part
		for _, p := range projects {
			entries, err := termslog.ReadProjectLog(ctx, reads, p.ID, p.Key)
			if err != nil {
				return err
			}
			ops, err := a.opsIn(ctx, p, a.heldIn(entries), logs)
			if err != nil {
				return err
			}
			if len(ops) == 0 {
				continue
			}
			data, err := workspace.EncodeSegment(ops)
			if err != nil {
				return err
			}
			parts = append(parts, admission.Part{
				Project: admission.Project{ID: p.ID, Key: p.Key},
				Batch: admission.Batch{
					Ops:     ops,
					Objects: []platstore.ContextObject{{Name: workspace.SegmentName(contextLedgerWriter, ops[0].ID), Data: data}},
					Answer:  true,
				},
			})
		}
		judged, err := admission.AdmitAnswer(ctx, ctxTx, st.member.admissionPrincipal(st.project.ID), parts)
		if err != nil {
			return err
		}
		waits := false
		for i, j := range judged {
			waits = waits || len(j.IDs(contextop.Suggested)) > 0
			if parts[i].Project.ID == st.project.ID {
				out.judged = j
			}
		}
		if !accept || waits {
			return nil
		}
		// The answer takes effect, so the person may read the voices it is
		// judged against.
		if err := voiceUnmoved(ctx, voice, q); err != nil {
			return err
		}
		if err := s.voiceLog(wsID, cs).Materialize(ctx, voice); err != nil {
			return err
		}
		if q.Held != nil && q.After != nil {
			if slug := voicewrite.ProfileSlug(q.After.Name); slug != q.Held.ID {
				return voice.RecordRename(ctx, q.Held.ID, slug)
			}
		}
		return nil
	})
	return out, err
}

// voiceUnmoved checks, under the workspace's voice lock, that the voice still
// reads as the question found it, and that an accepted edit gives it no name
// another voice has.
func voiceUnmoved(ctx context.Context, voice coreprofile.Store, q rulesview.VoiceQuestion) error {
	holds := func(id string) (*coreprofile.VoiceProfile, error) {
		p, err := voice.GetProfile(ctx, id)
		if errors.Is(err, platvoice.ErrProfileNotFound) {
			return nil, nil
		}
		return p, err
	}
	if q.Held != nil {
		now, err := holds(q.Held.ID)
		if err != nil {
			return err
		}
		if now == nil {
			return rulesview.ErrChanged
		}
		was, err := contextop.VoiceFingerprint(coreprofile.Authored(q.Held))
		if err != nil {
			return err
		}
		is, err := contextop.VoiceFingerprint(coreprofile.Authored(now))
		if err != nil {
			return err
		}
		if was != is {
			return rulesview.ErrChanged
		}
	}
	if q.After == nil {
		return nil
	}
	slug := voicewrite.ProfileSlug(q.After.Name)
	if slug == "" {
		return platvoice.ErrNoSlug
	}
	if q.Held != nil && slug == q.Held.ID {
		return nil
	}
	taken, err := holds(slug)
	if err != nil {
		return err
	}
	if taken != nil {
		return platvoice.ErrProfileExists
	}
	return nil
}

// voiceAnswer is one answer to a suggested edit of a voice, as the log of each
// project of the workspace records it.
type voiceAnswer struct {
	// plan are the keeps and drops the answer records in the log the question
	// was asked from, and answer the operation of each.
	plan   []contextop.Record
	answer []workspace.Op
	q      rulesview.VoiceQuestion
	// asked are the operations the answer settles, by id, as the log the
	// question was asked from holds them.
	asked  map[string]workspace.Op
	accept bool
	by     optypes.Actor
}

// settles picks the operations the answer settles from the log the question
// was asked from.
func (a voiceAnswer) settles(own []admission.Entry) map[string]workspace.Op {
	ids := map[string]bool{}
	for _, r := range a.plan {
		ids[r.Target] = true
	}
	for _, id := range a.q.Writes {
		ids[id] = true
	}
	out := make(map[string]workspace.Op, len(ids))
	for _, e := range own {
		if ids[e.Op.ID] {
			out[e.Op.ID] = e.Op
		}
	}
	return out
}

// heldIn are the ids of the settled operations that a project's log holds too,
// saying the same in every project but its key.
func (a voiceAnswer) heldIn(entries []admission.Entry) map[string]bool {
	held := map[string]bool{}
	for _, e := range entries {
		asked, ok := a.asked[e.Op.ID]
		asked.Project = e.Op.Project
		if ok && contextop.SameOp(asked, e.Op) {
			held[e.Op.ID] = true
		}
	}
	return held
}

// opsIn returns the operations the answer records in the log of a project that
// holds the suggestions held, by id: their keeps and drops, the write of what
// an accepted edit changes there (logs), and a drop of each other suggested
// write it settles. It is empty for a project that knows nothing of a
// suggestion a person set aside.
func (a voiceAnswer) opsIn(ctx context.Context, p voicewrite.Project, held map[string]bool, logs *admission.Shared) ([]workspace.Op, error) {
	var ops []workspace.Op
	last := logs.Latest
	add := func(op workspace.Op) {
		if op.ID == "" {
			op.ID = workspace.NewOpID(op.At, last)
		}
		op.Project, last = p.Key, max(last, op.ID)
		ops = append(ops, op)
	}
	// accepted is the operation that accepts the edit in this log.
	accepted := ""
	for i, op := range a.answer {
		if held[a.plan[i].Target] {
			add(op)
			if a.plan[i].Kind == contextop.KindKeep {
				accepted = op.ID
			}
		}
	}
	var writes []string
	for _, id := range a.q.Writes {
		if held[id] {
			writes = append(writes, id)
		}
	}
	now := time.Now().UTC()
	if a.accept {
		if accepted == "" {
			op, err := a.edit(ctx)
			if err != nil {
				return nil, err
			}
			add(op)
			accepted = op.ID
		}
		origin := projector.Origin{By: voicewrite.Writer, Cause: accepted}
		if len(writes) > 0 {
			origin = projector.Origin{By: projector.OriginKeep, Cause: writes[0]}
		}
		put, remove := voicewrite.StoreWrite(a.q.Held, a.q.After)
		op, changes, err := projector.VoiceWriteOver(p.Key, now, origin, logs.Voices(p.ID), put, remove)
		if err != nil {
			return nil, err
		}
		if changes {
			add(op)
			writes = writes[min(len(writes), 1):]
		}
	}
	for _, id := range writes {
		op, err := projector.DropSuggestion(workspace.Op{ID: id, Project: p.Key, Kind: projector.KindVoice}, now)
		if err != nil {
			return nil, err
		}
		add(op)
	}
	slices.SortFunc(ops, func(x, y workspace.Op) int { return strings.Compare(x.ID, y.ID) })
	return ops, nil
}

// edit is the record of the accepted edit in a log that does not hold the
// suggestion.
func (a voiceAnswer) edit(ctx context.Context) (workspace.Op, error) {
	r, err := voicewrite.EditRecord(a.by, a.q.Held, a.q.After, "accepted in another project of the workspace")
	if err != nil {
		return workspace.Op{}, err
	}
	var log editLog
	if _, err := contextop.NewLedger(&log, contextop.AdmissionDecides).Append(ctx, r); err != nil {
		return workspace.Op{}, err
	}
	op := log.op
	op.Payload, err = stampActor(op.Payload, a.by)
	return op, err
}

// editLog is a log that holds the one operation recorded through it and reads
// nothing back, as an edit names no operation to resolve.
type editLog struct{ op workspace.Op }

var _ contextop.Log = (*editLog)(nil)

// Select implements contextop.Log.
func (l *editLog) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) { return nil, nil }

// Record implements contextop.Log.
func (l *editLog) Record(_ context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	if len(ops) != 1 {
		return nil, fmt.Errorf("record an edit of a voice: %d operations, not one", len(ops))
	}
	l.op = ops[0]
	l.op.At = l.op.At.UTC()
	if l.op.ID == "" {
		l.op.ID = workspace.NewOpID(l.op.At, "")
	}
	return []workspace.Op{l.op}, nil
}

// refuseVoiceAnswer answers an error of recordVoiceAnswer that the person can
// act on, and reports false for any other.
func refuseVoiceAnswer(c *echo.Context, err error) (error, bool) {
	switch {
	case errors.Is(err, rulesview.ErrChanged), errors.Is(err, errVoiceApart):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()}), true
	case errors.Is(err, platvoice.ErrProfileExists):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the workspace has another voice with this name"}), true
	}
	return nil, false
}
