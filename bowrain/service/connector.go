package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/core/store"
)

// ConnectorService manages connectors and fetches content through them.
//
// Active connector instances are scoped per workspace: a connector added in one
// workspace cannot be addressed (fetched/status/removed) from another,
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

	// useCheck judges a use before the connector is used (see SetUseCheck).
	useCheck ConnectorUseCheck
	// fetched hears of what a fetch stored (see SetFetched).
	fetched FetchedFunc
	// storing runs before a fetch stores content (see SetStoring).
	storing StoringFunc
}

// ConnectorUseCheck judges whether the caller ctx carries may use a connector
// for a project, or for an empty projectID, on the connector's own account:
// its content, its status and what it delivers. An error refuses the use.
type ConnectorUseCheck func(ctx context.Context, workspaceID, connectorID, projectID string) error

// SetUseCheck sets the check every use of a live connector passes first:
// Fetch, ListContent, ConnectorStatus, and Connector, which hands the instance
// out. No other method returns an active instance, so no surface reaches one
// unchecked. Without a check, the caller decides. Set it before
// the service is used.
func (s *ConnectorService) SetUseCheck(check ConnectorUseCheck) { s.useCheck = check }

// Fetched is what a fetch stored on a project's stream.
type Fetched struct {
	WorkspaceID string
	ConnectorID string
	ProjectID   string
	Stream      string
	// Changed names the items whose texts the fetch changed
	// (connector.StoreFetched), none when the project had them already.
	Changed []string
	// Complete reports that the fetch stored all content of the connector.
	Complete bool
}

// FetchedFunc is called with what a fetch stored.
type FetchedFunc func(ctx context.Context, f Fetched)

// SetFetched sets what every Fetch calls once its content is stored, whichever
// surface asked for it. A fetch that fails partway calls it for what it stored.
// Set it before the service is used.
func (s *ConnectorService) SetFetched(fetched FetchedFunc) { s.fetched = fetched }

// Storing is what a fetch is about to store on a project's stream.
type Storing struct {
	WorkspaceID string
	ConnectorID string
	ProjectID   string
	Stream      string
	// Items names every item the fetch read.
	Items []string
}

// StoringFunc is called before a fetch stores content. An error ends the fetch
// with nothing stored. What it returns, unless that is nil, is called once the
// content is stored.
type StoringFunc func(ctx context.Context, f Storing) (StoredFunc, error)

// StoredFunc is called with the items whose texts a fetch changed, also when
// it stopped partway.
type StoredFunc func(ctx context.Context, changed []string) error

// SetStoring sets what every Fetch and Sync calls around storing content. Set
// it before the service is used.
func (s *ConnectorService) SetStoring(storing StoringFunc) { s.storing = storing }

// BoundProject is the project an active connector's config names, empty for a
// connector bound to none.
func (s *ConnectorService) BoundProject(workspaceID, connectorID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bound[workspaceID][connectorID]
}

// use returns the active connector once the use check allows it for
// projectID, or for an empty one on its own account.
func (s *ConnectorService) use(ctx context.Context, workspaceID, connectorID, projectID string) (connector.IntegrationConnector, error) {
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
	c, err := s.NewConnector(workspaceID, name, config)
	if err != nil {
		return nil, err
	}
	s.Activate(workspaceID, c, config["project_id"])
	return c, nil
}

// NewConnector creates a connector for a workspace. Activate registers it.
func (s *ConnectorService) NewConnector(workspaceID, name string, config map[string]string) (connector.IntegrationConnector, error) {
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
	return c, nil
}

// Activate registers c as the active connector of its id in a workspace, bound
// to projectID, or to no project when that is empty.
func (s *ConnectorService) Activate(workspaceID string, c connector.IntegrationConnector, projectID string) {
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
	s.bound[workspaceID][c.ID()] = projectID
}

// Connector returns the live connector instance for a workspace, once the use
// check allows the caller ctx carries, for callers that need the concrete
// connector surface (forge delivery publishes the target files through it).
func (s *ConnectorService) Connector(ctx context.Context, workspaceID, id string) (connector.IntegrationConnector, error) {
	return s.use(ctx, workspaceID, id, "")
}

// lookup returns an active connector within a workspace, or ErrConnectorNotFound.
func (s *ConnectorService) lookup(workspaceID, id string) (connector.IntegrationConnector, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.active[workspaceID][id]
	if !ok {
		return nil, fmt.Errorf("connector %s: %w", id, ErrConnectorNotFound)
	}
	return c, nil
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

// ActiveConnector names a live connector.
type ActiveConnector struct {
	ID, Name string
	Category venueconn.Category
}

// ListActive names the active connectors of a workspace, sorted by connector
// ID.
func (s *ConnectorService) ListActive(workspaceID string) []ActiveConnector {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.active[workspaceID]
	result := make([]ActiveConnector, 0, len(ws))
	for _, c := range ws {
		result = append(result, ActiveConnector{ID: c.ID(), Name: c.Name(), Category: c.Category()})
	}
	slices.SortFunc(result, func(a, b ActiveConnector) int { return cmp.Compare(a.ID, b.ID) })
	return result
}

// ListContent returns the content items available from a connector without
// fetching full content into the store. It mirrors the desktop app's in-process
// ListContentItems binding (a plain c.List): read-only, connector-wide, and
// project-agnostic. Callers may narrow the result by path/ID after the fact.
func (s *ConnectorService) ListContent(ctx context.Context, workspaceID, connectorID string) ([]*connector.ContentItem, error) {
	c, err := s.use(ctx, workspaceID, connectorID, "")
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
// Each item stores in its own transaction. After a partial failure the next
// fetch stores the rest, and what this one stored is told to FetchedFunc
// before the failure is answered.
func (s *ConnectorService) Fetch(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.FetchOptions) ([]*connector.ContentItem, error) {
	items, changed, err := s.fetch(ctx, workspaceID, connectorID, projectID, opts)
	if s.fetched != nil && len(items) > 0 {
		s.fetched(ctx, Fetched{
			WorkspaceID: workspaceID, ConnectorID: connectorID, ProjectID: projectID, Stream: fetchStream,
			Changed: changed, Complete: err == nil && len(opts.Paths) == 0,
		})
	}
	if err != nil {
		return nil, err
	}
	return items, nil
}

// Sync is Fetch for all content of the connector, for a caller that announces
// what the fetch stored itself: it returns how many items it read and the names
// of the ones whose texts changed, and does not call the FetchedFunc.
func (s *ConnectorService) Sync(ctx context.Context, workspaceID, connectorID, projectID string) (read int, changed []string, err error) {
	items, changed, err := s.fetch(ctx, workspaceID, connectorID, projectID, connector.FetchOptions{})
	return len(items), changed, err
}

// fetchStream is the stream a fetch stores content in.
const fetchStream = "main"

// fetch returns the items it read once some of them can be stored, and the
// names of the ones whose texts changed, also beside an error.
func (s *ConnectorService) fetch(ctx context.Context, workspaceID, connectorID, projectID string, opts connector.FetchOptions) (items []*connector.ContentItem, changed []string, err error) {
	if projectID == "" {
		return nil, nil, ErrProjectIDRequired
	}
	c, err := s.use(ctx, workspaceID, connectorID, projectID)
	if err != nil {
		return nil, nil, err
	}
	items, err = c.Fetch(ctx, opts)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch from %s: %w", connectorID, err)
	}
	var stored StoredFunc
	if s.storing != nil && len(items) > 0 {
		f := Storing{WorkspaceID: workspaceID, ConnectorID: connectorID, ProjectID: projectID, Stream: fetchStream}
		for _, item := range items {
			if name := connector.ItemName(item); name != "" {
				f.Items = append(f.Items, name)
			}
		}
		if stored, err = s.storing(ctx, f); err != nil {
			return nil, nil, err
		}
	}
	changed, err = connector.StoreFetched(ctx, s.store, projectID, fetchStream, items)
	if stored != nil {
		err = errors.Join(err, stored(ctx, changed))
	}
	return items, changed, err
}

// ConnectorStatus returns the sync status for a connector.
func (s *ConnectorService) ConnectorStatus(ctx context.Context, workspaceID, connectorID string) (*venueconn.SyncStatus, error) {
	c, err := s.use(ctx, workspaceID, connectorID, "")
	if err != nil {
		return nil, err
	}
	return c.Status(ctx)
}
