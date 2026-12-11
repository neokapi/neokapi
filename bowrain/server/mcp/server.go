// Package mcp provides a cloud MCP (Model Context Protocol) server that
// exposes voice resources, tools, and prompts via Streamable HTTP.
package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"

	"github.com/labstack/echo/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/flow"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/registry"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// MemoryResolver provides workspace-scoped content memory access.
type MemoryResolver interface {
	GetMemory(workspaceID string) (memory.Store, error)
}

// TermsResolver provides workspace-scoped terminology access.
type TermsResolver interface {
	GetTB(workspaceID string) (terms.Store, error)
}

// ConnectorResolver provides workspace-scoped connector access.
type ConnectorResolver interface {
	GetConnector(workspaceID, id string) (connector.IntegrationConnector, error)
	Fetch(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.FetchOptions) ([]*connector.ContentItem, error)
	Publish(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.PublishOptions) error
	ConnectorStatus(ctx context.Context, workspaceID, connectorID string) (*venueconn.SyncStatus, error)
}

// MembershipChecker validates that an authenticated principal belongs to a
// workspace. It gates the client-supplied workspace_id that workspace-scoped
// tools accept, so a caller cannot target a workspace they are not a member of.
type MembershipChecker interface {
	IsMember(ctx context.Context, workspaceID, userID string) bool
	// MemberWorkspaces lists the ids of the workspaces userID belongs to.
	MemberWorkspaces(ctx context.Context, userID string) ([]string, error)
}

// WorkspaceGrant is what a caller may do in a workspace: the permissions the
// workspace resolves for the member, narrowed by the scopes of the API token
// a JWT was exchanged for, and the tool when that token is a tool's.
type WorkspaceGrant struct {
	Permissions platauth.Permission
	// Tool and TokenID name the tool and its token when a tool token
	// signed the caller in. The tool is then who writes, for the member.
	Tool    string
	TokenID string
	// Principal is the caller as the routes resolve it, the token's scopes
	// applied. A write tool carries it, so admission judges the write by
	// what the caller may do rather than by the member's role alone.
	Principal *principal.Principal
}

// PermissionChecker resolves a caller's grant in a workspace, as the HTTP
// routes resolve it. tokenID is the API token a JWT was exchanged for, empty
// for a person's own sign-in. A token that no longer stands, or whose scopes
// cannot be read, is an error. A membership checker that is no
// PermissionChecker admits no write tool.
type PermissionChecker interface {
	WorkspaceGrant(ctx context.Context, workspaceID, userID, tokenID string) (WorkspaceGrant, error)
}

// APITokenVerifier authenticates an API token (bwt_) sent as the bearer
// token, as the REST routes do. A membership checker that is one lets an API
// token call the MCP endpoint: its scopes narrow what a write tool may do,
// and a tool token's writes are judged as the tool's (PermissionChecker).
type APITokenVerifier interface {
	VerifyAPIToken(ctx context.Context, token string) (APITokenIdentity, error)
}

// APITokenIdentity is who an API token acts for.
type APITokenIdentity struct {
	UserID, TokenID, Email, Name string
	// Expires is when the token stops standing, zero for never.
	Expires time.Time
}

// apiTokenPrefix starts every API token.
const apiTokenPrefix = "bwt_"

// SandboxExecutor runs code in an isolated environment.
type SandboxExecutor interface {
	Execute(ctx context.Context, req SandboxRequest) (*SandboxResult, error)
}

// SandboxRequest describes code to execute in a sandbox.
type SandboxRequest struct {
	Language string            // "python", "bash", "node"
	Code     string            // script source
	Files    map[string][]byte // input files
	Env      map[string]string // environment variables
}

// SandboxResult holds the output of a sandbox execution.
type SandboxResult struct {
	Stdout   string // captured stdout
	Stderr   string // captured stderr
	ExitCode int
}

// MCPServer wraps the MCP protocol server with voice resources and tools.
type MCPServer struct {
	voiceStore     coreprofile.Store
	contentStore   store.ContentStore
	wsDefault      voicescope.WorkspaceDefault
	memoryResolver MemoryResolver
	tbResolver     TermsResolver
	proposer       ChangeSetProposer
	connResolver   ConnectorResolver
	membership     MembershipChecker
	sandbox        SandboxExecutor
	toolReg        *registry.ToolRegistry
	flowCatalog    FlowCatalog
	flowRunner     FlowRunner
	tracker        EventTracker
	changes        ChangeServiceFactory
	server         *mcp.Server
	handler        http.Handler
	metadata       *oauthex.ProtectedResourceMetadata
}

// Config holds configuration for the MCP server.
type Config struct {
	// JWTSecret is the secret that validates Bowrain JWT tokens.
	// When empty, the MCP server runs without authentication.
	JWTSecret string

	// OIDCIssuerURL is the Keycloak issuer URL (e.g., "https://auth.bowrain.cloud/realms/bowrain").
	// Used in the OAuth 2.0 protected resource metadata.
	OIDCIssuerURL string

	// PublicURL is the public-facing URL of the Bowrain server
	// (e.g., "https://api.bowrain.cloud"). Used as the resource identifier
	// in OAuth metadata.
	PublicURL string
}

// Option configures optional MCPServer dependencies.
type Option func(*MCPServer)

// WithMemoryResolver adds workspace-scoped content memory access.
func WithMemoryResolver(r MemoryResolver) Option {
	return func(s *MCPServer) { s.memoryResolver = r }
}

// WithTermsResolver adds workspace-scoped terms access.
func WithTermsResolver(r TermsResolver) Option {
	return func(s *MCPServer) { s.tbResolver = r }
}

// WithConnectorResolver adds connector access.
func WithConnectorResolver(r ConnectorResolver) Option {
	return func(s *MCPServer) { s.connResolver = r }
}

// WithMembershipChecker enables workspace-membership enforcement on the
// workspace-scoped tools (content memory, terms, connector). When unset (single-user /
// no-auth deployments), no enforcement is applied.
func WithMembershipChecker(m MembershipChecker) Option {
	return func(s *MCPServer) { s.membership = m }
}

// authorizeWorkspace rejects a workspace-scoped tool call whose authenticated
// principal is not a member of workspaceID, so a client-supplied workspace_id
// is validated against the caller's identity rather than trusted.
func (s *MCPServer) authorizeWorkspace(ctx context.Context, req *mcp.CallToolRequest, workspaceID string) error {
	return s.authorizeWorkspaceForUser(ctx, workspaceID, callerID(req))
}

func (s *MCPServer) authorizeWorkspaceForUser(ctx context.Context, workspaceID, userID string) error {
	if s.membership == nil {
		return nil // no-auth / single-user deployment: no enforcement
	}
	if userID == "" || workspaceID == "" || !s.membership.IsMember(ctx, workspaceID, userID) {
		return fmt.Errorf("not authorized for workspace %q", workspaceID)
	}
	return nil
}

// authorizeWorkspaceWrite is authorizeWorkspace for a tool that writes: the
// caller must hold perm in the workspace, as the equivalent HTTP route
// requires it, from their effective permissions with the token's scopes
// applied. The returned context names the caller (and the tool, for a tool
// token) as who writes, so the review gate judges the write as theirs.
func (s *MCPServer) authorizeWorkspaceWrite(ctx context.Context, req *mcp.CallToolRequest, workspaceID string, perm platauth.Permission) (context.Context, error) {
	userID := callerID(req)
	if s.membership == nil {
		// No-auth / single-user deployment: no enforcement, and the caller,
		// when there is one, still writes as themselves.
		if userID != "" {
			ctx = platev.WithActor(ctx, userID, "")
		}
		return ctx, nil
	}
	if err := s.authorizeWorkspaceForUser(ctx, workspaceID, userID); err != nil {
		return ctx, err
	}
	pc, ok := s.membership.(PermissionChecker)
	if !ok {
		return ctx, fmt.Errorf("not authorized to write in workspace %q: this server cannot resolve permissions", workspaceID)
	}
	grant, err := pc.WorkspaceGrant(ctx, workspaceID, userID, callerTokenID(req))
	if err != nil {
		slog.WarnContext(ctx, "mcp: write refused", "workspace_id", workspaceID, "user_id", userID, "error", err)
		return ctx, fmt.Errorf("not authorized to write in workspace %q", workspaceID)
	}
	if !grant.Permissions.Has(perm) {
		return ctx, fmt.Errorf("not authorized to write in workspace %q: the write needs %s", workspaceID, perm)
	}
	return s.actAs(ctx, userID, grant), nil
}

// authorizeContextWrite is authorizeWorkspaceWrite for a write to context
// state, which admission judges where it lands: any member who may write to
// the workspace passes, and a governed write its caller may not make stands
// as a suggestion. A viewer is refused.
func (s *MCPServer) authorizeContextWrite(ctx context.Context, req *mcp.CallToolRequest, workspaceID string) (context.Context, error) {
	userID := callerID(req)
	if s.membership == nil {
		return s.authorizeWorkspaceWrite(ctx, req, workspaceID, 0)
	}
	if err := s.authorizeWorkspaceForUser(ctx, workspaceID, userID); err != nil {
		return ctx, err
	}
	pc, ok := s.membership.(PermissionChecker)
	if !ok {
		return ctx, fmt.Errorf("not authorized to write in workspace %q: this server cannot resolve permissions", workspaceID)
	}
	grant, err := pc.WorkspaceGrant(ctx, workspaceID, userID, callerTokenID(req))
	if err != nil {
		slog.WarnContext(ctx, "mcp: write refused", "workspace_id", workspaceID, "user_id", userID, "error", err)
		return ctx, fmt.Errorf("not authorized to write in workspace %q", workspaceID)
	}
	if grant.Permissions&admission.WritePermission == 0 {
		return ctx, fmt.Errorf("not authorized to write in workspace %q", workspaceID)
	}
	return s.actAs(ctx, userID, grant), nil
}

// actAs returns ctx naming the caller, and the tool its token acts as, as who
// writes.
func (s *MCPServer) actAs(ctx context.Context, userID string, grant WorkspaceGrant) context.Context {
	ctx = platev.WithActor(ctx, userID, "")
	if grant.Tool != "" {
		ctx = platev.WithTool(ctx, platev.Tool{Name: grant.Tool, TokenID: grant.TokenID})
	}
	if grant.Principal != nil {
		ctx = principal.WithContext(ctx, *grant.Principal)
	}
	return ctx
}

// WithSandbox adds sandbox code execution.
func WithSandbox(e SandboxExecutor) Option {
	return func(s *MCPServer) { s.sandbox = e }
}

// WithWorkspaceDefault supplies the workspace-level default voice profile
// lookup, forming the base rung of the scoring tools' resolution ladder. When
// unset, the workspace default is skipped and resolution stops at the project.
func WithWorkspaceDefault(wd voicescope.WorkspaceDefault) Option {
	return func(s *MCPServer) { s.wsDefault = wd }
}

// WithToolRegistry adds the tool registry for flow resolution.
func WithToolRegistry(r *registry.ToolRegistry) Option {
	return func(s *MCPServer) { s.toolReg = r }
}

// FlowCatalog resolves the flows a project can run: the built-in catalog plus
// the project's stored definitions. *service.FlowCatalog satisfies it.
type FlowCatalog interface {
	List(ctx context.Context, projectID string) ([]flow.FlowDefinition, error)
	Get(ctx context.Context, projectID, flowID string) (*flow.FlowDefinition, error)
}

// FlowRunner runs a resolved flow over a project's stored content.
// *service.FlowService satisfies it.
type FlowRunner interface {
	RunFlow(ctx context.Context, run service.FlowRun) (service.FlowRunResult, error)
}

// WithFlowCatalog sets the catalog the flow tools resolve flow ids through.
func WithFlowCatalog(c FlowCatalog) Option {
	return func(s *MCPServer) { s.flowCatalog = c }
}

// WithFlowRunner sets the runner behind the run_flow tool.
func WithFlowRunner(r FlowRunner) Option {
	return func(s *MCPServer) { s.flowRunner = r }
}

// NewMCPServer creates a new MCP server with voice capabilities.
func NewMCPServer(voiceStore coreprofile.Store, cfg Config) (*MCPServer, error) {
	return NewMCPServerWithStore(voiceStore, nil, cfg)
}

// NewMCPServerWithStore creates a new MCP server with voice and
// content/flow/content memory/terms/connector tools for @bravo agent access.
func NewMCPServerWithStore(voiceStore coreprofile.Store, contentStore store.ContentStore, cfg Config, opts ...Option) (*MCPServer, error) {
	s := mcp.NewServer(
		&mcp.Implementation{
			Name:    "bowrain",
			Version: "1.0.0",
		},
		nil,
	)

	ms := &MCPServer{
		voiceStore:   voiceStore,
		contentStore: contentStore,
		server:       s,
	}

	for _, opt := range opts {
		opt(ms)
	}

	// Register MCP capabilities.
	ms.registerResources()
	ms.registerPhase1Tools()
	ms.registerPhase2Tools()
	ms.registerLoopTools() // correction-learning loop: candidates, promote, blast-radius
	ms.registerPrompts()

	// Register expanded tools for @bravo agent (Bowrain AD-016).
	if contentStore != nil {
		ms.registerContentTools()
		ms.registerEditTools()
		ms.registerFlowTools()
		ms.registerMemoryTools()
		ms.registerTermsTools()
		ms.registerConnectorTools()
	}
	if ms.sandbox != nil {
		ms.registerSandboxTools()
	}

	// Every MCP method gets a span inside the HTTP request's transaction, so a
	// slow agent call is attributable to the method rather than to "the MCP
	// endpoint". Installed unconditionally; it is a no-op without Sentry.
	s.AddReceivingMiddleware(ms.tracingMiddleware())

	// Install analytics middleware when a tracker is configured.
	if ms.tracker != nil {
		s.AddReceivingMiddleware(ms.analyticsMiddleware())
	}

	// Create Streamable HTTP handler.
	streamableHandler := mcp.NewStreamableHTTPHandler(
		func(r *http.Request) *mcp.Server { return s },
		nil,
	)

	// Build OAuth 2.0 protected resource metadata (RFC 9728).
	resourceURL := cfg.PublicURL
	if resourceURL == "" {
		resourceURL = "https://localhost:8080"
	}
	ms.metadata = &oauthex.ProtectedResourceMetadata{
		Resource:               resourceURL + "/mcp/",
		ResourceName:           "Bowrain Voice MCP Server",
		BearerMethodsSupported: []string{"header"},
		ScopesSupported:        []string{"brand:read", "brand:write"},
	}
	if cfg.OIDCIssuerURL != "" {
		ms.metadata.AuthorizationServers = []string{cfg.OIDCIssuerURL}
	}

	// Wrap with OAuth 2.1 bearer token validation when JWTSecret is configured.
	if cfg.JWTSecret != "" {
		verifier := keycloakTokenVerifier(cfg.JWTSecret)
		if v, ok := ms.membership.(APITokenVerifier); ok {
			verifier = withAPITokens(verifier, v)
		}
		authMiddleware := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL: resourceURL + "/.well-known/oauth-protected-resource",
		})
		ms.handler = authMiddleware(streamableHandler)
	} else {
		ms.handler = streamableHandler
	}

	return ms, nil
}

// keycloakTokenVerifier returns an auth.TokenVerifier that validates Bowrain
// JWT tokens (the same tokens used by the REST API).
func keycloakTokenVerifier(jwtSecret string) auth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*auth.TokenInfo, error) {
		claims, err := platauth.ValidateToken(token, jwtSecret)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", auth.ErrInvalidToken, err)
		}
		return &auth.TokenInfo{
			UserID:     claims.Subject,
			Expiration: claims.ExpiresAt.Time,
			Extra: map[string]any{
				"email": claims.Email,
				"name":  claims.Name,
				// The API token a JWT was exchanged for: its scopes narrow
				// what a write tool may do (authorizeWorkspaceWrite).
				tokenIDKey: claims.TokenID,
			},
		}, nil
	}
}

// withAPITokens returns a verifier that authenticates an API token through v
// and any other token through next.
func withAPITokens(next auth.TokenVerifier, v APITokenVerifier) auth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*auth.TokenInfo, error) {
		if !strings.HasPrefix(token, apiTokenPrefix) {
			return next(ctx, token, req)
		}
		id, err := v.VerifyAPIToken(ctx, token)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", auth.ErrInvalidToken, err)
		}
		expires := id.Expires
		if expires.IsZero() {
			// The SDK refuses a token with no expiry. Every request is
			// verified again, so a token that never lapses stands for this
			// request alone.
			expires = time.Now().Add(time.Hour)
		}
		return &auth.TokenInfo{
			UserID:     id.UserID,
			Expiration: expires,
			Extra: map[string]any{
				"email":    id.Email,
				"name":     id.Name,
				tokenIDKey: id.TokenID,
			},
		}, nil
	}
}

// Handler returns the HTTP handler for mounting on Echo.
func (s *MCPServer) Handler() http.Handler {
	return s.handler
}

// mcpMethods are the methods the MCP endpoint is routed for. Any other method
// is answered 405 Method Not Allowed by the router.
var mcpMethods = []string{
	http.MethodConnect,
	http.MethodDelete,
	http.MethodGet,
	http.MethodHead,
	http.MethodOptions,
	http.MethodPatch,
	http.MethodPost,
	echo.PROPFIND,
	http.MethodPut,
	http.MethodTrace,
	echo.REPORT,
}

// RegisterRoutes mounts the MCP handler and OAuth metadata on the Echo server.
func (s *MCPServer) RegisterRoutes(e *echo.Echo) {
	// MCP Streamable HTTP endpoint (with optional auth).
	e.Match(mcpMethods, "/mcp/*", echo.WrapHandler(http.StripPrefix("/mcp", s.handler)))

	// OAuth 2.0 protected resource metadata (RFC 9728).
	e.GET("/.well-known/oauth-protected-resource",
		echo.WrapHandler(auth.ProtectedResourceMetadataHandler(s.metadata)))
}
