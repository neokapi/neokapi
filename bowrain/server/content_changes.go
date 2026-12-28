package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// maxChangeSetBytes bounds the body of a change set sent to a stream.
const maxChangeSetBytes = 16 << 20

// noteAnnotation is the annotation type a person's note on a block is: a
// stand-off span on the block's own edition, written with annotate and
// removed with unannotate.
const noteAnnotation = "note"

// The span properties the server stamps on a note when it lands: who wrote it
// and when. A change set cannot set them: a note that carries an author keeps
// it, and the server stamps only a note it is the first to store.
const (
	notePropAuthorID = "author_id"
	notePropAuthor   = "author"
	notePropCreated  = "created_at"
)

// streamChange is what the change service needs for one stream on one
// request: the home over its rows, the sender's policy, the commit check, the
// decisions and the recorder.
type streamChange struct {
	s      *Server
	c      *echo.Context
	proj   *store.Project
	stream string
	wsID   string
	wsSlug string
	sender changeSender

	home   *changes.Home
	policy *streamPolicy
	check  *streamCommitCheck
	decide *streamDecisions
	// approving is the source proposal the change set carries out, nil for
	// none.
	approving *store.SourceProposalApproval
	mu        sync.Mutex
	written   map[string][]string
	// completed says an approval the change set landed emptied the project's
	// review queue and handed off to a completing run.
	completed bool
	// holdLoop leaves the review loop to the caller: a pass of many change
	// sets continues it once, after the last.
	holdLoop bool
}

// newStreamChange builds the change for one stream. c is the request a person
// sends the change set on, nil for an agent's or a job's.
func (s *Server) newStreamChange(ctx context.Context, c *echo.Context, proj *store.Project, stream, wsID, wsSlug string, sender changeSender) *streamChange {
	if wsID == "" {
		wsID = proj.WorkspaceID
	}
	sc := &streamChange{s: s, c: c, proj: proj, stream: stream, wsID: wsID, wsSlug: wsSlug, sender: sender, written: map[string][]string{}}
	rows := newRowLookup(s, proj.ID, stream)
	sc.home = &changes.Home{
		Store:        s.ContentStore,
		ProjectID:    proj.ID,
		Stream:       stream,
		SourceLocale: proj.DefaultSourceLanguage,
		Locales:      proj.TargetLanguages,
		Registry:     s.FormatRegistry,
		Stamp:        stampNotes(sender, time.Now),
		Committed: func(doc string, ids []string) {
			sc.mu.Lock()
			defer sc.mu.Unlock()
			sc.written[doc] = append(sc.written[doc], ids...)
		},
	}
	sc.policy = &streamPolicy{ctx: ctx, s: s, proj: proj, stream: stream, wsID: wsID, sender: sender, rows: rows}
	sc.check = &streamCommitCheck{s: s, proj: proj, stream: stream, wsID: wsID, wsSlug: wsSlug}
	sc.decide = &streamDecisions{s: s, c: c, proj: proj, stream: stream, rows: rows}
	return sc
}

// service is the change service over the stream.
func (sc *streamChange) service() *change.Service {
	return changes.NewService(sc.home, sc.s.FormatRegistry,
		change.WithPolicy(sc.policy),
		change.WithCommitCheck(sc.check),
		change.WithAssets(sc.decide),
		change.WithEditionStates(streamStates{d: sc.decide}),
		change.WithRecorder(sc.recorder()),
	)
}

// recorder announces each change set that lands on the event bus, with the
// request it came on when there is one.
func (sc *streamChange) recorder() changes.Recorder {
	return changes.Recorder{WorkspaceID: sc.wsID, ProjectID: sc.proj.ID, Stream: sc.stream,
		SourceLocale: string(sc.proj.DefaultSourceLanguage),
		Publish: func(_ context.Context, ev platev.Event) {
			if sc.s.EventBus == nil {
				return
			}
			if sc.c != nil {
				meta := requestMeta(sc.c)
				ev.RequestID, ev.IP, ev.UserAgent = meta.RequestID, meta.IP, meta.UserAgent
			}
			sc.s.EventBus.Publish(ev)
		}}
}

// apply applies set as actor and then does what a landed change asks of the
// rest of the server: the ship inputs move, watchers refresh the blocks it
// wrote, and an approval continues the review loop.
func (sc *streamChange) apply(ctx context.Context, set change.Set, actor change.Actor) (*change.Result, error) {
	ctx, _ = changes.WithChange(ctx, set.Note)
	ctx = store.WithSourceApprovalLapses(ctx, &store.SourceApprovalLapses{Writer: sc.sender.userID, Approving: sc.approving})
	res, err := sc.service().Apply(sc.s.boundStreamWait(ctx), set, actor)
	if err != nil {
		return nil, err
	}
	refuseBusyDecisions(res)
	sc.completed = sc.landed(ctx, res)
	return res, nil
}

// applyEach applies set as actor, leaving out each block a refused
// operation names and applying the rest (changes.ApplyEach), and then does
// what the change set that landed asks of the rest of the server. It returns
// the result, the operations it holds the outcomes of, and the blocks left
// out.
func (sc *streamChange) applyEach(ctx context.Context, set change.Set, actor change.Actor) (*change.Result, []change.Op, []changes.Refusal, error) {
	ctx, _ = changes.WithChange(ctx, set.Note)
	ctx = store.WithSourceApprovalLapses(ctx, &store.SourceApprovalLapses{Writer: sc.sender.userID})
	res, ops, refused, err := changes.ApplyEach(sc.s.boundStreamWait(ctx), sc.service(), set, actor)
	if err != nil {
		return nil, nil, refused, err
	}
	refuseBusyDecisions(res)
	sc.completed = sc.landed(ctx, res)
	return res, ops, refused, nil
}

// boundStreamWait returns ctx for a write a person's request makes: it waits
// for a push being applied to the stream no longer than the client waits for
// an answer, and is then refused with nothing written. Work that outlives the
// request takes the request's own context, which carries no bound.
func (s *Server) boundStreamWait(ctx context.Context) context.Context {
	wait := s.streamWait
	if wait == 0 {
		wait = store.StreamWait
	}
	return store.WithStreamWait(ctx, wait)
}

// streamTakesWrites waits as a request's write does for a push being applied
// to the stream, and returns store.ErrStreamBusy when the wait runs out. It
// writes nothing.
func (s *Server) streamTakesWrites(ctx context.Context, projectID, stream string) error {
	ws, ok := s.ContentStore.(store.BlockWriteStore)
	if !ok {
		return nil
	}
	w, err := ws.BeginBlockWrite(s.boundStreamWait(ctx), projectID, stream)
	if err != nil {
		return err
	}
	return w.Rollback()
}

// refuseBusyDecisions turns a result whose decisions all met a stream that was
// busy into a refusal. The change service calls a decision refused after the
// content landed a partial result; with no content in the change set and no
// other decision recorded, nothing was written.
func refuseBusyDecisions(res *change.Result) {
	if res == nil || res.Status != change.SetPartial || changes.Busy(res) == nil {
		return
	}
	if slices.ContainsFunc(res.Ops, func(op change.OpResult) bool { return op.Status == change.OpApplied }) {
		return
	}
	res.Status = change.SetRefused
}

// landed does what a change set that landed asks of the rest of the server.
// It reports whether a decision emptied the project's review queue and handed
// off to a completing run. The proposed source approvals the change set's
// source writes lapsed, collected on ctx, go to the audit trail.
func (sc *streamChange) landed(ctx context.Context, res *change.Result) bool {
	if res == nil || (res.Status != change.SetApplied && res.Status != change.SetPartial) {
		return false
	}
	jobs.EmitSourceApprovalLapses(ctx, sc.s.EventBus, "server", sc.sender.userID, store.SourceApprovalLapsesFrom(ctx))
	sc.mu.Lock()
	written := maps.Clone(sc.written)
	sc.mu.Unlock()
	decided := len(sc.decide.reviewed) > 0 || slices.ContainsFunc(res.Ops, func(r change.OpResult) bool {
		return r.Op == change.KindDecide && r.Status == change.OpApplied
	})
	if len(written) == 0 && !decided {
		return false
	}
	sc.s.shipInputsChanged(ctx, sc.wsID, sc.proj.ID, sc.stream)
	sc.markChangedSource(ctx, res)
	if sc.c != nil {
		for doc, ids := range written {
			for _, id := range ids {
				sc.s.emitEditorBlockChange(sc.c, sc.proj.ID, id, doc, sc.stream, "updated")
			}
		}
	}
	if len(sc.decide.reviewed) == 0 || sc.holdLoop {
		return false
	}
	locales := make([]model.LocaleID, 0, len(sc.decide.reviewed))
	for l := range sc.decide.reviewed {
		locales = append(locales, l)
	}
	slices.Sort(locales)
	return sc.s.advanceReviewLoop(ctx, sc.proj, sc.stream, locales, sc.sender.userID)
}

// markChangedSource marks the items whose source a request reworded or approved
// as work for the stream's drafting, as a push of the same edit does
// (pushWork). Either can be what an item's held drafting waits for. A project
// that drafts on push takes the marks at once; another's next run does.
func (sc *streamChange) markChangedSource(ctx context.Context, res *change.Result) {
	if sc.c == nil || sc.s.convergence == nil {
		return
	}
	docs := slices.Clone(sc.decide.sourcesApproved)
	for _, op := range res.Ops {
		if op.Status == change.OpApplied && op.At != nil && rewordsSource(op) {
			docs = append(docs, op.At.Doc)
		}
	}
	slices.Sort(docs)
	var marks []bstore.WorkMark
	for _, doc := range slices.Compact(docs) {
		marks = append(marks, bstore.WorkMark{Item: doc, Kind: bstore.WorkDraft, Source: true})
	}
	if len(marks) > 0 {
		sc.s.convergence.markWork(context.WithoutCancel(ctx), sc.proj.ID, sc.stream, marks...)
	}
}

// rewordsSource reports whether an operation that landed changed the wording of
// a source. One that has translations names them as left behind; one that has
// none yet can be what their drafting waits for.
func rewordsSource(op change.OpResult) bool {
	return len(op.Invalidates) > 0 ||
		op.At.Edition.IsZero() && (op.Op == change.KindSetContent || op.Op == change.KindReplaceText)
}

// stampNotes stamps each note a change set adds with its author and the time
// it landed, and keeps its text as the note payload the model registers
// (model.Notes), which a row stores and reads back whole.
func stampNotes(sender changeSender, now func() time.Time) func(*model.Block) {
	return func(b *model.Block) {
		for i := range b.Overlays {
			o := &b.Overlays[i]
			if o.Type != model.OverlayType(noteAnnotation) {
				continue
			}
			for j := range o.Spans {
				sp := &o.Spans[j]
				if sp.Props[notePropAuthorID] != "" || sp.Props[notePropAuthor] != "" {
					continue
				}
				props := maps.Clone(sp.Props)
				if props == nil {
					props = map[string]string{}
				}
				props[notePropAuthorID] = sender.userID
				props[notePropAuthor] = sender.name
				props[notePropCreated] = now().UTC().Format(time.RFC3339)
				sp.Props = props
				if _, ok := sp.Value.(*model.Notes); !ok {
					sp.Value = &model.Notes{Items: []*model.NoteAnnotation{{Text: noteText(sp.Value), From: sender.name}}}
				}
			}
		}
	}
}

// requestSender is the person a request is sent by, with the permissions the
// project access middleware resolved for them.
func requestSender(c *echo.Context) changeSender {
	userID, _ := c.Get("user_id").(string)
	name := extractAuthor(c)
	if name == "" {
		name, _ = c.Get("name").(string)
	}
	return changeSender{userID: userID, name: name, allows: func(perm platauth.Permission, locale string) bool {
		if locale == "" || !perm.LanguageScoped() {
			return hasPermission(c, perm)
		}
		return allowsLanguage(c, perm, locale)
	}}
}

// HandleApplyChanges applies a kapi.change/v1 change set to one stream: how a
// person changes content on the server, decides on a translation, and
// annotates a block. Each operation addresses a block of an item by
// {doc: the item's path, block, edition} and names the revision it read; the
// result is kapi.change-result/v1.
//
// A refused change set writes nothing and is answered with the status its
// first refusal's code maps to: 400 invalid, 404 not_found, 409 stale,
// ambiguous or doc_changed, 422 guard, gate_failed or unsupported, 403
// not_permitted, 413 budget_exceeded, 503 unreachable or busy. A busy answer
// carries Retry-After: a push held the stream for longer than a request
// waits, and the same change set can be sent again. A change set that
// applied, previewed or partly landed is answered 200 with its status.
//
// POST /:ws/projects/:id/streams/:stream/changes
func (s *Server) HandleApplyChanges(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, change.ErrorResult(&change.Error{Code: change.CodeUnreachable, Message: "the content store is not configured"}))
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil {
		cerr := projectRefusal(ctx, projectParam(c), err)
		return c.JSON(cerr.Code.HTTPStatus(), change.ErrorResult(cerr))
	}
	// A stream that holds no item named by an operation answers it not_found.
	stream := unescapeParam(c.Param("stream"))
	set, refusal := decodeChangeSet(c)
	if refusal != nil {
		return c.JSON(refusal.Code.HTTPStatus(), change.ErrorResult(refusal))
	}
	wsID, _ := c.Get("workspace_id").(string)
	sender := requestSender(c)
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), sender)
	res, err := sc.apply(ctx, set, change.Actor{Kind: change.ActorPerson, Name: sender.userID})
	if err != nil {
		return serverErr(c, err)
	}
	if res.Status == change.SetApplied || res.Status == change.SetPartial {
		s.trackContentChange(ctx, sender.userID, proj.ID, set, res)
		s.notifyNoteMentions(c, proj, stream, set, res)
	}
	return answerResult(c, res)
}

// decodeChangeSet reads the change set a request carries, or says why it is
// none.
func decodeChangeSet(c *echo.Context) (change.Set, *change.Error) {
	set, err := change.Decode(http.MaxBytesReader(c.Response(), c.Request().Body, maxChangeSetBytes))
	if err == nil {
		return set, nil
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return set, &change.Error{Code: change.CodeBudgetExceeded, Message: fmt.Sprintf("a change set is at most %d bytes; split it", maxChangeSetBytes)}
	}
	if refusal, ok := errors.AsType[*change.Error](err); ok {
		return set, refusal
	}
	return set, &change.Error{Code: change.CodeInvalid, Message: err.Error()}
}

// answerResult answers a request with a change set's result. A refusal for a
// busy stream says when to send the change set again.
func answerResult(c *echo.Context, res *change.Result) error {
	if res.Status == change.SetRefused && changes.Busy(res) != nil {
		c.Response().Header().Set("Retry-After", streamRetryAfter)
	}
	return c.JSON(resultStatus(res), res)
}

// resultStatus is the HTTP status a change set's result is answered with.
func resultStatus(res *change.Result) int {
	if res.Status != change.SetRefused {
		return http.StatusOK
	}
	if res.Error != nil {
		return res.Error.Code.HTTPStatus()
	}
	for _, op := range res.Ops {
		if op.Status == change.OpRefused && op.Error != nil {
			return op.Error.Code.HTTPStatus()
		}
	}
	return http.StatusConflict
}

// trackContentChange counts each translation a change set saved, as the
// product analytics count a save.
func (s *Server) trackContentChange(ctx context.Context, userID, projectID string, set change.Set, res *change.Result) {
	if s.PostHogClient == nil {
		return
	}
	var saved []map[string]any
	for i, op := range res.Ops {
		if op.Status != change.OpApplied || op.At == nil || op.At.Edition.IsZero() {
			continue
		}
		switch set.Ops[i].Kind {
		case change.KindSetContent, change.KindReplaceText:
			saved = append(saved, map[string]any{
				"project_id": projectID,
				"block_id":   op.At.Block,
				"locale":     string(op.At.Edition.Locale),
			})
		}
	}
	s.PostHogClient.CapturePersonEvents(ctx, userID, "translation_saved", saved)
}

// mayOpenContent reports whether a member may read the content of proj now, for
// a notification that links to it.
func (s *Server) mayOpenContent(ctx context.Context, proj *store.Project, userID string) bool {
	if s.AuthStore == nil {
		return false
	}
	var role platauth.Role
	if m, err := s.AuthStore.GetMembership(ctx, proj.WorkspaceID, userID); err == nil && m != nil {
		role = m.Role
	}
	return s.projectPermissionsFor(ctx, proj, userID, role).Has(platauth.PermViewContent)
}

// notifyNoteMentions tells each person a note the change set added mentions
// (@ada@example.com) that they were mentioned, and links the note's block. The
// notification quotes the note, so it goes only to people who may see the
// project's content.
func (s *Server) notifyNoteMentions(c *echo.Context, proj *store.Project, stream string, set change.Set, res *change.Result) {
	if s.NotificationDispatcher == nil || s.AuthStore == nil {
		return
	}
	ctx := c.Request().Context()
	actorID, _ := c.Get("user_id").(string)
	actorName, _ := c.Get("name").(string)
	for i, op := range res.Ops {
		body, ok := set.Ops[i].Body.(*change.Annotate)
		if !ok || body.Type != noteAnnotation || op.Status != change.OpApplied {
			continue
		}
		var note struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(body.Value, &note) != nil || note.Text == "" {
			continue
		}
		link := ""
		if op.At != nil {
			link = applink.Passage(c.Param("ws"), proj.ID, stream, passage.Address{Ref: *op.At})
		}
		for _, email := range parseMentions(note.Text) {
			user, err := s.AuthStore.GetUserByEmail(ctx, email)
			if err != nil || user == nil {
				continue
			}
			if !s.mayOpenContent(ctx, proj, user.ID) {
				continue
			}
			s.NotificationDispatcher.DispatchMention(ctx, user.ID, actorID, actorName, note.Text, proj.ID, link)
		}
	}
}
