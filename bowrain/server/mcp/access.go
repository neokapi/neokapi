package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// subject is what a tool, resource or prompt acts on, and so what the
// caller's permissions are resolved on.
type subject string

const (
	// onNothing reads no workspace's data.
	onNothing subject = "nothing"
	// onMemberships lists what the caller belongs to.
	onMemberships subject = "memberships"
	// onWorkspace acts on the workspace the call names.
	onWorkspace subject = "workspace"
	// onProject acts on the project the call names, in its workspace.
	onProject subject = "project"
)

// access is what one tool, resource or prompt asks of its caller, as the REST
// route it matches does. A project whose content the caller may not view is
// not found, whatever a call needs. A zero need is left to a call that reads
// nothing of a workspace, lists what the caller belongs to, or is judged
// where it lands (suggests).
type access struct {
	on   subject
	need principal.Need
	// suggests marks a write to context state that admission judges where it
	// lands: any member who may write passes, and a governed write the caller
	// may not make stands as a suggestion.
	suggests bool
	// route is the REST route the call matches, whose check this is. Empty
	// where no route does the same.
	route string
}

func needs(p platauth.Permission) principal.Need { return principal.Need{Permission: p} }

// connectors is what using a connector takes: the permission on the workspace
// that holds the connector, and on the project it acts on.
var connectors = principal.Need{Permission: platauth.PermManageConnectors, Workspace: true}

// toolAccess declares what every tool asks of its caller. A tool missing here
// is refused wherever membership is enforced, and fails
// TestEveryCallDeclaresItsAccess.
var toolAccess = map[string]access{
	// Projects and content.
	"list_projects":   {on: onMemberships, route: "GET /:ws/projects"},
	"create_project":  {on: onWorkspace, need: needs(platauth.PermManageFiles), route: "POST /:ws/projects"},
	"get_project":     {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id"},
	"update_project":  {on: onProject, need: needs(platauth.PermManageProject), route: "PUT /:ws/:id"},
	"list_blocks":     {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id/blocks/:ref"},
	"get_block":       {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id/blocks/:ref/:bid"},
	"read_blocks":     {on: onProject, need: needs(platauth.PermViewContent), route: "POST /:ws/projects/:id/streams/:stream/changes/read"},
	"describe_format": {on: onProject, need: needs(platauth.PermViewContent), route: "POST /:ws/projects/:id/streams/:stream/changes/describe"},
	// Each operation of a change set is judged on its own by the stream's
	// policy, as the route judges it.
	"apply_edits":    {on: onProject, need: needs(platauth.PermViewContent), route: "POST /:ws/projects/:id/streams/:stream/changes"},
	"create_version": {on: onProject, need: needs(platauth.PermManageStreams), route: "POST /:ws/:id/tags"},
	"list_streams":   {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id/streams"},
	"diff_streams":   {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id/streams/:stream/diff"},
	"merge_stream":   {on: onProject, need: needs(platauth.PermManageStreams), route: "POST /:ws/:id/streams/:stream/merge"},

	// Flows. Each write a run_flow run makes is judged where it lands, by the
	// policy apply_edits uses, and a write the caller may not make is left
	// out.
	"list_flows":      {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/:id/flows"},
	"run_flow":        {on: onProject, need: needs(platauth.PermRunFlows)},
	"get_flow_status": {on: onNothing},

	// Connectors.
	"connector_pull":   {on: onProject, need: connectors, route: "POST /:ws/connectors/:id/fetch"},
	"connector_push":   {on: onProject, need: connectors, route: "POST /:ws/connectors/:id/publish"},
	"connector_status": {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/connectors/:id/status"},

	// Content memory and terms.
	"tm_search":   {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/translation-memory"},
	"tm_import":   {on: onWorkspace, need: needs(platauth.PermManageMemory), route: "POST /:ws/translation-memory"},
	"term_search": {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/concepts"},
	"term_add":    {on: onWorkspace, suggests: true, route: "POST /:ws/concepts"},

	// Voice.
	"list_profiles":          {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles"},
	"get_voice_guide":        {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
	"check_vocabulary":       {on: onWorkspace, need: needs(platauth.PermViewContent), route: "POST /:ws/voice-profiles/:id/check"},
	"score_voice_compliance": {on: onProject, need: needs(platauth.PermViewContent), route: "POST /:ws/voice-profiles/:id/check"},
	"suggest_corrections":    {on: onProject, need: needs(platauth.PermViewContent), route: "POST /:ws/voice-profiles/:id/check"},
	"rewrite_in_voice":       {on: onProject, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
	"get_suggested_rules":    {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/suggested-rules"},
	"promote_rule":           {on: onWorkspace, suggests: true, route: "POST /:ws/voice-profiles/:id/promote-rule"},
	"evaluate_rule":          {on: onProject, need: principal.Need{Permission: platauth.PermManageVoice, Workspace: true}, route: "POST /:ws/voice-profiles/:id/evaluate-rule"},
}

// resourceAccess and promptAccess declare the same for resource templates and
// prompts.
var (
	resourceAccess = map[string]access{
		"voice_profile":     {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
		"brand_vocabulary":  {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
		"brand_examples":    {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
		"brand_terminology": {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/concepts"},
	}
	promptAccess = map[string]access{
		"write_in_voice":   {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
		"rewrite_in_voice": {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
		"check_draft":      {on: onWorkspace, need: needs(platauth.PermViewContent), route: "GET /:ws/voice-profiles/:id"},
	}
)

// call is one use of a tool, resource or prompt: its name, what it asks for,
// and who is calling.
type call struct {
	name            string
	access          access
	declared        bool
	userID, tokenID string
}

// toolCall is a call of the named tool.
func toolCall(req *mcp.CallToolRequest, name string) call {
	a, ok := toolAccess[name]
	return call{name: name, access: a, declared: ok, userID: callerID(req), tokenID: callerTokenID(req)}
}

// resourceCall and promptCall are toolCall for a resource template and a
// prompt.
func resourceCall(extra *mcp.RequestExtra, name string) call {
	a, ok := resourceAccess[name]
	return call{name: name, access: a, declared: ok, userID: extraCaller(extra), tokenID: extraTokenID(extra)}
}

func promptCall(extra *mcp.RequestExtra, name string) call {
	a, ok := promptAccess[name]
	return call{name: name, access: a, declared: ok, userID: extraCaller(extra), tokenID: extraTokenID(extra)}
}

// ErrNotPermitted refuses a member of the workspace who does not hold what a
// call needs.
var ErrNotPermitted = errors.New("not permitted")

// authorize judges the caller on projectID in workspaceID, or on the
// workspace for an empty projectID. The returned context names the caller,
// and the tool a tool token acts as, as who writes. Someone who is no member
// of the workspace, or may not view the project, is principal.ErrNoMember,
// which each caller answers as not found. A deployment with no membership
// checker enforces nothing.
func (s *MCPServer) authorize(ctx context.Context, c call, workspaceID, projectID string) (context.Context, principal.Principal, error) {
	none := principal.Principal{}
	if s.membership == nil {
		return ctx, none, nil
	}
	if c.userID == "" || workspaceID == "" {
		return ctx, none, principal.ErrNoMember
	}
	if !c.declared {
		return ctx, none, fmt.Errorf("%w: %s is not available here", ErrNotPermitted, c.name)
	}
	p, err := s.membership.Authorize(ctx, Call{
		Name: c.name, UserID: c.userID, TokenID: c.tokenID,
		WorkspaceID: workspaceID, ProjectID: projectID, Need: c.access.need,
	})
	switch {
	case errors.Is(err, principal.ErrNoMember):
		return ctx, none, err
	case errors.Is(err, principal.ErrNotPermitted):
		return ctx, none, fmt.Errorf("%w: %s needs %s", ErrNotPermitted, c.name, c.access.need.Permission)
	case err != nil:
		slog.WarnContext(ctx, "mcp: call refused", "call", c.name, "workspace_id", workspaceID, "user_id", c.userID, "error", err)
		return ctx, none, fmt.Errorf("%w: your permissions could not be read", ErrNotPermitted)
	}
	if c.access.suggests && p.Workspace&admission.WritePermission == 0 {
		return ctx, none, fmt.Errorf("%w: %s writes to the workspace", ErrNotPermitted, c.name)
	}
	return s.actAs(ctx, p), p, nil
}

// inView is what the caller an authorized call's context carries may view of
// the workspace. A deployment with no membership checker shows everything.
func (s *MCPServer) inView(ctx context.Context, workspaceID string) (InView, error) {
	if s.membership == nil {
		return InView{All: true}, nil
	}
	p, _ := principal.FromContext(ctx)
	v, err := s.membership.InView(ctx, workspaceID, p.UserID, p.TokenID)
	if err != nil {
		slog.WarnContext(ctx, "mcp: projects in view could not be read", "workspace_id", workspaceID, "user_id", p.UserID, "error", err)
		return InView{}, fmt.Errorf("%w: your permissions could not be read", ErrNotPermitted)
	}
	return v, nil
}

// authorizeWorkspace judges a call on the workspace it names, so a
// client-supplied workspace_id is checked against the caller rather than
// trusted.
func (s *MCPServer) authorizeWorkspace(ctx context.Context, c call, workspaceID string) (context.Context, error) {
	ctx, _, err := s.authorize(ctx, c, workspaceID, "")
	if errors.Is(err, principal.ErrNoMember) {
		return ctx, fmt.Errorf("not authorized for workspace %q", workspaceID)
	}
	return ctx, err
}
