package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/principal"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/panics"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gopkg.in/yaml.v3"
)

// GRPCServer implements the NeokapiServiceServer interface.
type GRPCServer struct {
	pb.UnimplementedNeokapiServiceServer
	srv *Server
}

func NewGRPCServer(srv *Server) *GRPCServer {
	return &GRPCServer{srv: srv}
}

// authorizeProject resolves a project and judges the caller of method on it
// (grpcMethods). In standalone mode (no AuthStore) it only resolves the
// project. A project that does not exist and one in a workspace the caller
// does not belong to get the same codes.NotFound answer, so the RPC cannot be
// used as a cross-tenant existence oracle. It returns the project so callers
// avoid a second lookup, and a context naming the caller as who writes.
func (g *GRPCServer) authorizeProject(ctx context.Context, method, projectID string) (context.Context, *store.Project, error) {
	if g.srv.Services == nil {
		return ctx, nil, status.Error(codes.Unavailable, "content store not configured")
	}
	p, err := g.srv.Services.Project.GetProject(ctx, projectID)
	if err != nil {
		return ctx, nil, status.Error(codes.NotFound, "project not found")
	}
	// Every RPC that touches a project passes through here, so it is the one
	// place the gRPC surface can be given the same dimensions the HTTP surface
	// gets from its auth middleware. Without it a slow push is attributable to
	// a method and to no customer.
	observe.TagScope(ctx, observe.Scope{
		WorkspaceID: p.WorkspaceID,
		ProjectID:   p.ID,
		Feature:     "grpc",
	})

	if claims, ok := GRPCUserFromContext(ctx); ok {
		observe.TagScope(ctx, observe.Scope{UserID: claims.Subject})
	}
	ctx, err = g.authorize(ctx, method, p.WorkspaceID, p.ID, "project not found")
	if err != nil {
		return ctx, nil, err
	}
	return ctx, p, nil
}

// grpcFailed is the status of a call that did not succeed. A refusal answers
// in its own words. What a store or a service said when it failed goes to the
// log, and the caller is asked to try again.
func grpcFailed(ctx context.Context, call string, err error) error {
	if why, ok := refusal.Of(err); ok {
		code := codes.FailedPrecondition
		if lacksCredits(err) {
			code = codes.ResourceExhausted
		}
		return status.Error(code, why.Error())
	}
	if class := resilience.ClassifyFailure(err, true); class != resilience.FailureOwn {
		return status.Error(codes.Unavailable, resilience.PublicReason(class, ""))
	}
	slog.ErrorContext(ctx, "grpc: a call failed", "call", call, "error", err)
	return status.Error(codes.Internal, "something went wrong on the server; try again")
}

func (g *GRPCServer) CreateProject(ctx context.Context, req *pb.CreateProjectRequest) (*pb.ProjectResponse, error) {
	if g.srv.Services == nil {
		return nil, status.Error(codes.Unavailable, "content store not configured")
	}

	if g.srv.AuthStore != nil && req.WorkspaceId == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace_id is required")
	}
	if g.srv.AuthStore != nil && len(req.Properties) > 0 {
		// Properties are project settings: they take manage_project, and some
		// of them a review plan's own routes. POST /:ws/projects takes none.
		return nil, status.Error(codes.InvalidArgument, "properties cannot be set on a new project; change the project's settings afterwards")
	}
	ctx, err := g.authorize(ctx, "CreateProject", req.WorkspaceId, "", "workspace not found")
	if err != nil {
		return nil, err
	}

	locales := make([]model.LocaleID, len(req.TargetLocales))
	for i, l := range req.TargetLocales {
		locales[i] = model.LocaleID(l)
	}

	p := &store.Project{
		WorkspaceID:           req.WorkspaceId,
		Name:                  req.Name,
		DefaultSourceLanguage: model.LocaleID(req.SourceLocale),
		TargetLanguages:       locales,
		Properties:            req.Properties,
	}
	if g.srv.AuthStore == nil {
		err = g.srv.Services.Project.CreateProject(ctx, p)
	} else {
		err = g.srv.createProjectAs(ctx, platev.ActorFromContext(ctx), p)
	}
	if errors.Is(err, principal.ErrNotPermitted) {
		return nil, status.Error(codes.PermissionDenied, "your role may not create projects")
	}
	if err != nil {
		return nil, grpcFailed(ctx, "create project", err)
	}
	return projectToProto(p), nil
}

func (g *GRPCServer) GetProject(ctx context.Context, req *pb.GetProjectRequest) (*pb.ProjectResponse, error) {
	_, p, err := g.authorizeProject(ctx, "GetProject", req.ProjectId)
	if err != nil {
		return nil, err
	}
	return projectToProto(p), nil
}

func (g *GRPCServer) ListProjects(ctx context.Context, _ *pb.ListProjectsRequest) (*pb.ListProjectsResponse, error) {
	if g.srv.Services == nil || g.srv.ContentStore == nil {
		return nil, status.Error(codes.Unavailable, "content store not configured")
	}
	resp := &pb.ListProjectsResponse{}

	// Standalone / single-user mode: no workspace scoping.
	if g.srv.AuthStore == nil {
		projects, err := g.srv.ContentStore.ListProjects(ctx)
		if err != nil {
			return nil, grpcFailed(ctx, "list projects", err)
		}
		for _, p := range projects {
			resp.Projects = append(resp.Projects, projectToProto(p))
		}
		return resp, nil
	}

	// Multi-tenant: list the projects of each workspace the caller belongs to
	// whose content they may view, as the workspace's project list does.
	claims, ok := GRPCUserFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	who := caller{userID: claims.Subject, tokenID: claims.TokenID, path: "grpc/ListProjects"}
	workspaces, err := g.srv.AuthStore.ListWorkspaces(ctx, claims.Subject)
	if err != nil {
		return nil, grpcFailed(ctx, "list workspaces", err)
	}
	// A JWT exchanged for an API token works only in the workspace the token
	// was minted in.
	if claims.TokenID != "" {
		t, err := exchangedToken(ctx, claims, g.srv.AuthStore)
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "invalid token")
		}
		workspaces = slices.DeleteFunc(workspaces, func(w *platauth.Workspace) bool { return w.ID != t.WorkspaceID })
	}
	for _, ws := range workspaces {
		projects, err := g.srv.Services.Project.ListWorkspaceProjects(ctx, ws.ID)
		if err != nil {
			return nil, grpcFailed(ctx, "list projects", err)
		}
		viewed, err := g.srv.callerInView(ctx, who, ws.ID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "your permissions could not be read; try again")
		}
		for _, p := range projects {
			if viewed.has(p.ID) {
				resp.Projects = append(resp.Projects, projectToProto(p))
			}
		}
	}
	return resp, nil
}

func (g *GRPCServer) CreateVersion(ctx context.Context, req *pb.CreateVersionRequest) (*pb.VersionResponse, error) {
	ctx, _, err := g.authorizeProject(ctx, "CreateVersion", req.ProjectId)
	if err != nil {
		return nil, err
	}
	v, err := g.srv.Services.Project.CreateVersion(ctx, req.ProjectId, req.Label, req.Description)
	if err != nil {
		return nil, grpcFailed(ctx, "create version", err)
	}
	return versionToProto(v), nil
}

func (g *GRPCServer) ListVersions(ctx context.Context, req *pb.ListVersionsRequest) (*pb.ListVersionsResponse, error) {
	ctx, _, err := g.authorizeProject(ctx, "ListVersions", req.ProjectId)
	if err != nil {
		return nil, err
	}
	versions, err := g.srv.Services.Project.ListVersions(ctx, req.ProjectId)
	if err != nil {
		return nil, grpcFailed(ctx, "list versions", err)
	}
	resp := &pb.ListVersionsResponse{}
	for _, v := range versions {
		resp.Versions = append(resp.Versions, versionToProto(v))
	}
	return resp, nil
}

func (g *GRPCServer) PullContent(ctx context.Context, req *pb.PullContentRequest) (*pb.PullContentResponse, error) {
	ctx, p, err := g.authorizeProject(ctx, "PullContent", req.ProjectId)
	if err != nil {
		return nil, err
	}
	opts := connector.FetchOptions{}
	items, err := g.srv.Services.Connector.Fetch(ctx, p.WorkspaceID, req.ConnectorId, req.ProjectId, opts)
	if err != nil {
		return nil, connectorStatusErr(ctx, "pull content", err)
	}
	var count int
	for _, item := range items {
		count += len(item.Blocks)
	}
	return &pb.PullContentResponse{BlockCount: int32(count)}, nil
}

// flowConfig is the YAML structure for flow definitions sent via gRPC.
type flowConfig struct {
	Name  string   `yaml:"name"`
	Tools []string `yaml:"tools"`
}

// flowToolError names the tool that ended a flow. The caller reads the name,
// and the log the cause.
type flowToolError struct {
	tool string
	err  error
}

func (e *flowToolError) Error() string { return fmt.Sprintf("tool %s: %v", e.tool, e.err) }
func (e *flowToolError) Unwrap() error { return e.err }

func (g *GRPCServer) ExecuteFlow(req *pb.ExecuteFlowRequest, stream pb.NeokapiService_ExecuteFlowServer) error {
	if g.srv.Services == nil || g.srv.Services.Flow == nil {
		return status.Error(codes.Unavailable, "content store not configured")
	}

	// Parse the YAML flow config.
	var cfg flowConfig
	if err := yaml.Unmarshal([]byte(req.FlowConfig), &cfg); err != nil {
		return status.Errorf(codes.InvalidArgument, "parse flow config: %v", err)
	}
	if len(cfg.Tools) == 0 {
		return status.Error(codes.InvalidArgument, "flow config must specify at least one tool")
	}

	// Send setup progress.
	if err := stream.Send(&pb.FlowProgressResponse{
		Stage:   "setup",
		Message: fmt.Sprintf("building flow %q with %d tools", cfg.Name, len(cfg.Tools)),
	}); err != nil {
		return err
	}

	// Load blocks from the store project.
	if req.ProjectId == "" {
		return status.Error(codes.InvalidArgument, "project_id is required for flow execution")
	}
	ctx, _, err := g.authorizeProject(stream.Context(), "ExecuteFlow", req.ProjectId)
	if err != nil {
		return err
	}

	// The limits of a stored flow hold for one named here (service.CheckFlow).
	def := &flow.FlowDefinition{Name: cfg.Name}
	for _, name := range cfg.Tools {
		def.Nodes = append(def.Nodes, flow.FlowNode{Type: flow.NodeTool, Name: name})
	}
	if err := g.srv.Services.Flow.CheckFlow(def); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}

	// Build the tools through the flow service, so a model-backed tool named
	// here is granted the project workspace's AI provider instead of the
	// placeholder a registry entry carries as its zero-argument default, and
	// spends against the same ledger a run_flow automation spends against. The
	// scope settles once the route returns, under a context that survives the
	// caller hanging up mid-flow.
	aiRun := g.srv.Services.Flow.BeginAIRun(ctx, req.ProjectId, "")
	defer aiRun.Settle(context.WithoutCancel(ctx))

	tools := make([]tool.Tool, 0, len(cfg.Tools))
	for _, name := range cfg.Tools {
		t, err := g.srv.Services.Flow.NewToolForRun(ctx, aiRun, registry.ToolID(name), nil, "")
		if err != nil {
			if errors.Is(err, service.ErrOutOfCredits) {
				return status.Error(codes.ResourceExhausted, service.ErrOutOfCredits.Error())
			}
			if why, ok := refusal.Of(err); ok {
				return status.Errorf(codes.InvalidArgument, "tool %q: %s", name, why)
			}
			return grpcFailed(ctx, fmt.Sprintf("build tool %q", name), err)
		}
		tools = append(tools, t)
	}

	blocks, err := g.srv.Services.Project.GetBlocks(ctx, store.BlockQuery{ProjectID: req.ProjectId})
	if err != nil {
		return grpcFailed(ctx, "load blocks", err)
	}
	if len(blocks) == 0 {
		return status.Error(codes.NotFound, "no blocks found in project")
	}

	// Reserve the batch's in-flight size from the server-level admission budget
	// so concurrent flow executions cannot exhaust memory. On saturation, shed
	// load with ResourceExhausted (the gRPC analog of HTTP 429/503).
	if g.srv.Services.Flow != nil {
		var weight int64
		for _, sb := range blocks {
			if sb.Block != nil {
				weight += int64(len(sb.Block.SourceText()))
			}
		}
		release, err := g.srv.Services.Flow.AcquireCapacity(ctx, weight)
		if err != nil {
			if errors.Is(err, service.ErrCapacityExhausted) {
				return status.Error(codes.ResourceExhausted, err.Error())
			}
			return status.FromContextError(err).Err()
		}
		defer release()
	}

	// The whole project is one part of the run: its credits are reserved here, and
	// charged when the route returns.
	reads := make([]*model.Block, 0, len(blocks))
	for _, sb := range blocks {
		reads = append(reads, sb.Block)
	}
	if err := aiRun.StartPart(ctx, reads); err != nil {
		return grpcFailed(ctx, "reserve AI credits", err)
	}

	// Send execution progress.
	if err := stream.Send(&pb.FlowProgressResponse{
		Stage:   "executing",
		Message: fmt.Sprintf("processing %d blocks through %d tools", len(blocks), len(tools)),
	}); err != nil {
		return err
	}

	// Process blocks through the tool chain.
	in := make(chan *model.Part, len(blocks)+1)
	for _, sb := range blocks {
		in <- &model.Part{Type: model.PartBlock, Resource: sb.Block}
	}
	close(in)

	// Each tool runs in its own goroutine, so its failure is carried out of
	// the group. A tool that stops early still closes its output, and the
	// stage below reads that as the end of the stream. Without the error, a
	// flow that failed midway would answer "complete".
	//
	// core/flow's executor uses the same shape. errgroup.WithContext cancels
	// the remaining stages at the first failure, so none waits on a channel
	// nobody drains. A panic becomes an error: errgroup does not recover, and
	// an unrecovered panic in one of these goroutines stops the process.
	eg, gctx := errgroup.WithContext(ctx)

	out := in
	for i, t := range tools {
		nextOut := make(chan *model.Part, cap(in))
		currentIn := out
		currentTool := t
		toolName := cfg.Tools[i]
		eg.Go(func() error {
			// The error is returned before the output closes, so the stage
			// below sees it while it still waits on the channel.
			defer close(nextOut)
			var perr error
			if caught := panics.Catch(func() { perr = currentTool.Process(gctx, currentIn, nextOut) }); caught != nil {
				// The stack stays in the log. The caller gets the tool.
				observe.ReportPanic(gctx, "grpc flow tool", caught)
				return &flowToolError{tool: toolName, err: errors.New("panicked")}
			}
			if perr != nil {
				return &flowToolError{tool: toolName, err: perr}
			}
			return nil
		})
		out = nextOut
	}

	// Drain the tail before waiting, never after: a stage that fails stops
	// reading its input, and the stage above it can only finish once something
	// empties the channel between them.
	var processed int
	for part := range out {
		if part.Type == model.PartBlock {
			processed++
		}
	}
	if err := eg.Wait(); err != nil {
		slog.ErrorContext(ctx, "flow execution failed",
			"flow", cfg.Name, "processed", processed, "total", len(blocks), "error", err)
		answer := grpcFailed(ctx, fmt.Sprintf("run flow %q", cfg.Name), err)
		if failed, ok := errors.AsType[*flowToolError](err); ok {
			st := status.Convert(answer)
			return status.Errorf(st.Code(), "the tool %q failed: %s", failed.tool, st.Message())
		}
		return answer
	}

	// Send completion. processed and total are reported as fields rather than
	// only as prose, so a client can see a short count for itself.
	return stream.Send(&pb.FlowProgressResponse{
		Stage:     "complete",
		Done:      true,
		Processed: int32(processed),
		Total:     int32(len(blocks)),
		Message:   fmt.Sprintf("flow %q completed: processed %d blocks", cfg.Name, processed),
	})
}

func (g *GRPCServer) Subscribe(req *pb.SubscribeRequest, stream pb.NeokapiService_SubscribeServer) error {
	if g.srv.EventBus == nil {
		return status.Error(codes.Unavailable, "event bus not configured")
	}

	// A signed-in caller receives the events of what they may view, with the
	// fields the workspace event stream sends. With no auth store there is no
	// tenant to cross and every event is sent whole.
	var filter *eventFilter
	held := stream.Context()
	if g.srv.AuthStore != nil {
		who, err := grpcCaller(stream.Context(), "Subscribe")
		if err != nil {
			return err
		}
		filter = newEventFilter(g.srv, who)
		var release func()
		held, release = g.srv.holdOpen(stream.Context(), who, "", "", principal.Need{})
		defer release()
	}

	// Determine which event types to listen for.
	types := make([]platev.EventType, len(req.EventTypes))
	for i, t := range req.EventTypes {
		types[i] = platev.EventType(t)
	}

	// Subscribe to events. Each subscription runs its handler on its own
	// goroutine, and a gRPC stream takes one sender at a time.
	var sending sync.Mutex
	handler := func(e platev.Event) {
		metadata := e.Data
		if filter != nil {
			if !filter.allows(stream.Context(), e) {
				return
			}
			metadata = relayedMetadata(e)
		}
		resp := &pb.EventResponse{
			Id:        e.ID,
			Type:      string(e.Type),
			Source:    e.Source,
			ProjectId: e.ProjectID,
			BlockId:   e.Data["block_id"],
			Timestamp: e.Timestamp.Format(time.RFC3339),
			Metadata:  metadata,
		}
		sending.Lock()
		defer sending.Unlock()
		_ = stream.Send(resp)
	}

	// Collect every subscription so all of them are torn down on disconnect.
	// Subscribing to N event types creates N independent subscriptions (each
	// backed by a goroutine + buffered channel, and on distributed buses a
	// consumer/receiver); dropping any handle leaks those resources for the
	// life of the process. Reconnecting clients would accumulate leaks.
	// Fan-out Subscribe (not a group) is correct and fine-to-miss here: this
	// is a live freshness relay to one connected client. An event during
	// subscriber downtime has no client to reach, and a reconnecting client
	// re-reads current state anyway.
	var subs []*platev.Subscription
	if len(types) == 0 {
		subs = append(subs, g.srv.EventBus.SubscribeAll(handler))
	} else {
		for _, t := range types {
			subs = append(subs, g.srv.EventBus.Subscribe(t, handler))
		}
	}
	defer func() {
		for _, sub := range subs {
			g.srv.EventBus.Unsubscribe(sub)
		}
	}()

	// Block until the client disconnects, or its sign-in no longer stands.
	<-held.Done()
	switch cause := context.Cause(held); {
	case errors.Is(cause, errAccessEnded), errors.Is(cause, errSignInExpired):
		return status.Error(codes.Unauthenticated, "the sign-in is no longer valid")
	case errors.Is(cause, errAccessUnread):
		return status.Error(codes.Unavailable, "your permissions could not be read; try again")
	}
	return nil
}

// --- Conversion helpers ---

func projectToProto(p *store.Project) *pb.ProjectResponse {
	locales := make([]string, len(p.TargetLanguages))
	for i, l := range p.TargetLanguages {
		locales[i] = string(l)
	}
	return &pb.ProjectResponse{
		Id:            p.ID,
		Name:          p.Name,
		SourceLocale:  string(p.DefaultSourceLanguage),
		TargetLocales: locales,
		Properties:    p.Properties,
		CreatedAt:     p.CreatedAt.Format(time.RFC3339),
		UpdatedAt:     p.UpdatedAt.Format(time.RFC3339),
	}
}

func versionToProto(v *store.Version) *pb.VersionResponse {
	return &pb.VersionResponse{
		Id:          v.ID,
		ProjectId:   v.ProjectID,
		Label:       v.Label,
		Description: v.Description,
		BlockCount:  int32(v.BlockCount),
		CreatedAt:   v.CreatedAt.Format(time.RFC3339),
	}
}

// Ensure GRPCServer implements the interface.
func init() {
	var _ pb.NeokapiServiceServer = (*GRPCServer)(nil)
	_ = fmt.Sprintf // suppress unused import
}
