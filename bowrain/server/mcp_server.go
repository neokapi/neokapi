package server

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/changes"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	"github.com/neokapi/neokapi/bowrain/service"
)

// newMCPServer builds the MCP server over the server's stores and services.
func (s *Server) newMCPServer() (*mcpserver.MCPServer, error) {
	mcpCfg := mcpserver.Config{
		JWTSecret:     s.Config.JWTSecret,
		OIDCIssuerURL: s.Config.OIDCIssuerURL,
		// RFC 9728 resource metadata uses the server's public address. The identity
		// provider is listed separately through OIDCIssuerURL.
		PublicURL: s.Config.AppPublicURL,
	}
	var mcpOpts []mcpserver.Option
	if s.wsStores != nil {
		mcpOpts = append(mcpOpts,
			mcpserver.WithMemoryResolver(&memoryResolverAdapter{s: s}),
			mcpserver.WithTermsResolver(&tbResolverAdapter{s: s}),
			mcpserver.WithChangeSetProposer(&changeSetProposerAdapter{s: s}),
		)
	}
	if s.Services != nil && s.Services.Connector != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithConnectorResolver(s.Services.Connector))
	}
	// Enforce workspace membership on the workspace-scoped MCP tools so a
	// client-supplied workspace_id can't be used to reach another tenant.
	if s.AuthStore != nil && s.Config.JWTSecret != "" {
		mcpOpts = append(mcpOpts, mcpserver.WithMembershipChecker(&mcpMembershipAdapter{auth: s.AuthStore, s: s}))
	}
	// Base rung of the voice resolution ladder: the workspace default
	// profile, resolved from the workspace record when no more-specific
	// (project/stream/collection) binding is bound on a scoring call.
	if s.AuthStore != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithWorkspaceDefault(&mcpWorkspaceDefaultAdapter{auth: s.AuthStore}))
	}
	if s.ToolRegistry != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithToolRegistry(s.ToolRegistry))
	}
	// The flow tools resolve and run flows the way the automation
	// executor does: the same catalog and the same store-backed runner.
	mcpOpts = append(mcpOpts, mcpserver.WithFlowCatalog(s.flowCatalog()))
	if s.Services != nil && s.Services.Flow != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithFlowRunner(&mcpFlowRunner{s: s}))
	}
	if s.PostHogClient != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithEventTracker(&eventTrackerAdapter{client: s.PostHogClient}))
	}
	// The edit tools read and change a stream through the change service,
	// held to what the signed-in user may do on the project.
	if s.ContentStore != nil {
		mcpOpts = append(mcpOpts, mcpserver.WithChangeService(s.mcpChangeService))
		if s.Services != nil {
			mcpOpts = append(mcpOpts, mcpserver.WithProjectCreator(func(ctx context.Context, p *store.Project) error {
				return createRefusal(s.createProjectAs(ctx, platev.ActorFromContext(ctx), p))
			}))
			mcpOpts = append(mcpOpts, mcpserver.WithTargetLanguagesEditor(s.mcpSetTargetLanguages))
		}
	}
	return mcpserver.NewMCPServerWithStore(s.VoiceStore, s.ContentStore, mcpCfg, mcpOpts...)
}

// createRefusal is err as a refusal when it says why the project cannot be made.
func createRefusal(err error) error {
	if limit, ok := errors.AsType[*projectLimitError](err); ok {
		return refusal.New(apierror.MessageFor("project_limit_reached", map[string]any{"current": limit.Current, "limit": limit.Limit}))
	}
	if errors.Is(err, principal.ErrNoMember) || errors.Is(err, principal.ErrNotPermitted) {
		return refusal.New("your role in this workspace does not include making a project")
	}
	return err
}

// mcpFlowRunner runs a flow an MCP caller asked for, holding each write the
// flow makes to the caller's permissions on the project, as apply_edits holds
// the caller's own change sets. A write the caller may not make is left out.
type mcpFlowRunner struct{ s *Server }

func (r *mcpFlowRunner) RunFlow(ctx context.Context, run service.FlowRun) (service.FlowRunResult, error) {
	if r.s.AuthStore != nil {
		p, ok := principal.FromContext(ctx)
		if !ok {
			return service.FlowRunResult{}, refusal.New("the caller's permissions are unknown, so the flow may write nothing")
		}
		proj, err := r.s.ContentStore.GetProject(ctx, run.ProjectID)
		if err != nil {
			return service.FlowRunResult{}, err
		}
		stream := run.Stream
		if stream == "" {
			stream = "main"
		}
		policy := &streamPolicy{
			ctx: ctx, s: r.s, proj: proj, stream: stream, wsID: proj.WorkspaceID,
			sender:   changeSender{userID: p.UserID, name: p.UserID, allows: principalAllows(p)},
			rows:     newRowLookup(r.s, proj.ID, stream),
			onBehalf: true,
		}
		run.Judge = &changes.Judge{Policy: policy, Meta: policy.permitMeta}
	}
	return r.s.Services.Flow.RunFlow(ctx, run)
}

// mcpSetTargetLanguages changes a project's target languages for the MCP
// update_project tool, as the principal the call carries. A project whose
// recipe owns the list gets a governance write over its head and a pending
// recipe change, as a change made in the web does.
func (s *Server) mcpSetTargetLanguages(ctx context.Context, proj *store.Project, targets []string) (bool, error) {
	p, ok := principal.FromContext(ctx)
	if !ok && s.AuthStore == nil {
		p, ok = unguardedPrincipal(requestActor{Kind: actorKindPerson, UserID: platev.ActorFromContext(ctx)}, proj.ID), true
	}
	if !ok {
		return false, refusal.New("the caller's permissions are unknown, so the project is left as it is")
	}
	member := LedgerMember{UserID: p.UserID, Permissions: p.Project, Reach: p.Coordinates, Tool: p.Tool, TokenID: p.TokenID, Principal: &p}
	_, governed, err := s.editRecipeOwned(ctx, proj, member, p.UserID, "mcp", p.UserID, targets, nil)
	if r, ok := errors.AsType[*recipeOwnedRefusal](err); ok {
		if r.code != "" {
			return governed, refusal.Newf("%s: %s", r.code, r.msg)
		}
		return governed, refusal.New(r.msg)
	}
	return governed, err
}
