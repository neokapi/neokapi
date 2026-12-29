// Package mcp provides a cloud MCP (Model Context Protocol) server that
// exposes voice resources, tools, and prompts via Streamable HTTP.
package mcp

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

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
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/flow"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/registry"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/memory"
)

// MemoryResolver provides workspace-scoped content memory access.
type MemoryResolver interface {
	GetMemory(workspaceID string) (memory.Store, error)
}

// TermsResolver provides workspace-scoped terminology access.
type TermsResolver interface {
	GetTB(workspaceID string) (sqlterms.Store, error)
}

// ConnectorResolver provides workspace-scoped connector access.
type ConnectorResolver interface {
	Fetch(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.FetchOptions) ([]*connector.ContentItem, error)
	ConnectorStatus(ctx context.Context, workspaceID, connectorID string) (*venueconn.SyncStatus, error)
}

// MembershipChecker resolves and judges the principal behind a call. It gates
// the client-supplied workspace_id and project_id the tools accept.
type MembershipChecker interface {
	// IsMember reports whether userID belongs to workspaceID. With the API
	// token tokenID, it is also the workspace the token was minted in.
	IsMember(ctx context.Context, workspaceID, userID, tokenID string) (bool, error)
	// MemberWorkspaces lists the ids of the workspaces userID belongs to.
	// With the API token tokenID, it lists only the token's workspace.
	MemberWorkspaces(ctx context.Context, userID, tokenID string) ([]string, error)
	// InView lists the projects of workspaceID whose content the caller may
	// view, the archived ones included. With the API token tokenID, it is
	// what the token's scopes leave of them.
	InView(ctx context.Context, workspaceID, userID, tokenID string) (InView, error)
	// Authorize resolves the caller as the HTTP routes resolve one: the
	// project's grant or the workspace role, the deny rules, and the scopes
	// of an API token. It returns principal.ErrNoMember for someone who is no
	// member of the workspace or may not view the content of the project the
	// call names, and principal.ErrNotPermitted for a member who does not hold
	// what the call needs. A token that no longer stands, or whose scopes
	// cannot be read, is a refusal that says so, and so is a call that would
	// change a workspace that is read-only. Any other error is a read that
	// failed.
	Authorize(ctx context.Context, c Call) (principal.Principal, error)
}

// InView is what the lists of a workspace hold for a caller.
type InView struct {
	// Projects are the ids of the projects whose content the caller may view.
	Projects []string
	// All is set when that is every project of the workspace.
	All bool
}

// has reports whether the caller may view the project's content.
func (v InView) has(projectID string) bool {
	return v.All || slices.Contains(v.Projects, projectID)
}

// Call is a call to judge: what is called, by whom, on what, and what it
// needs. ProjectID is empty for a call on the workspace, and TokenID for a
// person's own sign-in. Route is the REST route that does the same, such as
// "GET /:ws/concepts", and empty when no route does.
type Call struct {
	Name, Route            string
	UserID, TokenID        string
	WorkspaceID, ProjectID string
	Need                   principal.Need
}

// ExchangedTokenVerifier checks the API token a JWT was exchanged for. A
// membership checker that is one refuses a JWT whose token no longer stands,
// as the REST routes do.
//
// A token that does not stand is a refusal (bowrain/core/refusal). Any other
// error is a read that failed, and says nothing of the token.
type ExchangedTokenVerifier interface {
	VerifyExchangedToken(ctx context.Context, claims *platauth.Claims) error
}

// APITokenVerifier authenticates an API token (bwt_) sent as the bearer
// token, as the REST routes do. A membership checker that is one lets an API
// token call the MCP endpoint: its scopes narrow what a call may do, and a
// tool token's writes are judged as the tool's.
//
// Its errors are those of ExchangedTokenVerifier.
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
	toolReg        *registry.ToolRegistry
	flowCatalog    FlowCatalog
	flowRunner     FlowRunner
	tracker        EventTracker
	changes        ChangeServiceFactory
	createProject  ProjectCreator
	setTargets     TargetLanguagesEditor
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

// actAs returns ctx naming the principal, and the tool its token acts as, as
// who writes.
func (s *MCPServer) actAs(ctx context.Context, p principal.Principal) context.Context {
	ctx = platev.WithActor(ctx, p.UserID, "")
	if p.IsTool() {
		ctx = platev.WithTool(ctx, platev.Tool{Name: p.Tool, TokenID: p.TokenID})
	}
	return principal.WithContext(ctx, p)
}

// ProjectCreator creates a project as the principal the context carries.
type ProjectCreator func(ctx context.Context, p *store.Project) error

// WithProjectCreator creates projects through f, with the limits and the
// defaults the HTTP route gives a new project. Without it a project is written
// straight to the content store.
func WithProjectCreator(f ProjectCreator) Option {
	return func(s *MCPServer) { s.createProject = f }
}

// TargetLanguagesEditor changes a project's target languages as the
// principal the context carries. targets is canonical. It reports governed
// when the project's recipe owns the list: the change is then made, and the
// tool leaves the project's own list alone. Otherwise the tool writes the
// list to the project.
type TargetLanguagesEditor func(ctx context.Context, p *store.Project, targets []string) (governed bool, err error)

// WithTargetLanguagesEditor routes update_project's target languages through
// f. Without it they are written straight to the content store.
func WithTargetLanguagesEditor(f TargetLanguagesEditor) Option {
	return func(s *MCPServer) { s.setTargets = f }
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
// content/flow/content memory/terms/connector tools.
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

	if contentStore != nil {
		ms.registerContentTools()
		ms.registerEditTools()
		ms.registerFlowTools()
		ms.registerMemoryTools()
		ms.registerTermsTools()
		ms.registerConnectorTools()
	}

	// Every MCP method gets a span inside the HTTP request's transaction, so a
	// slow agent call is attributable to the method rather than to "the MCP
	// endpoint". Installed unconditionally; it is a no-op without Sentry.
	s.AddReceivingMiddleware(ms.tracingMiddleware())
	s.AddReceivingMiddleware(refuseReservedStream())
	s.AddReceivingMiddleware(answerErrors())

	// Install analytics middleware when a tracker is configured.
	if ms.tracker != nil {
		s.AddReceivingMiddleware(ms.analyticsMiddleware())
	}

	// Create Streamable HTTP handler.
	ms.handler = withRequestID(mcp.NewStreamableHTTPHandler(
		func(r *http.Request) *mcp.Server { return s },
		nil,
	))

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
		exchanged, _ := ms.membership.(ExchangedTokenVerifier)
		verifier := keycloakTokenVerifier(cfg.JWTSecret, exchanged)
		if v, ok := ms.membership.(APITokenVerifier); ok {
			verifier = withAPITokens(verifier, v)
		}
		authMiddleware := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL: resourceURL + "/.well-known/oauth-protected-resource",
		})
		ms.handler = authMiddleware(ms.handler)
	}

	return ms, nil
}

// keycloakTokenVerifier returns an auth.TokenVerifier that validates Bowrain
// JWT tokens (the same tokens used by the REST API).
//
// exchanged, when there is one, is asked whether the API token a JWT was
// exchanged for still stands.
func keycloakTokenVerifier(jwtSecret string, exchanged ExchangedTokenVerifier) auth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*auth.TokenInfo, error) {
		claims, err := platauth.ValidateToken(token, jwtSecret)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		if exchanged != nil {
			if err := exchanged.VerifyExchangedToken(ctx, claims); err != nil {
				return nil, tokenError(ctx, err)
			}
		}
		return &auth.TokenInfo{
			UserID:     claims.Subject,
			Expiration: claims.ExpiresAt.Time,
			Extra: map[string]any{
				"email": claims.Email,
				"name":  claims.Name,
				// The API token a JWT was exchanged for: its scopes narrow
				// what a call may do (authorize).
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
			return nil, tokenError(ctx, err)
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
