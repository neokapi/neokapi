package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// A workspace's voice profiles are what its projects' logs fold to through
// the review gate (voicelog), once every project is bound. A voice write the
// gate refuses (a member who may not manage voice in every project, a tool,
// an agent) stands as a suggestion in the project's log. These routes list a
// project's voice suggestions and let a member who manages voice keep one,
// which records its write again under them, or drop it. Both are operations
// in the log; the rows follow.

// registerVoiceSuggestionRoutes adds the suggestion routes under the project
// group /:ws.
func (s *Server) registerVoiceSuggestionRoutes(g *echo.Group) {
	g.GET("/:id/voice/suggestions", s.HandleListVoiceSuggestions)
	g.POST("/:id/voice/suggestions/:op/keep", s.HandleKeepVoiceSuggestion)
	g.POST("/:id/voice/suggestions/:op/drop", s.HandleDropVoiceSuggestion)
}

// VoiceSuggestion is one voice write awaiting review.
type VoiceSuggestion struct {
	ID string `json:"id"`
	// By is the member who made it, and Tool the tool when one acted for
	// them.
	By     string                `json:"by"`
	Tool   string                `json:"tool,omitempty"`
	At     time.Time             `json:"at"`
	Change projector.VoiceChange `json:"change"`
	// Voice is the question the write waits with: what keeping it changes in
	// the voice now, and the revision a keep names. It is absent for a write no
	// question carries, whose keep records Change as it is.
	Voice *screentypes.VoiceQuestionDTO `json:"voice,omitempty"`
}

// voiceKeepRequest is the body of POST /:ws/:id/voice/suggestions/:op/keep.
type voiceKeepRequest struct {
	// Revision is the revision of the question the write waits with
	// (VoiceSuggestion.Voice). Another one is refused with 409.
	Revision string `json:"revision,omitempty"`
}

// VoiceSuggestionsResponse lists a project's voice suggestions, oldest first.
type VoiceSuggestionsResponse struct {
	Suggestions []VoiceSuggestion `json:"suggestions"`
}

// errVoiceNotProjected is a workspace whose voice rows are not folded from
// the logs: a deployment whose voice store and logs do not share a database.
var errVoiceNotProjected = errors.New("the workspace's voice profiles are not kept in the projects' logs")

// projectVoiceSuggestions folds a project's workspace voice and returns the
// project's voice suggestions, where their steps are read from, and who made
// each.
func (s *Server) projectVoiceSuggestions(ctx context.Context, projectID string) ([]workspace.Op, *projectLogView, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, noSuchProject(err)
	}
	if proj == nil || proj.WorkspaceID == "" {
		return nil, nil, errors.New("the project is in no workspace")
	}
	cs, ok := postgresContentStore(s.ContentStore)
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	if !ok || !vok || vs.DB() != cs.DB() {
		return nil, nil, errVoiceNotProjected
	}
	folded, err := s.voiceLog(proj.WorkspaceID, cs).Fold(ctx, cs.DB())
	if err != nil {
		return nil, nil, err
	}
	objects, ok := s.contextObjects()
	if !ok {
		return nil, nil, errors.New("context objects not configured")
	}
	reader := termslog.GatedReader(objects, projectID, nil)
	var ops []workspace.Op
	for _, sg := range folded.Suggestions[projectID] {
		if sg.Payload != nil {
			ops = append(ops, sg)
		}
	}
	return ops, &projectLogView{reader: reader, by: folded.SuggestedBy}, nil
}

// HandleListVoiceSuggestions answers GET /:ws/:id/voice/suggestions.
func (s *Server) HandleListVoiceSuggestions(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	ops, view, err := s.projectVoiceSuggestions(ctx, c.Param("id"))
	if errors.Is(err, errVoiceNotProjected) {
		return c.JSON(http.StatusOK, VoiceSuggestionsResponse{Suggestions: []VoiceSuggestion{}})
	}
	if err != nil {
		return projectErr(c, err)
	}
	out := VoiceSuggestionsResponse{Suggestions: []VoiceSuggestion{}}
	if len(ops) == 0 {
		return c.JSON(http.StatusOK, out)
	}
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	questions := st.questions()
	reads := &storeReads{LogReader: view.reader}
	for _, sg := range ops {
		change, err := projector.VoiceChangeOf(ctx, reads, sg)
		if err != nil {
			if reads.failed != nil {
				return serverErr(c, reads.failed)
			}
			slog.WarnContext(ctx, "a suggested voice cannot be read, so it is left out of the list",
				"project", c.Param("id"), "op", sg.ID, "error", err)
			continue
		}
		by := view.by[sg.ID]
		row := VoiceSuggestion{ID: sg.ID, By: by.UserID, Tool: by.Tool, At: sg.At, Change: change}
		if d, ok := questionOnWrite(questions, sg.ID); ok {
			row.Voice = screens.VoiceQuestionFrom(d.Voice)
		}
		out.Suggestions = append(out.Suggestions, row)
	}
	return c.JSON(http.StatusOK, out)
}

// HandleKeepVoiceSuggestion answers POST /:ws/:id/voice/suggestions/:op/keep.
func (s *Server) HandleKeepVoiceSuggestion(c *echo.Context) error {
	return s.resolveVoiceSuggestion(c, projector.OriginKeep)
}

// HandleDropVoiceSuggestion answers POST /:ws/:id/voice/suggestions/:op/drop.
func (s *Server) HandleDropVoiceSuggestion(c *echo.Context) error {
	return s.resolveVoiceSuggestion(c, projector.OriginDrop)
}

// resolveVoiceSuggestion records a keep or a drop of one voice suggestion
// under the member, in the project's log, and brings the rows to the logs.
func (s *Server) resolveVoiceSuggestion(c *echo.Context, by string) error {
	// A keep or a drop by a member who may not decide it stands as a
	// suggestion (admission); only a viewer is refused here.
	if _, err := s.requireContextWrite(c, c.Param("id"), platauth.PermManageVoice); err != nil {
		return err
	}
	var req voiceKeepRequest
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		}
	}
	ctx := c.Request().Context()
	projectID := c.Param("id")
	ops, view, err := s.projectVoiceSuggestions(ctx, projectID)
	if errors.Is(err, errVoiceNotProjected) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such suggestion awaiting review"})
	}
	if err != nil {
		return projectErr(c, err)
	}
	var target *workspace.Op
	for i := range ops {
		if ops[i].ID == c.Param("op") {
			target = &ops[i]
		}
	}
	if target == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such suggestion awaiting review"})
	}
	if answered, resp := s.answerVoiceQuestion(c, target.ID, by == projector.OriginKeep, req.Revision); answered {
		return resp
	}
	var op workspace.Op
	if by == projector.OriginKeep {
		op, err = projector.KeepSuggestion(ctx, view.reader, *target, time.Now())
	} else {
		op, err = projector.DropSuggestion(*target, time.Now())
	}
	if err != nil {
		return serverErr(c, err)
	}
	member, err := s.memberEverywhere(c, s.ledgerMemberOf(c))
	if err != nil {
		return err
	}
	objects, _ := s.contextObjects()
	log := &contextLog{
		objects: objects, cache: s.contextLogs.project(projectID), project: projectID,
		member: member, nameOf: s.ledgerName,
	}
	var judged contextop.Judged
	log.onJudged = func(j contextop.Judged) { judged = j }
	if _, err := log.Record(ctx, op); err != nil {
		if resp, ok := admissionRefusal(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}
	if len(judged.IDs(contextop.Suggested)) > 0 {
		return c.JSON(http.StatusAccepted, map[string]string{"status": "suggested", "op": op.ID})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.materializeVoice(ctx, wsID); err != nil {
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// questionOnWrite is the question a suggested voice write waits with.
func questionOnWrite(questions []rulesview.Decision, write string) (rulesview.Decision, bool) {
	i := slices.IndexFunc(questions, func(d rulesview.Decision) bool {
		return d.Voice != nil && slices.Contains(d.Voice.Writes, write)
	})
	if i < 0 {
		return rulesview.Decision{}, false
	}
	return questions[i], true
}

// answerVoiceQuestion answers the question a suggested voice write waits with
// (rulesview.VoiceQuestion), so the edit beside it is settled too and nobody
// is asked again. A keep names the revision of the question it was shown. It
// reports false for a write no question carries.
func (s *Server) answerVoiceQuestion(c *echo.Context, write string, accept bool, revision string) (answered bool, resp error) {
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return true, decideError(c, err)
	}
	d, ok := questionOnWrite(st.questions(), write)
	if !ok {
		return false, nil
	}
	plan, err := st.dropPlan(d)
	if accept {
		if err := d.Voice.Shown(revision); err != nil {
			return true, c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
		}
		plan, err = st.keepPlan(d, -1, "", rulesview.FormAnswer{})
	}
	if refusal, ok := errors.AsType[*decideRefusal](err); ok {
		return true, c.JSON(refusal.status, ErrorResponse{Error: refusal.msg, Code: refusal.code})
	}
	if err != nil {
		return true, serverErr(c, err)
	}
	if st.member, err = s.memberEverywhere(c, st.member); err != nil {
		return true, err
	}
	recorded, err := s.recordVoiceAnswer(ctx, st, plan, *d.Voice, accept)
	if err != nil {
		if refused, ok := refuseVoiceAnswer(c, err); ok {
			return true, refused
		}
		if resp, ok := admissionRefusal(c, err); ok {
			return true, resp
		}
		return true, serverErr(c, err)
	}
	s.emitDecidedContext(c, st, d.ID, recorded)
	if len(recorded.judged.IDs(contextop.Suggested)) > 0 {
		return true, c.JSON(http.StatusAccepted, map[string]string{"status": "suggested", "op": recorded.ops[0].ID})
	}
	return true, c.NoContent(http.StatusNoContent)
}

// HandleRebuildVoice answers POST /:ws/voice-profiles/rebuild: it brings the
// workspace's voice rows to what the admitted operations of its projects'
// logs fold to, and drops every row they give no account of.
func (s *Server) HandleRebuildVoice(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	cs, ok := postgresContentStore(s.ContentStore)
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	if !ok || !vok || vs.DB() != cs.DB() {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errVoiceNotProjected.Error()})
	}
	if err := s.voiceLog(wsID, cs).MaterializeStore(c.Request().Context(), vs); err != nil {
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
