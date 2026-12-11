package service

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// ProjectService provides project and block operations.
type ProjectService struct {
	store store.ContentStore
}

// NewProjectService creates a new ProjectService.
func NewProjectService(s store.ContentStore) *ProjectService {
	return &ProjectService{store: s}
}

// CreateProject creates a new project with its context identity: the
// context key the creator named, or one minted here (store.MintContextKey),
// and the log the store opens under it.
func (s *ProjectService) CreateProject(ctx context.Context, p *store.Project) error {
	if p == nil {
		return ErrProjectRequired
	}
	if p.Name == "" {
		return ErrProjectNameRequired
	}
	if p.DefaultSourceLanguage == "" {
		return ErrSourceLocaleRequired
	}
	if err := store.ValidateContextKey(p.ContextKey); err != nil {
		return err
	}
	store.MintContextKey(p)
	return s.store.CreateProject(ctx, p)
}

// GetProject retrieves a project by ID.
func (s *ProjectService) GetProject(ctx context.Context, id string) (*store.Project, error) {
	if id == "" {
		return nil, ErrProjectIDRequired
	}
	return s.store.GetProject(ctx, id)
}

// ListWorkspaceProjects returns the workspace's active projects, by name.
func (s *ProjectService) ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*store.Project, error) {
	return s.store.ListWorkspaceProjects(ctx, workspaceID)
}

// UpdateProject updates a project.
func (s *ProjectService) UpdateProject(ctx context.Context, p *store.Project) error {
	if p == nil {
		return ErrProjectRequired
	}
	if p.ID == "" {
		return ErrProjectIDRequired
	}
	return s.store.UpdateProject(ctx, p)
}

// DeleteProject deletes a project.
func (s *ProjectService) DeleteProject(ctx context.Context, id string) error {
	if id == "" {
		return ErrProjectIDRequired
	}
	return s.store.DeleteProject(ctx, id)
}

// StoreBlocks stores blocks in a project.
func (s *ProjectService) StoreBlocks(ctx context.Context, projectID string, blocks []*model.Block) error {
	if projectID == "" {
		return ErrProjectIDRequired
	}
	return s.store.StoreBlocks(ctx, projectID, "main", blocks)
}

// StoreBlocksForItem stores blocks scoped to a specific item (source file).
func (s *ProjectService) StoreBlocksForItem(ctx context.Context, projectID, itemName string, blocks []*model.Block) error {
	if projectID == "" {
		return ErrProjectIDRequired
	}
	if itemName == "" {
		return ErrItemNameRequired
	}
	return s.store.StoreBlocksForItem(ctx, projectID, "main", itemName, blocks)
}

// GetBlock retrieves a single block.
func (s *ProjectService) GetBlock(ctx context.Context, projectID, blockID string) (*venue.StoredBlock, error) {
	if projectID == "" {
		return nil, ErrProjectIDRequired
	}
	if blockID == "" {
		return nil, ErrBlockIDRequired
	}
	return s.store.GetBlock(ctx, projectID, "main", blockID)
}

// GetBlocks retrieves blocks matching a query.
func (s *ProjectService) GetBlocks(ctx context.Context, query store.BlockQuery) ([]*venue.StoredBlock, error) {
	if query.ProjectID == "" {
		return nil, ErrProjectIDRequired
	}
	if query.Stream == "" {
		query.Stream = "main"
	}
	return s.store.GetBlocks(ctx, query)
}

// CountBlocks summarizes a query without hydrating a block. The same defaults
// GetBlocks applies, so a caller that only wants the size of a scope asks the
// same question and pays for an integer rather than a corpus.
func (s *ProjectService) CountBlocks(ctx context.Context, query store.BlockQuery) (store.BlockCounts, error) {
	if query.ProjectID == "" {
		return store.BlockCounts{}, ErrProjectIDRequired
	}
	if query.Stream == "" {
		query.Stream = "main"
	}
	return s.store.CountBlocks(ctx, query)
}

// CreateVersion creates a version snapshot.
func (s *ProjectService) CreateVersion(ctx context.Context, projectID, label, description string) (*store.Version, error) {
	if projectID == "" {
		return nil, ErrProjectIDRequired
	}
	if label == "" {
		return nil, ErrVersionLabelRequired
	}
	return s.store.CreateVersion(ctx, projectID, "main", label, description)
}

// ListVersions lists all versions for a project.
func (s *ProjectService) ListVersions(ctx context.Context, projectID string) ([]*store.Version, error) {
	return s.store.ListVersions(ctx, projectID, "main")
}

// Diff computes the diff between two versions.
func (s *ProjectService) Diff(ctx context.Context, from, to string) (*store.VersionDiff, error) {
	return s.store.Diff(ctx, from, to)
}

// GetChanges returns change log entries since the given cursor, on one stream.
//
// The stream is a parameter because a cursor only means anything within one: a
// pull that asked about a branch and was answered from the default stream
// advanced the caller's position with sequence numbers belonging to content it
// never received.
func (s *ProjectService) GetChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*store.ChangeSet, error) {
	return s.store.GetChanges(ctx, projectID, stream, sinceCursor, locales, limit)
}

// GetLatestChanges returns each changed block's latest change since a cursor on
// one stream (see store.ChangeFeed).
func (s *ProjectService) GetLatestChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*store.ChangeSet, error) {
	return s.store.GetLatestChanges(ctx, projectID, stream, sinceCursor, locales, limit)
}

// LatestCursor returns the most recent change log sequence number on a stream —
// the ref's content component.
func (s *ProjectService) LatestCursor(ctx context.Context, projectID, stream string) (int64, error) {
	return s.store.LatestCursor(ctx, projectID, stream)
}

// DeleteBlock deletes a block from a project.
func (s *ProjectService) DeleteBlock(ctx context.Context, projectID, blockID string) error {
	if projectID == "" {
		return ErrProjectIDRequired
	}
	if blockID == "" {
		return ErrBlockIDRequired
	}
	return s.store.DeleteBlock(ctx, projectID, "main", blockID)
}
