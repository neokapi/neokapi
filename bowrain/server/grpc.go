package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/model"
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

// authorizeProject resolves a project and verifies the caller is a member of
// its workspace. In standalone mode (no AuthStore) it only resolves the
// project. On a membership miss it returns codes.NotFound rather than
// PermissionDenied, so the RPC cannot be used as a cross-tenant existence
// oracle. It returns the project so callers avoid a second lookup.
func (g *GRPCServer) authorizeProject(ctx context.Context, projectID string) (*store.Project, error) {
	if g.srv.Services == nil {
		return nil, status.Error(codes.Unavailable, "content store not configured")
	}
	p, err := g.srv.Services.Project.GetProject(ctx, projectID)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "project not found: %v", err)
	}
	// Every RPC that touches a project passes through here, so it is the one
	// place the gRPC surface can be given the same dimensions the HTTP surface
	// gets from its auth middleware — without it a slow push is attributable to
	// a method and to no customer.
	observe.TagScope(ctx, observe.Scope{
		WorkspaceID: p.WorkspaceID,
		ProjectID:   p.ID,
		Feature:     "grpc",
	})

	if g.srv.AuthStore == nil {
		// Standalone / single-user mode: no workspace scoping.
		return p, nil
	}
	claims, ok := GRPCUserFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	observe.TagScope(ctx, observe.Scope{UserID: claims.Subject})
	if _, err := g.srv.AuthStore.GetMembership(ctx, p.WorkspaceID, claims.Subject); err != nil {
		return nil, status.Error(codes.NotFound, "project not found")
	}
	return p, nil
}

func (g *GRPCServer) CreateProject(ctx context.Context, req *pb.CreateProjectRequest) (*pb.ProjectResponse, error) {
	if g.srv.Services == nil {
		return nil, status.Error(codes.Unavailable, "content store not configured")
	}

	locales := make([]model.LocaleID, len(req.TargetLocales))
	for i, l := range req.TargetLocales {
		locales[i] = model.LocaleID(l)
	}

	p := &store.Project{
		Name:                  req.Name,
		DefaultSourceLanguage: model.LocaleID(req.SourceLocale),
		TargetLanguages:       locales,
		Properties:            req.Properties,
	}
	if err := g.srv.Services.Project.CreateProject(ctx, p); err != nil {
		return nil, status.Errorf(codes.Internal, "create project: %v", err)
	}
	return projectToProto(p), nil
}

func (g *GRPCServer) GetProject(ctx context.Context, req *pb.GetProjectRequest) (*pb.ProjectResponse, error) {
	p, err := g.authorizeProject(ctx, req.ProjectId)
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
			return nil, status.Errorf(codes.Internal, "list projects: %v", err)
		}
		for _, p := range projects {
			resp.Projects = append(resp.Projects, projectToProto(p))
		}
		return resp, nil
	}

	// Multi-tenant: list the projects of each workspace the caller belongs to,
	// so one tenant cannot enumerate another's projects.
	claims, ok := GRPCUserFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	workspaces, err := g.srv.AuthStore.ListWorkspaces(ctx, claims.Subject)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list workspaces: %v", err)
	}
	for _, ws := range workspaces {
		projects, err := g.srv.Services.Project.ListWorkspaceProjects(ctx, ws.ID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "list projects: %v", err)
		}
		for _, p := range projects {
			resp.Projects = append(resp.Projects, projectToProto(p))
		}
	}
	return resp, nil
}

func (g *GRPCServer) CreateVersion(ctx context.Context, req *pb.CreateVersionRequest) (*pb.VersionResponse, error) {
	if _, err := g.authorizeProject(ctx, req.ProjectId); err != nil {
		return nil, err
	}
	v, err := g.srv.Services.Project.CreateVersion(ctx, req.ProjectId, req.Label, req.Description)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create version: %v", err)
	}
	return versionToProto(v), nil
}

func (g *GRPCServer) ListVersions(ctx context.Context, req *pb.ListVersionsRequest) (*pb.ListVersionsResponse, error) {
	if _, err := g.authorizeProject(ctx, req.ProjectId); err != nil {
		return nil, err
	}
	versions, err := g.srv.Services.Project.ListVersions(ctx, req.ProjectId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list versions: %v", err)
	}
	resp := &pb.ListVersionsResponse{}
	for _, v := range versions {
		resp.Versions = append(resp.Versions, versionToProto(v))
	}
	return resp, nil
}

func (g *GRPCServer) PullContent(ctx context.Context, req *pb.PullContentRequest) (*pb.PullContentResponse, error) {
	p, err := g.authorizeProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}
	opts := connector.FetchOptions{}
	items, err := g.srv.Services.Connector.Fetch(ctx, p.WorkspaceID, req.ConnectorId, req.ProjectId, opts)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "pull content: %v", err)
	}
	var count int
	for _, item := range items {
		count += len(item.Blocks)
	}
	return &pb.PullContentResponse{BlockCount: int32(count)}, nil
}

func (g *GRPCServer) PushContent(ctx context.Context, req *pb.PushContentRequest) (*pb.PushContentResponse, error) {
	p, err := g.authorizeProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}

	// Count blocks before pushing so we can report the count. CountBlocks
	// answers from the database and hydrates nothing — reading the corpus to
	// take its len() was a whole project held in memory to produce one integer.
	counts, err := g.srv.Services.Project.CountBlocks(ctx, store.BlockQuery{ProjectID: req.ProjectId})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "count blocks: %v", err)
	}

	opts := connector.PublishOptions{}
	if err := g.srv.Services.Connector.Publish(ctx, p.WorkspaceID, req.ConnectorId, req.ProjectId, opts); err != nil {
		return nil, status.Errorf(codes.Internal, "push content: %v", err)
	}
	return &pb.PushContentResponse{PushedCount: int32(counts.Total)}, nil
}

// flowConfig is the YAML structure for flow definitions sent via gRPC.
type flowConfig struct {
	Name  string   `yaml:"name"`
	Tools []string `yaml:"tools"`
}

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
	if _, err := g.authorizeProject(stream.Context(), req.ProjectId); err != nil {
		return err
	}

	// Build the tools through the flow service, so a model-backed tool named
	// here is granted the project workspace's AI provider instead of the
	// placeholder a registry entry carries as its zero-argument default, and
	// spends against the same ledger a run_flow automation spends against. The
	// scope settles once the route returns, under a context that survives the
	// caller hanging up mid-flow.
	aiRun := g.srv.Services.Flow.BeginAIRun(stream.Context(), req.ProjectId, "")
	defer aiRun.Settle(context.WithoutCancel(stream.Context()))

	tools := make([]tool.Tool, 0, len(cfg.Tools))
	for _, name := range cfg.Tools {
		t, err := g.srv.Services.Flow.NewToolForRun(stream.Context(), aiRun, registry.ToolID(name), nil, "")
		if err != nil {
			if errors.Is(err, service.ErrOutOfCredits) {
				return status.Error(codes.ResourceExhausted, err.Error())
			}
			return status.Errorf(codes.InvalidArgument, "unknown tool %q: %v", name, err)
		}
		tools = append(tools, t)
	}

	blocks, err := g.srv.Services.Project.GetBlocks(stream.Context(), store.BlockQuery{ProjectID: req.ProjectId})
	if err != nil {
		return status.Errorf(codes.Internal, "load blocks: %v", err)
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
		release, err := g.srv.Services.Flow.AcquireCapacity(stream.Context(), weight)
		if err != nil {
			if errors.Is(err, service.ErrCapacityExhausted) {
				return status.Error(codes.ResourceExhausted, err.Error())
			}
			return status.FromContextError(err).Err()
		}
		defer release()
	}

	// Send execution progress.
	if err := stream.Send(&pb.FlowProgressResponse{
		Stage:   "executing",
		Message: fmt.Sprintf("processing %d blocks through %d tools", len(blocks), len(tools)),
	}); err != nil {
		return err
	}

	// Process blocks through the tool chain.
	ctx := stream.Context()
	in := make(chan *model.Part, len(blocks)+1)
	for _, sb := range blocks {
		in <- &model.Part{Type: model.PartBlock, Resource: sb.Block}
	}
	close(in)

	// Each tool runs in its own goroutine, so a failure cannot be returned — it
	// has to be carried out of the group. A tool that stops early still closes
	// its output, and the stage below reads that as "the stream ended", which
	// is indistinguishable from success. Discarding the error meant a flow that
	// died in the middle answered "complete", over however many blocks happened
	// to reach the end before it died.
	//
	// This is the shape core/flow's executor already uses for the same
	// construction: errgroup.WithContext, so the first failure cancels the
	// remaining stages instead of leaving them blocked on a channel nobody is
	// draining, and a panic converted into an error rather than logged —
	// errgroup does not recover, and an unrecovered panic on one of these
	// goroutines would take the process with it.
	eg, gctx := errgroup.WithContext(ctx)

	out := in
	for i, t := range tools {
		nextOut := make(chan *model.Part, cap(in))
		currentIn := out
		currentTool := t
		toolName := cfg.Tools[i]
		eg.Go(func() (err error) {
			defer close(nextOut)
			// Registered after the close, so it runs before it: the named
			// return is set while the stage below is still waiting on the
			// channel, never after.
			defer func() {
				if r := recover(); r != nil {
					slog.ErrorContext(gctx, "tool panicked during flow execution",
						"flow", cfg.Name, "tool", toolName,
						"panic", r, "stack", string(debug.Stack()))
					// The stack stays in the log. The caller gets the tool.
					err = fmt.Errorf("tool %s panicked", toolName)
				}
			}()
			if perr := currentTool.Process(gctx, currentIn, nextOut); perr != nil {
				return fmt.Errorf("tool %s: %w", toolName, perr)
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
		return status.Errorf(codes.Internal, "flow %q failed: %v", cfg.Name, err)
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

	// Determine which event types to listen for.
	types := make([]platev.EventType, len(req.EventTypes))
	for i, t := range req.EventTypes {
		types[i] = platev.EventType(t)
	}

	// Subscribe to events.
	handler := func(e platev.Event) {
		resp := &pb.EventResponse{
			Id:        e.ID,
			Type:      string(e.Type),
			Source:    e.Source,
			ProjectId: e.ProjectID,
			BlockId:   e.Data["block_id"],
			Timestamp: e.Timestamp.Format(time.RFC3339),
			Metadata:  e.Data,
		}
		_ = stream.Send(resp)
	}

	// Collect every subscription so all of them are torn down on disconnect.
	// Subscribing to N event types creates N independent subscriptions (each
	// backed by a goroutine + buffered channel, and on distributed buses a
	// consumer/receiver); dropping any handle leaks those resources for the
	// life of the process. Reconnecting clients would accumulate leaks.
	// Fan-out Subscribe (not a group) is correct and fine-to-miss here: this
	// is a live freshness relay to one connected client — an event during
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

	// Block until client disconnects.
	<-stream.Context().Done()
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
