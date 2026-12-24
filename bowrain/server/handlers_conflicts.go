package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The conflicts pushes leave (jobs.mergeSources): a source text that changed
// on the server and in the file, or a block the file dropped after somebody
// changed it here. They wait in the review queue, and this route answers them.

// The codes of a refused answer, beside the ones every route has.
const (
	// codeConflictMoved is an answer to texts that changed since they were
	// shown.
	codeConflictMoved = "stale"
	// codeConflictEnded is an answer to a conflict that waits no more.
	codeConflictEnded = "conflict_ended"
)

// queueConflictTexts is what an entry of the kind conflict asks about.
//
// A person who answers should read what the answer does beside it. The answer
// server changes nothing in the file: "Your file keeps its text." The answer
// pushed to a removed block takes its translations too: "Removes the block and
// its translations."
type queueConflictTexts struct {
	// Field is source, for two texts of the block, or removed, for a block
	// its file no longer has.
	Field string `json:"field"`
	// ServerRuns is the text on the server, and PushedRuns the one in the
	// file, which a removed block has none of.
	ServerRuns []model.Run `json:"server_runs"`
	PushedRuns []model.Run `json:"pushed_runs,omitempty"`
	// By is the member whose push it came with, or Tool the name of the tool.
	By   *queuePerson `json:"by,omitempty"`
	Tool string       `json:"tool,omitempty"`
	// Revision names the two texts as they are shown here. A client sends it
	// back with the answer and reads nothing from it.
	Revision string `json:"revision"`
}

// queuePerson is a member an entry names.
type queuePerson struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// conflictShown is queueConflictTexts.Revision: an answer holds only for the two
// texts its member read.
func conflictShown(c *platstore.OpenConflict) string {
	return c.ServerRevision + "+" + c.PushedRevision
}

// conflictEntry is a conflict as an entry of the review queue. name looks up
// the name to show for a member.
func conflictEntry(p *platstore.Project, c *platstore.OpenConflict, userID string, name func(string) string) queueEntry {
	at := passage.At(c.ItemName, c.Unit, model.EditionKey{})
	about := queueConflictTexts{Field: c.Field, ServerRuns: c.ServerSource, PushedRuns: c.PushedSource, Revision: conflictShown(c)}
	if tool, ok := platauth.ToolOfIdentity(c.PushedBy); ok {
		about.Tool = tool
	} else if c.PushedBy != "" {
		about.By = &queuePerson{ID: c.PushedBy, Name: name(c.PushedBy)}
	}
	line := c.PushedSource
	if c.Field == platstore.ConflictRemoved {
		line = c.ServerSource
	}
	return queueEntry{
		ID: c.ID, Kind: queueConflict, Project: p.ID, ProjectName: p.Name, Stream: c.Stream,
		Place: &at, BlockID: c.BlockID, At: &c.Since, Mine: userID != "" && c.PushedBy == userID,
		Line: queueLine(model.FlattenRuns(line)), Conflict: &about,
	}
}

// conflictSection is the project's open conflicts on the blocks whose source
// the caller, who may edit the source, may edit.
func (s *Server) conflictSection(p *queueProject, store platstore.ConflictStore, userID string, name func(string) string) queueSection {
	by := platstore.SourceEditor{
		UserID:  userID,
		Reviews: p.may.Project.Has(platauth.PermReview) && p.may.ReachesLanguage(string(p.DefaultSourceLanguage)),
		Manages: p.may.Project.Has(platauth.PermManageProject),
	}
	return queueSection{
		kind: queueConflict, project: p, follows: followsTime,
		count: func(ctx context.Context) (map[string]int, int, error) {
			n, err := store.CountOpenConflicts(ctx, p.ID, p.stream, by)
			return map[string]int{"": n}, n, err
		},
		read: func(ctx context.Context, after []string, limit int) ([]queueRow, error) {
			var key *platstore.OpenConflictKey
			if after != nil {
				at, err := time.Parse(time.RFC3339Nano, after[0])
				if err != nil {
					return nil, err
				}
				key = &platstore.OpenConflictKey{Since: at, ID: after[1]}
			}
			open, err := store.ListOpenConflicts(ctx, p.ID, p.stream, by, key, limit)
			if err != nil {
				return nil, err
			}
			rows := make([]queueRow, 0, len(open))
			for i := range open {
				rows = append(rows, queueRow{
					key:   []string{open[i].Since.UTC().Format(time.RFC3339Nano), open[i].ID},
					entry: conflictEntry(p.Project, &open[i], userID, name),
				})
			}
			return rows, nil
		},
	}
}

// DecideConflictRequest answers a conflict.
type DecideConflictRequest struct {
	// Answer is server, to keep what the server has, pushed, to take the
	// file's text or its removal of the block, or text, to write Runs.
	Answer string `json:"answer"`
	// Runs is the source to write for the answer text. A code is named by its
	// id in one of the two texts.
	Runs []model.Run `json:"runs,omitempty"`
	// Shown is the revision of the conflict the member read.
	Shown string `json:"shown"`
}

// ConflictMovedResponse refuses an answer to texts that changed since they
// were shown, with the entry as it reads now.
type ConflictMovedResponse struct {
	Code  string     `json:"code"`
	Error string     `json:"error"`
	Entry queueEntry `json:"entry"`
}

// HandleDecideConflict answers an open conflict, for whoever may edit the
// block's source. A restricted or a published block is held to its own rules,
// whichever the answer. The answer is taken where the source is synced from a
// repository too, because it settles what a push brought from there.
//
// The file's text, and a text the member writes, are stored as the member's own
// edit of the source. The file's text lands with its findings, as the push
// would have landed it, and a text the member writes is held to the checks.
//
// Whatever the answer, the file's version is on record as answered, so a push
// that repeats it does not ask again. An answer sent twice counts once: the
// second finds the conflict settled.
//
// POST /:ws/:id/conflicts/:conflict/decide
func (s *Server) HandleDecideConflict(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermEditSource); err != nil {
		return err
	}
	// A refused answer carries the texts.
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	store, ok := platstore.Capability[platstore.ConflictStore](s.ContentStore)
	if !ok {
		return apiErr(c, http.StatusServiceUnavailable, "content store not configured")
	}
	var req DecideConflictRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	switch {
	case req.Answer != platstore.AnswerServer && req.Answer != platstore.AnswerPushed && req.Answer != platstore.AnswerText:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "answer must be server, pushed or text"})
	case (req.Answer == platstore.AnswerText) != (len(req.Runs) > 0):
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "runs go with the answer text, and only with it"})
	case req.Shown == "":
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "shown is required: the revision of the conflict you read"})
	}

	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil || proj == nil {
		return apiErr(c, http.StatusNotFound, "project not found")
	}
	// The store judges the member, whichever answer they give, by the access of
	// the conflict's own block: here, and again in the transaction that settles
	// the conflict.
	userID, _ := c.Get("user_id").(string)
	by := platstore.SourceEditor{
		UserID:  userID,
		Reviews: allowsLanguage(c, platauth.PermReview, string(proj.DefaultSourceLanguage)),
		Manages: hasPermission(c, platauth.PermManageProject),
	}
	conflict, err := store.GetOpenConflict(ctx, proj.ID, c.Param("conflict"), by)
	if err != nil {
		return answerConflictRefused(c, err)
	}
	if req.Shown != conflictShown(conflict) {
		return s.answerConflictMoved(c, store, proj, conflict.ID, by)
	}
	if conflict.Field == platstore.ConflictRemoved && req.Answer == platstore.AnswerText {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "a block its file no longer has is kept (server) or removed (pushed)"})
	}

	answer := platstore.ConflictAnswer{
		ID: conflict.ID, Answer: req.Answer, By: by,
		ServerRevision: conflict.ServerRevision, PushedRevision: conflict.PushedRevision,
	}
	source, gate := conflict.PushedSource, change.GateReport
	if req.Answer == platstore.AnswerText {
		source, gate = codesFrom(req.Runs, conflict.ServerSource, conflict.PushedSource), change.GateEnforce
	}
	writes := conflict.Field == platstore.ConflictSource && req.Answer != platstore.AnswerServer
	if writes && model.RunsRevision(model.Variant(proj.DefaultSourceLanguage), source) == conflict.ServerRevision {
		// The text is the server's already: nothing to write, and the answer is
		// the server's.
		writes, answer.Answer = false, platstore.AnswerServer
	}
	removes := conflict.Field == platstore.ConflictRemoved && req.Answer == platstore.AnswerPushed
	if writes {
		err = s.writeConflictAnswer(c, proj, conflict, answer, source, gate)
	} else {
		err = store.AnswerConflict(s.boundStreamWait(ctx), proj.ID, answer)
	}
	if _, changed := asBlockChanged(err); changed || errors.Is(err, platstore.ErrConflictEnded) || errors.Is(err, platstore.ErrConflictMoved) {
		return s.answerConflictMoved(c, store, proj, conflict.ID, by)
	}
	if refused, ok := errors.AsType[*platstore.BlockAccessError](err); ok {
		return answerConflictRefused(c, refused)
	}
	if err != nil {
		return answerSourceRefused(c, err)
	}

	started := false
	switch {
	case writes:
		started = s.startSourceRun(ctx, proj.ID, conflict.Stream, conflict.ItemName)
	case removes:
		s.conflictRemovedBlock(c, proj, conflict)
	}
	return c.JSON(http.StatusOK, map[string]any{"ok": true, "run_started": started})
}

// writeConflictAnswer stores source on the conflict's block as the member's
// edit, and settles the conflict in the same write.
func (s *Server) writeConflictAnswer(c *echo.Context, proj *platstore.Project, conflict *platstore.OpenConflict, answer platstore.ConflictAnswer, source []model.Run, gate change.Gate) error {
	sb, err := s.ContentStore.GetBlock(c.Request().Context(), proj.ID, conflict.Stream, conflict.BlockID)
	if errors.Is(err, sql.ErrNoRows) {
		return platstore.ErrConflictEnded
	}
	if err != nil {
		return err
	}
	if sb.SourceRevision != conflict.ServerRevision {
		return platstore.ErrConflictMoved
	}
	return s.writeSource(c, sourceWrite{
		proj: proj, stream: conflict.Stream, note: "conflict:" + conflict.ID, block: sb,
		content: change.Content{Runs: source}, gate: gate, answers: &answer,
	})
}

// answerConflictRefused answers a request for a conflict the store did not
// give: it is settled, its block is left to other members, or the read failed.
func answerConflictRefused(c *echo.Context, err error) error {
	if errors.Is(err, platstore.ErrConflictEnded) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "this conflict is settled already", Code: codeConflictEnded})
	}
	refused, ok := errors.AsType[*platstore.BlockAccessError](err)
	if !ok {
		return serverErr(c, err)
	}
	needs := platauth.PermManageProject
	if refused.Access == bstore.BlockAccessRestricted {
		needs = platauth.PermReview
	}
	return c.JSON(http.StatusForbidden, ErrorResponse{Error: fmt.Sprintf(
		"you may not edit a %s block: it takes the %s permission", refused.Access, needs)})
}

// answerConflictMoved answers with the conflict as it reads now, or says it is
// settled when it is.
func (s *Server) answerConflictMoved(c *echo.Context, store platstore.ConflictStore, proj *platstore.Project, id string, by platstore.SourceEditor) error {
	ctx := c.Request().Context()
	now, err := store.GetOpenConflict(ctx, proj.ID, id, by)
	if err != nil {
		return answerConflictRefused(c, err)
	}
	return c.JSON(http.StatusConflict, ConflictMovedResponse{
		Code: codeConflictMoved, Error: "one of the two texts changed since you read them; the conflict as it reads now is attached",
		Entry: conflictEntry(proj, now, by.UserID, s.feedMemberNames(ctx, proj.WorkspaceID)),
	})
}

// conflictRemovedBlock announces a block an answer removed: to the audit
// trail, to whoever has it open, and to the readers of the project's standing.
func (s *Server) conflictRemovedBlock(c *echo.Context, proj *platstore.Project, conflict *platstore.OpenConflict) {
	s.emitAudit(c, auditEvent{
		Type: platev.EventBlockDeleted, WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID,
		ResourceType: "block", ResourceID: conflict.BlockID,
		Data: map[string]string{
			"block_id": conflict.BlockID, "item_name": conflict.ItemName, "stream": conflict.Stream, "conflict": conflict.ID,
		},
	})
	s.emitEditorBlockChange(c, proj.ID, conflict.BlockID, conflict.ItemName, conflict.Stream, "deleted")
	s.shipInputsChanged(c.Request().Context(), proj.WorkspaceID, proj.ID, conflict.Stream)
}

// codesFrom gives each code of runs the native form it has in the first of the
// held texts with a code of its kind and id. A code neither text has keeps no
// native form, whatever the request says, and the change service refuses it.
func codesFrom(runs []model.Run, held ...[]model.Run) []model.Run {
	type code struct {
		kind model.RunKind
		id   string
	}
	known := map[code]model.Run{}
	var index func(runs []model.Run)
	index = func(runs []model.Run) {
		for _, r := range runs {
			eachBranch(r, func(b []model.Run) []model.Run { index(b); return b })
			if at := (code{r.Kind(), r.RunID()}); isCode(r) {
				if _, seen := known[at]; !seen {
					known[at] = r
				}
			}
		}
	}
	for _, text := range held {
		index(text)
	}
	var spell func(runs []model.Run) []model.Run
	spell = func(runs []model.Run) []model.Run {
		out := model.CloneRuns(runs)
		for i, r := range out {
			switch from, ok := known[code{r.Kind(), r.RunID()}]; {
			case !isCode(r):
				eachBranch(r, spell)
			case ok:
				out[i] = model.CloneRuns([]model.Run{from})[0]
			case r.Ph != nil:
				r.Ph.Data = ""
			case r.PcOpen != nil:
				r.PcOpen.Data = ""
			case r.PcClose != nil:
				r.PcClose.Data = ""
			}
		}
		return out
	}
	return spell(runs)
}

// isCode reports whether r is an inline code or a reference to another block.
func isCode(r model.Run) bool {
	return r.Ph != nil || r.PcOpen != nil || r.PcClose != nil || r.Sub != nil
}

// eachBranch replaces every plural form and select case of r with what fn
// returns for it.
func eachBranch(r model.Run, fn func([]model.Run) []model.Run) {
	if r.Plural != nil {
		for form, runs := range r.Plural.Forms {
			r.Plural.Forms[form] = fn(runs)
		}
	}
	if r.Select != nil {
		for name, runs := range r.Select.Cases {
			r.Select.Cases[name] = fn(runs)
		}
	}
}
