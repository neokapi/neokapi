package server

import (
	"context"
	"log/slog"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/contextchange"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/workspace"
)

// emitContextChange publishes a context change made through the request,
// attributed to the signed-in member, with the agent or the tool that made it
// for them under its own name. The audit logger and the activity recorder
// record it. A change that counts no item is not published.
func (s *Server) emitContextChange(c *echo.Context, evType platev.EventType, projectID, resourceID string, change platev.ContextChange) {
	if s.EventBus == nil || change.Counts.Total() == 0 {
		return
	}
	if change.WorkspaceSlug == "" {
		change.WorkspaceSlug = c.Param("ws")
	}
	member, _ := c.Get("name").(string)
	change.BySignedIn(member)
	if resourceID == "" {
		resourceID = projectID
	}
	s.emitAudit(c, auditEvent{
		Type:         evType,
		ProjectID:    projectID,
		ResourceType: contextchange.ResourceType,
		ResourceID:   resourceID,
		Data:         change.Data(),
	})
}

// emitPushedContext publishes the context change a push of context objects
// made: what admission decided about the operations of batch, and the binding
// when the push bound the project's context to its key.
func (s *Server) emitPushedContext(c *echo.Context, cos platstore.ContextObjectStore, projectID string, judged contextop.Judged, batch []workspace.Op, bound bool) {
	if s.EventBus == nil {
		return
	}
	subjects := s.pushedSubjects(c.Request().Context(), cos, projectID, batch)
	s.emitContextChange(c, platev.EventContextRecorded, projectID, "", contextchange.Pushed(judged, batch, subjects, bound))
}

// pushedSubjects names what the operations of a stored push are about. The
// project's log is read when one acts on an operation the push does not
// carry. The push stands when that read fails: the item is then counted as a
// decision and not named.
func (s *Server) pushedSubjects(ctx context.Context, cos platstore.ContextObjectStore, projectID string, batch []workspace.Op) contextchange.Subjects {
	if !contextchange.ActsOnHeld(batch) {
		return contextchange.SubjectsIn(batch)
	}
	_, log, err := s.contextLogs.project(projectID).read(ctx, cos, projectID)
	if err != nil {
		slog.WarnContext(ctx, "read a project's log to name what a push changed", "project_id", projectID, "error", err)
	}
	return contextchange.SubjectsIn(log, batch)
}

// emitDecidedContext publishes the context change one answer made. The item
// is the suggestion the answer was given to.
func (s *Server) emitDecidedContext(c *echo.Context, st *decideState, answered string, recorded recordedPlan) {
	change := contextchange.Decided(recorded.judged, recorded.ops, func(id string) (optypes.Subject, bool) {
		r, ok := st.byID[id]
		return r.Subject, ok
	})
	if recorded.voice != "" {
		change = contextchange.OnVoice(change, recorded.voice)
	}
	change.ItemID = answered
	if recorded.tookEffect() {
		change.ProposedBy = othersThan(c, recorded.proposers)
	}
	s.emitContextChange(c, platev.EventContextRecorded, st.project.ID, answered, change)
}

// othersThan is users without the caller, each once: who proposed what the
// caller approved, when that was someone else.
func othersThan(c *echo.Context, users []string) []string {
	caller, _ := c.Get("user_id").(string)
	var out []string
	for _, id := range users {
		if id != caller && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// emitApprovedContext publishes the one context change an approval made in a
// project, however many operations it put in force: as the member who approved
// them, naming the others who proposed them. answered is the item the approval
// was given to, or empty when it names none, and basis the ground of the
// approval, empty for a merge, whose approval was told before.
func (s *Server) emitApprovedContext(c *echo.Context, projectID, answered string, basis contextop.ReviewBasis, released ...admission.Released) {
	var ops []workspace.Op
	var logs [][]workspace.Op
	var senders []string
	for _, r := range released {
		ops, logs, senders = append(ops, r.Ops...), append(logs, r.Log), append(senders, r.Senders...)
	}
	change := contextchange.Approved(ops, contextchange.SubjectsIn(logs...))
	change.ProposedBy = othersThan(c, senders)
	if basis == contextop.BasisSoloOwner {
		change.ReviewBasis = string(basis)
	}
	if answered != "" {
		change.ItemID = answered
	}
	s.emitContextChange(c, platev.EventContextRecorded, projectID, change.ItemID, change)
}

// voiceRuleChange is the context change a decision about one voice rule
// makes: the rule's term is its id, and the profile it was decided for rides
// in the event's detail.
func voiceRuleChange(c *echo.Context, op platev.ContextOperation, term string) platev.ContextChange {
	name, _ := c.Get("name").(string)
	counts := platev.ContextCounts{}
	counts.Add(platev.ContextItemVoiceRule, op, 1)
	return platev.ContextChange{
		WorkspaceSlug: c.Param("ws"),
		ActorKind:     platev.ContextActorPerson,
		ActorName:     name,
		Source:        contextchange.SourceVoice,
		ItemID:        term,
		Counts:        counts,
		Samples:       []platev.ContextSample{{Kind: platev.ContextItemVoiceRule, Operation: op, Term: term}},
	}
}

// voiceProfileChange is the context change an edit of a whole voice profile
// makes.
func voiceProfileChange(c *echo.Context, profileID string) platev.ContextChange {
	counts := platev.ContextCounts{}
	counts.Add(platev.ContextItemVoiceProfile, platev.ContextOpEdit, 1)
	return platev.ContextChange{
		WorkspaceSlug: c.Param("ws"),
		ActorKind:     platev.ContextActorPerson,
		Source:        contextchange.SourceVoice,
		ItemID:        profileID,
		Counts:        counts,
	}
}

// voiceProfileData is the event detail of an edit of a whole voice profile:
// detail with the context change the edit makes written beside it.
func voiceProfileData(c *echo.Context, profileID string, detail map[string]string) map[string]string {
	change := voiceProfileChange(c, profileID)
	change.Extra = detail
	return platev.StampTool(c.Request().Context(), change.Data())
}
