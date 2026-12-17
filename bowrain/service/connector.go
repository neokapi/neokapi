package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// ConnectorService manages connectors and orchestrates fetch/publish operations.
//
// Active connector instances are scoped per workspace: a connector added in one
// workspace cannot be addressed (fetched/published/status/removed) from another,
// even though connector IDs are derived from connection settings and are thus
// guessable. A standalone/single-user server uses the "" workspace key.
type ConnectorService struct {
	store        store.ContentStore
	connectorReg *connector.Registry

	mu sync.Mutex
	// active maps workspaceID -> connectorID -> instance.
	active map[string]map[string]connector.IntegrationConnector
	// bound maps workspaceID -> connectorID -> the project the instance's
	// config names.
	bound map[string]map[string]string

	// useCheck judges a fetch or a publish before the connector is used (see
	// SetUseCheck).
	useCheck ConnectorUseCheck

	// tracker captures connector_published analytics events. Optional; nil
	// disables capture (see Services.SetEventTracker).
	tracker EventTracker
}

// ConnectorUseCheck judges whether the caller ctx carries may use a connector
// for a project. An error refuses the use.
type ConnectorUseCheck func(ctx context.Context, workspaceID, connectorID, projectID string) error

// SetUseCheck sets the check Fetch and Publish ask before they touch the
// connector or the project. Every surface that moves content through a
// connector calls those two, so one check covers them all. Without one, the
// caller decides. Set it before the service is used.
func (s *ConnectorService) SetUseCheck(check ConnectorUseCheck) { s.useCheck = check }

// BoundProject is the project an active connector's config names, empty for a
// connector bound to none.
func (s *ConnectorService) BoundProject(workspaceID, connectorID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bound[workspaceID][connectorID]
}

// use returns the connector for a fetch into or a publish from projectID,
// once the use check allows it.
func (s *ConnectorService) use(ctx context.Context, workspaceID, connectorID, projectID string) (connector.IntegrationConnector, error) {
	if projectID == "" {
		return nil, ErrProjectIDRequired
	}
	c, err := s.lookup(workspaceID, connectorID)
	if err != nil {
		return nil, err
	}
	if s.useCheck != nil {
		if err := s.useCheck(ctx, workspaceID, connectorID, projectID); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// NewConnectorService creates a new ConnectorService.
func NewConnectorService(s store.ContentStore, reg *connector.Registry) *ConnectorService {
	return &ConnectorService{
		store:        s,
		connectorReg: reg,
		active:       make(map[string]map[string]connector.IntegrationConnector),
		bound:        make(map[string]map[string]string),
	}
}

// ListConnectorTypes returns available connector types.
func (s *ConnectorService) ListConnectorTypes() []connector.Info {
	return s.connectorReg.List()
}

// AddConnector creates and registers an active connector instance in a workspace.
func (s *ConnectorService) AddConnector(workspaceID, name string, config map[string]string) (connector.IntegrationConnector, error) {
	if name == "" {
		return nil, ErrConnectorNameRequired
	}
	// The workspace comes from the caller's authenticated context, never from
	// the config a client sent: connectors that act for a workspace (forge
	// app mode) read it from here.
	config = maps.Clone(config)
	if config == nil {
		config = map[string]string{}
	}
	config["workspace_id"] = workspaceID
	c, err := s.connectorReg.NewConnector(name, config)
	if err != nil {
		return nil, fmt.Errorf("create connector %s: %w", name, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.active[workspaceID]
	if ws == nil {
		ws = make(map[string]connector.IntegrationConnector)
		s.active[workspaceID] = ws
	}
	ws[c.ID()] = c
	if s.bound[workspaceID] == nil {
		s.bound[workspaceID] = make(map[string]string)
	}
	s.bound[workspaceID][c.ID()] = config["project_id"]
	return c, nil
}

// lookup returns an active connector within a workspace, or ErrConnectorNotFound.
// Connector returns the live connector instance for a workspace, for callers
// that need the concrete connector surface (e.g. forge delivery drives
// Publish with per-item target files rather than the generic single-item
// grouping of ConnectorService.Publish).
func (s *ConnectorService) Connector(workspaceID, id string) (connector.IntegrationConnector, error) {
	return s.lookup(workspaceID, id)
}

func (s *ConnectorService) lookup(workspaceID, id string) (connector.IntegrationConnector, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.active[workspaceID][id]
	if !ok {
		return nil, fmt.Errorf("connector %s: %w", id, ErrConnectorNotFound)
	}
	return c, nil
}

// GetConnector returns an active connector by workspace + ID.
func (s *ConnectorService) GetConnector(workspaceID, id string) (connector.IntegrationConnector, error) {
	return s.lookup(workspaceID, id)
}

// RemoveConnector closes and removes an active connector within a workspace.
func (s *ConnectorService) RemoveConnector(workspaceID, id string) error {
	s.mu.Lock()
	c, ok := s.active[workspaceID][id]
	if ok {
		delete(s.active[workspaceID], id)
		delete(s.bound[workspaceID], id)
	}
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("connector %s: %w", id, ErrConnectorNotFound)
	}
	return c.Close()
}

// ListActive returns all active connector instances in a workspace, sorted by
// connector ID.
func (s *ConnectorService) ListActive(workspaceID string) []connector.IntegrationConnector {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.active[workspaceID]
	result := make([]connector.IntegrationConnector, 0, len(ws))
	for _, c := range ws {
		result = append(result, c)
	}
	slices.SortFunc(result, func(a, b connector.IntegrationConnector) int { return cmp.Compare(a.ID(), b.ID()) })
	return result
}

// ListContent returns the content items available from a connector without
// fetching full content into the store. It mirrors the desktop app's in-process
// ListContentItems binding (a plain c.List): read-only, connector-wide, and
// project-agnostic. Callers may narrow the result by path/ID after the fact.
func (s *ConnectorService) ListContent(ctx context.Context, workspaceID, connectorID string) ([]*connector.ContentItem, error) {
	c, err := s.lookup(workspaceID, connectorID)
	if err != nil {
		return nil, err
	}
	return c.List(ctx)
}

// Fetch retrieves content from a connector and stores it in the project per
// item.
//
// Each fetched ContentItem upserts an item row and makes its blocks the item's
// whole block set (connector.StoreFetched), as the editor upload, the sync
// push, the desktop import and the desktop's fetch do. A block the fetched
// file no longer has is removed.
//
// The dashboard stats (GetBlockStats), the convergence derive and produce
// steps (jobs are enqueued per item) and forge delivery (per-item
// materialization) resolve a project's content through its items, so a block
// stored without an item is invisible to all three. Per-item storage also
// keeps format-reader block IDs, which are unique only within one file, from
// colliding across files: the store maps each item's source IDs to
// project-unique internal IDs.
//
// Each item stores in its own transaction, and a partial failure heals on the
// next fetch.
func (s *ConnectorService) Fetch(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.FetchOptions) ([]*connector.ContentItem, error) {
	c, err := s.use(ctx, workspaceID, connectorID, projectID)
	if err != nil {
		return nil, err
	}

	items, err := c.Fetch(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("fetch from %s: %w", connectorID, err)
	}

	if err := connector.StoreFetched(ctx, s.store, projectID, "main", items); err != nil {
		return nil, err
	}
	return items, nil
}

// Publish sends content from the store to a connector.
func (s *ConnectorService) Publish(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.PublishOptions) error {
	c, err := s.use(ctx, workspaceID, connectorID, projectID)
	if err != nil {
		return err
	}

	// Get all blocks from the project.
	blocks, err := s.store.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: "main"})
	if err != nil {
		return fmt.Errorf("get blocks: %w", err)
	}

	// Group blocks into a single content item for publishing.
	modelBlocks := make([]*model.Block, len(blocks))
	for i, sb := range blocks {
		modelBlocks[i] = sb.Block
	}

	items := []*connector.ContentItem{{
		ID:     projectID,
		Blocks: modelBlocks,
	}}

	err = c.Publish(ctx, items, opts)

	// Fire-and-forget analytics after the publish attempt resolves; never
	// blocks or alters the result (epic 018 workstream D).
	outcome := "completed"
	if err != nil {
		outcome = "failed"
	}
	props := analytics.Props(workspaceID, projectID)
	props["connector_type"] = c.Name()
	props["outcome"] = outcome
	props["block_count_bucket"] = analytics.CountBucket(len(modelBlocks))
	track(s.tracker, workspaceID, analytics.EventConnectorPublished, props)

	return err
}

// ConnectorStatus returns the sync status for a connector.
func (s *ConnectorService) ConnectorStatus(ctx context.Context, workspaceID, connectorID string) (*venueconn.SyncStatus, error) {
	c, err := s.lookup(workspaceID, connectorID)
	if err != nil {
		return nil, err
	}
	return c.Status(ctx)
}
