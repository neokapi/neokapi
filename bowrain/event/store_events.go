package event

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// EventEmittingStore wraps a ContentStore and emits events on mutations.
type EventEmittingStore struct {
	inner store.ContentStore
	bus   platev.EventBus
}

// NewEventEmittingStore wraps a ContentStore with event emission.
func NewEventEmittingStore(inner store.ContentStore, bus platev.EventBus) *EventEmittingStore {
	return &EventEmittingStore{inner: inner, bus: bus}
}

// Unwrap names the store this one decorates, so a caller probing for an
// optional capability finds it where it is implemented rather than concluding
// the decorator has none (store.ShipVerdicts). Event emission is a write-path
// concern: a capability reached this way still writes through the same
// database, it does not announce itself on the bus.
func (s *EventEmittingStore) Unwrap() store.ContentStore { return s.inner }

func (s *EventEmittingStore) publish(ctx context.Context, ev platev.Event) {
	s.bus.Publish(s.enrich(ctx, ev))
}

// enrich fills in what the write's context says about the event: the actor,
// the tool, the request, and the correlation id the write's change log rows
// carry when it is not the request's own id (which the event names already).
func (s *EventEmittingStore) enrich(ctx context.Context, ev platev.Event) platev.Event {
	if ev.Actor == "" {
		ev.Actor = platev.ActorFromContext(ctx)
	}
	if ev.Data != nil {
		if _, ok := ev.Data["actor_name"]; !ok {
			if name := platev.ActorNameFromContext(ctx); name != "" {
				ev.Data["actor_name"] = name
			}
		}
	}
	ev.Data = platev.StampTool(ctx, ev.Data)
	meta := platev.RequestMetaFromContext(ctx)
	if meta != (platev.RequestMeta{}) {
		if ev.RequestID == "" {
			ev.RequestID = meta.RequestID
		}
		if ev.IP == "" {
			ev.IP = meta.IP
		}
		if ev.UserAgent == "" {
			ev.UserAgent = meta.UserAgent
		}
	}
	if cid := bstore.ChangeContextFromContext(ctx).CorrelationID; cid != "" && cid != ev.RequestID {
		if ev.Data == nil {
			ev.Data = map[string]string{}
		}
		if _, ok := ev.Data["correlation_id"]; !ok {
			ev.Data["correlation_id"] = cid
		}
	}
	return ev
}

// staged is the audit events one write stages before it runs (auditoutbox):
// the store writes them on the write's transaction, and they are published
// once it returns.
type staged []*auditoutbox.Intent

// stage enriches evs and stages them on ctx's batch. Pass the returned
// context to the write.
func (s *EventEmittingStore) stage(ctx context.Context, evs ...platev.Event) (context.Context, staged) {
	ctx, b := auditoutbox.Ensure(ctx)
	out := make(staged, len(evs))
	for i, ev := range evs {
		out[i] = b.Stage(s.enrich(ctx, ev))
	}
	return ctx, out
}

// settle ends the staged events once the write has returned: published when
// it succeeded, dropped when it failed.
func (s *EventEmittingStore) settle(in staged, err error) {
	for _, i := range in {
		i.Settle()
		if err == nil {
			s.bus.Publish(i.Event())
		}
	}
}

func (s *EventEmittingStore) CreateProject(ctx context.Context, p *store.Project) error {
	if err := s.inner.CreateProject(ctx, p); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:        platev.EventProjectCreated,
		Source:      "store",
		ProjectID:   p.ID,
		WorkspaceID: p.WorkspaceID,
		Data:        map[string]string{"name": p.Name},
	})
	return nil
}

func (s *EventEmittingStore) GetProject(ctx context.Context, id string) (*store.Project, error) {
	return s.inner.GetProject(ctx, id)
}

func (s *EventEmittingStore) ListProjects(ctx context.Context) ([]*store.Project, error) {
	return s.inner.ListProjects(ctx)
}

func (s *EventEmittingStore) ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*store.Project, error) {
	return s.inner.ListWorkspaceProjects(ctx, workspaceID)
}

func (s *EventEmittingStore) UpdateProject(ctx context.Context, p *store.Project) error {
	if err := s.inner.UpdateProject(ctx, p); err != nil {
		return err
	}
	s.publishProjectUpdated(ctx, p)
	return nil
}

func (s *EventEmittingStore) EditProject(ctx context.Context, id string, edit store.ProjectEdit) (*store.Project, bool, error) {
	p, changed, err := s.inner.EditProject(ctx, id, edit)
	if err == nil && changed {
		s.publishProjectUpdated(ctx, p)
	}
	return p, changed, err
}

func (s *EventEmittingStore) publishProjectUpdated(ctx context.Context, p *store.Project) {
	s.publish(ctx, platev.Event{
		Type:        platev.EventProjectUpdated,
		Source:      "store",
		ProjectID:   p.ID,
		WorkspaceID: p.WorkspaceID,
		Data:        map[string]string{"name": p.Name},
	})
}

func (s *EventEmittingStore) DeleteProject(ctx context.Context, id string) error {
	// The project's workspace is read before it goes: once it is deleted,
	// nothing can tell whose deletion the event reports.
	var workspaceID string
	if p, err := s.inner.GetProject(ctx, id); err == nil && p != nil {
		workspaceID = p.WorkspaceID
	}
	if err := s.inner.DeleteProject(ctx, id); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:        platev.EventProjectDeleted,
		Source:      "store",
		ProjectID:   id,
		WorkspaceID: workspaceID,
	})
	return nil
}

// DeleteUnclaimedProject publishes the deletion with no workspace: the project
// was in none.
func (s *EventEmittingStore) DeleteUnclaimedProject(ctx context.Context, id string) (bool, error) {
	deleted, err := s.inner.DeleteUnclaimedProject(ctx, id)
	if err != nil || !deleted {
		return deleted, err
	}
	s.publish(ctx, platev.Event{Type: platev.EventProjectDeleted, Source: "store", ProjectID: id})
	return true, nil
}

func (s *EventEmittingStore) ArchiveProject(ctx context.Context, id string) error {
	return s.inner.ArchiveProject(ctx, id)
}

func (s *EventEmittingStore) RestoreProject(ctx context.Context, id string) error {
	return s.inner.RestoreProject(ctx, id)
}

func (s *EventEmittingStore) ListArchivedProjects(ctx context.Context, workspaceID string) ([]*store.Project, error) {
	return s.inner.ListArchivedProjects(ctx, workspaceID)
}

// --- Stream management ---

// CreateStream forwards the optional StreamBranchStore capability. The
// decorator satisfies the interface whether or not the store it wraps does, so
// a caller asserting for it on the decorator gets the same answer it would get
// from the store underneath, which is the point of asserting for a capability
// rather than for a concrete type.
func (s *EventEmittingStore) CreateStream(ctx context.Context, st *store.Stream) error {
	bs, ok := s.inner.(store.StreamBranchStore)
	if !ok {
		return fmt.Errorf("content store %T does not branch", s.inner)
	}
	if err := bs.CreateStream(ctx, st); err != nil {
		return err
	}
	data := map[string]string{"stream": st.Name, "parent": st.Parent}
	if st.IsOverlay() {
		data[platev.DataStreamKind] = platev.StreamKindOverlay
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventStreamCreated,
		Source:    "store",
		ProjectID: st.ProjectID,
		Data:      data,
	})
	return nil
}

func (s *EventEmittingStore) GetStream(ctx context.Context, projectID, name string) (*store.Stream, error) {
	return s.inner.GetStream(ctx, projectID, name)
}

func (s *EventEmittingStore) ListStreams(ctx context.Context, projectID string, includeArchived bool) ([]*store.Stream, error) {
	return s.inner.ListStreams(ctx, projectID, includeArchived)
}

func (s *EventEmittingStore) UpdateStream(ctx context.Context, st *store.Stream) error {
	return s.inner.UpdateStream(ctx, st)
}

func (s *EventEmittingStore) DeleteStream(ctx context.Context, projectID, name string) error {
	if err := s.inner.DeleteStream(ctx, projectID, name); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventStreamDeleted,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"stream": name},
	})
	return nil
}

// --- Stream operations ---

func (s *EventEmittingStore) MergeStream(ctx context.Context, projectID, streamName string, opts store.MergeOptions) (*store.MergeResult, error) {
	bs, ok := s.inner.(store.StreamBranchStore)
	if !ok {
		return nil, fmt.Errorf("content store %T does not branch", s.inner)
	}
	// The event and the tag name the parent, so it is read before the merge: a
	// failed read then merges nothing.
	parentName := "main"
	if !opts.DryRun {
		stream, err := s.inner.GetStream(ctx, projectID, streamName)
		if err != nil {
			return nil, fmt.Errorf("get stream: %w", err)
		}
		if stream.Parent != "" {
			parentName = stream.Parent
		}
	}
	result, err := bs.MergeStream(ctx, projectID, streamName, opts)
	if err != nil {
		return nil, err
	}
	if !opts.DryRun {
		s.publish(ctx, platev.Event{
			Type:      platev.EventStreamMerged,
			Source:    "store",
			ProjectID: projectID,
			Data:      map[string]string{"stream": streamName, "parent": parentName},
		})

		// Auto-create a merge tag. The merge stands without one.
		cursor, err := s.inner.LatestCursor(ctx, projectID, streamName)
		if err != nil {
			slog.WarnContext(ctx, "merge: the stream's position could not be read, so the merge has no tag",
				"project", projectID, "stream", streamName, "error", err)
			return result, nil
		}
		actor := platev.ActorFromContext(ctx)
		tagName := fmt.Sprintf("merged-%s-%s", parentName, time.Now().UTC().Format("20060102-150405"))
		err = s.inner.CreateStreamTag(ctx, &store.StreamTag{
			ProjectID: projectID,
			Stream:    streamName,
			Name:      tagName,
			Kind:      store.TagKindMerge,
			Cursor:    cursor,
			Metadata: map[string]string{
				"target_stream":   parentName,
				"merged_blocks":   strconv.Itoa(result.MergedBlocks),
				"added_blocks":    strconv.Itoa(result.AddedBlocks),
				"modified_blocks": strconv.Itoa(result.ModifiedBlocks),
				"removed_blocks":  strconv.Itoa(result.RemovedBlocks),
			},
			CreatedBy: actor,
		})
		if err != nil {
			slog.WarnContext(ctx, "merge: the merge's tag could not be stored",
				"project", projectID, "stream", streamName, "tag", tagName, "error", err)
		}
	}
	return result, nil
}

func (s *EventEmittingStore) DiffStream(ctx context.Context, projectID, streamName string, offset int) (*store.StreamDiff, error) {
	bs, ok := s.inner.(store.StreamBranchStore)
	if !ok {
		return nil, fmt.Errorf("content store %T does not branch", s.inner)
	}
	return bs.DiffStream(ctx, projectID, streamName, offset)
}

// --- Stream lock ---

func (s *EventEmittingStore) LockStream(ctx context.Context, projectID, streamName, userID string) error {
	if err := s.inner.LockStream(ctx, projectID, streamName, userID); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventStreamLocked,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"stream": streamName, "locked_by": userID},
	})
	return nil
}

func (s *EventEmittingStore) UnlockStream(ctx context.Context, projectID, streamName string) error {
	if err := s.inner.UnlockStream(ctx, projectID, streamName); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventStreamUnlocked,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"stream": streamName},
	})
	return nil
}

// --- Stream tags ---

func (s *EventEmittingStore) CreateStreamTag(ctx context.Context, tag *store.StreamTag) error {
	if err := s.inner.CreateStreamTag(ctx, tag); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventStreamTagged,
		Source:    "store",
		ProjectID: tag.ProjectID,
		Data:      map[string]string{"stream": tag.Stream, "tag": tag.Name, "kind": string(tag.Kind)},
	})
	return nil
}

// ReadTagSnapshot reads a release tag's copied blocks from the wrapped store,
// which must keep them (store.TagSnapshotStore).
func (s *EventEmittingStore) ReadTagSnapshot(ctx context.Context, projectID, stream, tagName string, after int64, limit int) (*store.TagSnapshotPage, error) {
	ts, ok := s.inner.(store.TagSnapshotStore)
	if !ok {
		return nil, fmt.Errorf("%w: content store %T keeps no release snapshots", store.ErrNoTagSnapshot, s.inner)
	}
	return ts.ReadTagSnapshot(ctx, projectID, stream, tagName, after, limit)
}

func (s *EventEmittingStore) ListStreamTags(ctx context.Context, projectID, stream string) ([]*store.StreamTag, error) {
	return s.inner.ListStreamTags(ctx, projectID, stream)
}

func (s *EventEmittingStore) GetStreamTag(ctx context.Context, projectID, stream, tagName string) (*store.StreamTag, error) {
	return s.inner.GetStreamTag(ctx, projectID, stream, tagName)
}

func (s *EventEmittingStore) DeleteStreamTag(ctx context.Context, projectID, stream, tagName string) error {
	return s.inner.DeleteStreamTag(ctx, projectID, stream, tagName)
}

func (s *EventEmittingStore) ListProjectTags(ctx context.Context, projectID string, kind store.StreamTagKind) ([]*store.StreamTag, error) {
	return s.inner.ListProjectTags(ctx, projectID, kind)
}

// --- Collections (project-scoped) ---

func (s *EventEmittingStore) CreateCollection(ctx context.Context, c *store.Collection) error {
	if err := s.inner.CreateCollection(ctx, c); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventCollectionCreated,
		Source:    "store",
		ProjectID: c.ProjectID,
		Data:      map[string]string{"collection_id": c.ID, "name": c.Name, "kind": string(c.Kind)},
	})
	return nil
}

func (s *EventEmittingStore) GetCollection(ctx context.Context, projectID, collectionID string) (*store.Collection, error) {
	return s.inner.GetCollection(ctx, projectID, collectionID)
}

func (s *EventEmittingStore) GetCollectionByName(ctx context.Context, projectID, name, stream string) (*store.Collection, error) {
	return s.inner.GetCollectionByName(ctx, projectID, name, stream)
}

func (s *EventEmittingStore) GetDefaultCollection(ctx context.Context, projectID string) (*store.Collection, error) {
	return s.inner.GetDefaultCollection(ctx, projectID)
}

func (s *EventEmittingStore) ListCollections(ctx context.Context, projectID, stream string) ([]*store.Collection, error) {
	return s.inner.ListCollections(ctx, projectID, stream)
}

func (s *EventEmittingStore) UpdateCollection(ctx context.Context, c *store.Collection) error {
	if err := s.inner.UpdateCollection(ctx, c); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventCollectionUpdated,
		Source:    "store",
		ProjectID: c.ProjectID,
		Data:      map[string]string{"collection_id": c.ID, "name": c.Name},
	})
	return nil
}

func (s *EventEmittingStore) DeleteCollection(ctx context.Context, projectID, collectionID string) error {
	if err := s.inner.DeleteCollection(ctx, projectID, collectionID); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventCollectionDeleted,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"collection_id": collectionID},
	})
	return nil
}

// --- Items (stream-scoped) ---

func (s *EventEmittingStore) StoreItem(ctx context.Context, projectID, stream string, item *store.Item) error {
	if err := s.inner.StoreItem(ctx, projectID, stream, item); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventItemCreated,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"item_name": item.Name, "stream": stream, "format": item.Format},
	})
	return nil
}

func (s *EventEmittingStore) GetItem(ctx context.Context, projectID, stream, itemName string) (*store.Item, error) {
	return s.inner.GetItem(ctx, projectID, stream, itemName)
}

func (s *EventEmittingStore) ItemPreview(ctx context.Context, projectID, stream, itemName string) (store.ItemPreview, error) {
	return s.inner.ItemPreview(ctx, projectID, stream, itemName)
}

func (s *EventEmittingStore) FormatPreview(ctx context.Context, projectID, stream, itemName string) (string, error) {
	return s.inner.FormatPreview(ctx, projectID, stream, itemName)
}

func (s *EventEmittingStore) ListItems(ctx context.Context, projectID, stream string) ([]*store.Item, error) {
	return s.inner.ListItems(ctx, projectID, stream)
}

func (s *EventEmittingStore) DeleteItem(ctx context.Context, projectID, stream, itemName string) error {
	if err := s.inner.DeleteItem(ctx, projectID, stream, itemName); err != nil {
		return err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventItemDeleted,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"item_name": itemName, "stream": stream},
	})
	return nil
}

func (s *EventEmittingStore) GetItemByID(ctx context.Context, projectID, stream, itemID string) (*store.Item, error) {
	return s.inner.GetItemByID(ctx, projectID, stream, itemID)
}

// --- Blocks (stream-scoped) ---

// StoreBlocks stages the write's block.updated events, one per batch of
// blocks (blockUpdatedEvents), so the events commit with the blocks
// (auditoutbox).
func (s *EventEmittingStore) StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error {
	ctx, in := s.stage(ctx, blockUpdatedEvents(projectID, stream, "", blockIDs(blocks))...)
	err := s.inner.StoreBlocks(ctx, projectID, stream, blocks)
	s.settle(in, err)
	return err
}

// UpdateBlock stages its block.updated, so the event commits with the block.
// An event update stages on ctx's batch commits with it too.
func (s *EventEmittingStore) UpdateBlock(ctx context.Context, projectID, stream, blockID string, update func(*venue.StoredBlock) error) (*venue.StoredBlock, error) {
	ctx, in := s.stage(ctx, blockEvent(platev.EventBlockUpdated, projectID, stream, map[string]string{"block_id": blockID}))
	sb, err := s.inner.UpdateBlock(ctx, projectID, stream, blockID, update)
	s.settle(in, err)
	return sb, err
}

func (s *EventEmittingStore) WriteBackBlocks(ctx context.Context, projectID, stream string, reads []*venue.StoredBlock) (store.WriteBackResult, error) {
	res, err := s.inner.WriteBackBlocks(ctx, projectID, stream, reads)
	if err != nil {
		return res, err
	}
	skipped := make(map[string]bool, len(res.Skipped))
	for _, id := range res.Skipped {
		skipped[id] = true
	}
	written := make([]string, 0, len(reads))
	for _, r := range reads {
		if r == nil || r.Block == nil || skipped[r.Block.ID] {
			continue
		}
		written = append(written, r.Block.ID)
	}
	for _, ev := range blockUpdatedEvents(projectID, stream, "", written) {
		s.publish(ctx, ev)
	}
	return res, nil
}

// StoreBlocksForItem stages the write's block.updated events, one per batch
// of blocks, as StoreBlocks does.
func (s *EventEmittingStore) StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error {
	ctx, in := s.stage(ctx, blockUpdatedEvents(projectID, stream, itemName, blockIDs(blocks))...)
	err := s.inner.StoreBlocksForItem(ctx, projectID, stream, itemName, blocks)
	s.settle(in, err)
	return err
}

// SetBlockOrder emits one event for the item: the subject of a reorder is the
// file, and what a surface needs is to refetch it.
func (s *EventEmittingStore) SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error {
	if err := s.inner.SetBlockOrder(ctx, projectID, stream, itemName, keys); err != nil {
		return err
	}
	s.publish(ctx, blockEvent(platev.EventBlockUpdated, projectID, stream, map[string]string{"item_name": itemName}))
	return nil
}

// PruneItemBlocks emits one event for the item rather than one per removed
// block: a prune's subject is the item, and the ids it drops name rows a
// subscriber can no longer read. What a surface needs is to refetch the item,
// which is what this tells it to do.
func (s *EventEmittingStore) PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error) {
	n, err := s.inner.PruneItemBlocks(ctx, projectID, stream, itemName, keep)
	if err != nil || n == 0 {
		return n, err
	}
	s.publish(ctx, blockEvent(platev.EventBlockUpdated, projectID, stream, map[string]string{"item_name": itemName}))
	return n, nil
}

func (s *EventEmittingStore) GetBlock(ctx context.Context, projectID, stream, blockID string) (*venue.StoredBlock, error) {
	return s.inner.GetBlock(ctx, projectID, stream, blockID)
}

func (s *EventEmittingStore) GetBlocks(ctx context.Context, query store.BlockQuery) ([]*venue.StoredBlock, error) {
	return s.inner.GetBlocks(ctx, query)
}

func (s *EventEmittingStore) CountBlocks(ctx context.Context, query store.BlockQuery) (store.BlockCounts, error) {
	return s.inner.CountBlocks(ctx, query)
}

func (s *EventEmittingStore) CountBlocksEach(ctx context.Context, query store.BlockQuery, words [][]string) ([]int, error) {
	return s.inner.CountBlocksEach(ctx, query, words)
}

func (s *EventEmittingStore) EachSourceText(ctx context.Context, query store.SourceTextQuery, fn func(store.SourceText) error) (store.SourceMark, error) {
	return s.inner.EachSourceText(ctx, query, fn)
}

func (s *EventEmittingStore) SourceTextMark(ctx context.Context, query store.SourceTextQuery) (store.SourceMark, error) {
	return s.inner.SourceTextMark(ctx, query)
}

func (s *EventEmittingStore) EachOriginal(ctx context.Context, query store.OriginalsQuery, fn func(sb *venue.StoredBlock, at store.OriginalState) error) error {
	return s.inner.EachOriginal(ctx, query, fn)
}

func (s *EventEmittingStore) GetBlockStats(ctx context.Context, projectID, stream string) ([]store.BlockStatRow, error) {
	return s.inner.GetBlockStats(ctx, projectID, stream)
}

func (s *EventEmittingStore) CountItemBlocks(ctx context.Context, projectID, stream string) (map[string]store.ItemBlockTotals, error) {
	return s.inner.CountItemBlocks(ctx, projectID, stream)
}

func (s *EventEmittingStore) CountItemTranslations(ctx context.Context, projectID, stream, locale string) (map[string]int, error) {
	return s.inner.CountItemTranslations(ctx, projectID, stream, locale)
}

func (s *EventEmittingStore) ListBlockHashes(ctx context.Context, projectID, stream string) ([]store.BlockHashRow, error) {
	return s.inner.ListBlockHashes(ctx, projectID, stream)
}

func (s *EventEmittingStore) ListPendingReview(ctx context.Context, query store.PendingReviewQuery) ([]store.PendingReviewRef, int, error) {
	return s.inner.ListPendingReview(ctx, query)
}

func (s *EventEmittingStore) DeleteBlock(ctx context.Context, projectID, stream, blockID string) error {
	ctx, in := s.stage(ctx, blockEvent(platev.EventBlockDeleted, projectID, stream, map[string]string{"block_id": blockID}))
	err := s.inner.DeleteBlock(ctx, projectID, stream, blockID)
	s.settle(in, err)
	return err
}

// --- Versions (stream-scoped) ---

func (s *EventEmittingStore) CreateVersion(ctx context.Context, projectID, stream, label, description string) (*store.Version, error) {
	v, err := s.inner.CreateVersion(ctx, projectID, stream, label, description)
	if err != nil {
		return nil, err
	}
	s.publish(ctx, platev.Event{
		Type:      platev.EventVersionCreated,
		Source:    "store",
		ProjectID: projectID,
		Data:      map[string]string{"version_id": v.ID, "label": label},
	})
	return v, nil
}

func (s *EventEmittingStore) GetVersion(ctx context.Context, versionID string) (*store.Version, error) {
	return s.inner.GetVersion(ctx, versionID)
}

func (s *EventEmittingStore) ListVersions(ctx context.Context, projectID, stream string) ([]*store.Version, error) {
	return s.inner.ListVersions(ctx, projectID, stream)
}

func (s *EventEmittingStore) Diff(ctx context.Context, from, to string) (*store.VersionDiff, error) {
	return s.inner.Diff(ctx, from, to)
}

// --- Pre-reviews (stream-scoped) ---

func (s *EventEmittingStore) RecordPreReview(ctx context.Context, projectID, stream string, r store.PreReview) error {
	return s.inner.RecordPreReview(ctx, projectID, stream, r)
}

func (s *EventEmittingStore) PreReviews(ctx context.Context, projectID, stream string, blockIDs []string) ([]store.PreReview, error) {
	return s.inner.PreReviews(ctx, projectID, stream, blockIDs)
}

// --- Block history (stream-scoped) ---

func (s *EventEmittingStore) GetBlockHistory(ctx context.Context, projectID, stream, blockID string, locale string, limit int) ([]store.BlockHistoryEntry, error) {
	return s.inner.GetBlockHistory(ctx, projectID, stream, blockID, locale, limit)
}

// --- Change log (stream-scoped) ---

func (s *EventEmittingStore) GetChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*store.ChangeSet, error) {
	return s.inner.GetChanges(ctx, projectID, stream, sinceCursor, locales, limit)
}

func (s *EventEmittingStore) GetLatestChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*store.ChangeSet, error) {
	return s.inner.GetLatestChanges(ctx, projectID, stream, sinceCursor, locales, limit)
}

func (s *EventEmittingStore) LatestCursor(ctx context.Context, projectID, stream string) (int64, error) {
	return s.inner.LatestCursor(ctx, projectID, stream)
}

func (s *EventEmittingStore) CompactChangeLog(ctx context.Context, projectID, stream string, retainDays int) (int64, error) {
	return s.inner.CompactChangeLog(ctx, projectID, stream, retainDays)
}

func (s *EventEmittingStore) Close() error {
	return s.inner.Close()
}

// ---------------------------------------------------------------------------
// Asset CRUD (Bowrain AD-007): delegate to inner store
// ---------------------------------------------------------------------------

func (s *EventEmittingStore) StoreAsset(ctx context.Context, projectID, stream string, asset *venue.Asset) error {
	return s.inner.StoreAsset(ctx, projectID, stream, asset)
}

func (s *EventEmittingStore) GetAsset(ctx context.Context, projectID, stream, assetID string) (*venue.Asset, error) {
	return s.inner.GetAsset(ctx, projectID, stream, assetID)
}

func (s *EventEmittingStore) ListAssets(ctx context.Context, projectID, stream, itemName string) ([]*venue.Asset, error) {
	return s.inner.ListAssets(ctx, projectID, stream, itemName)
}

func (s *EventEmittingStore) DeleteAsset(ctx context.Context, projectID, stream, assetID string) error {
	return s.inner.DeleteAsset(ctx, projectID, stream, assetID)
}

func (s *EventEmittingStore) StoreAssetVariant(ctx context.Context, projectID string, variant *venue.AssetVariant) error {
	return s.inner.StoreAssetVariant(ctx, projectID, variant)
}

func (s *EventEmittingStore) GetAssetVariant(ctx context.Context, projectID, assetID, locale string) (*venue.AssetVariant, error) {
	return s.inner.GetAssetVariant(ctx, projectID, assetID, locale)
}

func (s *EventEmittingStore) WorkspaceHoldsBlob(ctx context.Context, workspaceID, blobKey string) (bool, error) {
	return s.inner.WorkspaceHoldsBlob(ctx, workspaceID, blobKey)
}

func (s *EventEmittingStore) ListAssetVariants(ctx context.Context, projectID, assetID string) ([]*venue.AssetVariant, error) {
	return s.inner.ListAssetVariants(ctx, projectID, assetID)
}

// Ensure EventEmittingStore implements ContentStore.
var _ store.ContentStore = (*EventEmittingStore)(nil)

// UpsertUnitDecisions forwards the optional DecisionStore capability to the
// wrapped store. The wrapper must carry it explicitly: a `store.(DecisionStore)`
// assertion sees the wrapper's method set, not the inner store's, so without
// this the capability vanishes exactly where the server needs it (the
// editor's review handler), while the worker, holding the raw store, keeps
// it. No event is emitted here; decision events live in block_history.
func (s *EventEmittingStore) UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error) {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return 0, fmt.Errorf("content store %T keeps no decision ledger", s.inner)
	}
	return ds.UpsertUnitDecisions(ctx, projectID, stream, decisions)
}

// ListUnitDecisions forwards the optional DecisionStore capability.
func (s *EventEmittingStore) ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error) {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return nil, nil
	}
	return ds.ListUnitDecisions(ctx, projectID, stream)
}

var _ store.VerdictReader = (*EventEmittingStore)(nil)

// ListVerdicts forwards the optional VerdictReader capability.
func (s *EventEmittingStore) ListVerdicts(ctx context.Context, projectID, stream string) ([]store.UnitVerdict, error) {
	return store.ListVerdicts(ctx, s.inner, projectID, stream)
}

var _ store.UntranslatedReader = (*EventEmittingStore)(nil)

// ListUntranslated forwards the optional UntranslatedReader capability.
func (s *EventEmittingStore) ListUntranslated(ctx context.Context, projectID, stream string, languages []string) ([]store.UntranslatedUnit, error) {
	r, ok := s.inner.(store.UntranslatedReader)
	if !ok {
		return nil, nil
	}
	return r.ListUntranslated(ctx, projectID, stream, languages)
}

var _ store.RejectionReader = (*EventEmittingStore)(nil)

// ListRejectedDecisions forwards the optional RejectionReader capability. A
// store without it holds no rejections to read.
func (s *EventEmittingStore) ListRejectedDecisions(ctx context.Context, projectID, stream, variant string) ([]venue.UnitDecision, error) {
	rr, ok := s.inner.(store.RejectionReader)
	if !ok {
		return nil, nil
	}
	return rr.ListRejectedDecisions(ctx, projectID, stream, variant)
}

// ListUnitDecisionsSince forwards the optional DecisionChangesReader
// capability. A store without it answers with its whole ledger and position
// 0, which a client reads as "ask for the whole ledger next time too".
func (s *EventEmittingStore) ListUnitDecisionsSince(ctx context.Context, projectID, stream string, since int64) ([]venue.UnitDecision, int64, error) {
	if dc, ok := s.inner.(store.DecisionChangesReader); ok {
		return dc.ListUnitDecisionsSince(ctx, projectID, stream, since)
	}
	decisions, err := s.ListUnitDecisions(ctx, projectID, stream)
	return decisions, 0, err
}

// DecisionsComponent forwards the optional DecisionsComponentReader
// capability. A store without it folds its whole ledger.
func (s *EventEmittingStore) DecisionsComponent(ctx context.Context, projectID, stream string) (string, error) {
	if dc, ok := s.inner.(store.DecisionsComponentReader); ok {
		return dc.DecisionsComponent(ctx, projectID, stream)
	}
	decisions, err := s.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		return "", err
	}
	return venue.DecisionsComponent(decisions), nil
}

var _ store.RetiredItemStore = (*EventEmittingStore)(nil)

// RetiredAmong forwards the optional RetiredItemStore capability. A store
// without it retires nothing.
func (s *EventEmittingStore) RetiredAmong(ctx context.Context, projectID string, names []string) ([]string, error) {
	rs, ok := s.inner.(store.RetiredItemStore)
	if !ok {
		return nil, nil
	}
	return rs.RetiredAmong(ctx, projectID, names)
}

var _ store.RejectionLedger = (*EventEmittingStore)(nil)

// RecordRepeatedDrafts forwards the optional RejectionLedger capability. A
// draft started on the server counts toward a unit's stop through here.
func (s *EventEmittingStore) RecordRepeatedDrafts(ctx context.Context, projectID, stream string, drafts []store.DraftBasis) error {
	rl, ok := s.inner.(store.RejectionLedger)
	if !ok {
		return fmt.Errorf("content store %T keeps no rejection tallies", s.inner)
	}
	return rl.RecordRepeatedDrafts(ctx, projectID, stream, drafts)
}

// ListRejectionTallies forwards the optional RejectionLedger capability. A
// store without it has counted no rejections.
func (s *EventEmittingStore) ListRejectionTallies(ctx context.Context, projectID, stream string) ([]store.RejectionTally, error) {
	rl, ok := s.inner.(store.RejectionLedger)
	if !ok {
		return nil, nil
	}
	return rl.ListRejectionTallies(ctx, projectID, stream)
}

// RejectedAwaitingDraft forwards the optional RejectionLedger capability. A
// store without it holds no rejection that waits for a draft.
func (s *EventEmittingStore) RejectedAwaitingDraft(ctx context.Context, projectID, stream string, blockIDs []string) (map[store.TargetRef]bool, error) {
	rl, ok := s.inner.(store.RejectionLedger)
	if !ok {
		return nil, nil
	}
	return rl.RejectedAwaitingDraft(ctx, projectID, stream, blockIDs)
}

var _ store.ItemNarrower = (*EventEmittingStore)(nil)

// NarrowItem forwards the optional ItemNarrower capability.
func (s *EventEmittingStore) NarrowItem(ctx context.Context, q store.ItemNarrowing) (store.NarrowedItem, error) {
	n, ok := s.inner.(store.ItemNarrower)
	if !ok {
		return store.NarrowedItem{}, fmt.Errorf("content store %T narrows no item", s.inner)
	}
	return n.NarrowItem(ctx, q)
}

var _ store.HeadingReader = (*EventEmittingStore)(nil)

// HeadingsAbove forwards the optional HeadingReader capability.
func (s *EventEmittingStore) HeadingsAbove(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]store.HeadingAbove, error) {
	h, err := capability[store.HeadingReader](s)
	if err != nil {
		return nil, err
	}
	return h.HeadingsAbove(ctx, projectID, stream, blockIDs)
}

var _ store.DocumentLister = (*EventEmittingStore)(nil)

// ListDocuments forwards the optional DocumentLister capability.
func (s *EventEmittingStore) ListDocuments(ctx context.Context, q store.DocumentQuery) (store.DocumentPage, error) {
	l, err := capability[store.DocumentLister](s)
	if err != nil {
		return store.DocumentPage{}, err
	}
	return l.ListDocuments(ctx, q)
}

// CountStandings forwards the optional DocumentLister capability.
func (s *EventEmittingStore) CountStandings(ctx context.Context, projectID, stream string, items, locales []string) (map[string]map[string]store.TranslationStandings, error) {
	l, err := capability[store.DocumentLister](s)
	if err != nil {
		return nil, err
	}
	return l.CountStandings(ctx, projectID, stream, items, locales)
}

var _ store.CheckRedraftLedger = (*EventEmittingStore)(nil)

// RecordCheckRedrafts forwards the optional CheckRedraftLedger capability.
func (s *EventEmittingStore) RecordCheckRedrafts(ctx context.Context, projectID, stream string, rows []store.CheckRedraft) error {
	l, ok := s.inner.(store.CheckRedraftLedger)
	if !ok {
		return fmt.Errorf("content store %T keeps no check redrafts", s.inner)
	}
	return l.RecordCheckRedrafts(ctx, projectID, stream, rows)
}

// ListCheckRedrafts forwards the optional CheckRedraftLedger capability. A
// store without it has recorded no redrafts.
func (s *EventEmittingStore) ListCheckRedrafts(ctx context.Context, projectID, stream, itemName string) ([]store.CheckRedraft, error) {
	l, ok := s.inner.(store.CheckRedraftLedger)
	if !ok {
		return nil, nil
	}
	return l.ListCheckRedrafts(ctx, projectID, stream, itemName)
}

// GetUnitDecision forwards the optional UnitDecisionReader capability. A store
// without it holds no ledger to read, which reads as "no decision yet": the
// same answer a unit awaiting its first decision gives.
func (s *EventEmittingStore) GetUnitDecision(ctx context.Context, projectID, stream, itemName, unit, variant string) (*venue.UnitDecision, error) {
	dr, ok := s.inner.(store.UnitDecisionReader)
	if !ok {
		return nil, nil
	}
	return dr.GetUnitDecision(ctx, projectID, stream, itemName, unit, variant)
}

// TallyDecisionBasis forwards the optional DecisionStore capability. A store
// that keeps no ledger grades nothing, which the dashboard reads as no stale
// units, the same answer a project with no decisions gives.
func (s *EventEmittingStore) TallyDecisionBasis(ctx context.Context, projectID, stream string) ([]store.DecisionBasisTally, error) {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return nil, nil
	}
	return ds.TallyDecisionBasis(ctx, projectID, stream)
}

// TallyGoverningBases forwards the optional GoverningTallier capability. A
// store without it holds no ledger to grade, the answer a project with no
// approvals gives.
func (s *EventEmittingStore) TallyGoverningBases(ctx context.Context, projectID, stream string) ([]store.GoverningBasisTally, error) {
	gt, ok := s.inner.(store.GoverningTallier)
	if !ok {
		return nil, nil
	}
	return gt.TallyGoverningBases(ctx, projectID, stream)
}

// RecordDraftBases forwards the optional DecisionStore capability. A store
// that keeps no ledger has no row to stamp, and the loop it serves reads the
// silence as "no draft recorded", which costs a re-draft and nothing else.
func (s *EventEmittingStore) RecordDraftBases(ctx context.Context, projectID, stream string, drafts []store.DraftBasis) error {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return nil
	}
	return ds.RecordDraftBases(ctx, projectID, stream, drafts)
}

// ListDraftBases forwards the optional DecisionStore capability.
func (s *EventEmittingStore) ListDraftBases(ctx context.Context, projectID, stream string) ([]store.DraftBasis, error) {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return nil, nil
	}
	return ds.ListDraftBases(ctx, projectID, stream)
}

// ListItemLedger forwards the optional DecisionStore capability.
func (s *EventEmittingStore) ListItemLedger(ctx context.Context, projectID, stream, itemName string, locale model.LocaleID) ([]store.LedgerRow, error) {
	ds, ok := s.inner.(store.DecisionStore)
	if !ok {
		return nil, nil
	}
	return ds.ListItemLedger(ctx, projectID, stream, itemName, locale)
}

// GetBlockAccess forwards the optional BlockAccessStore capability.
func (s *EventEmittingStore) GetBlockAccess(ctx context.Context, projectID, stream, blockID string) (string, string, error) {
	as, ok := s.inner.(store.BlockAccessStore)
	if !ok {
		return "", "", fmt.Errorf("content store %T keeps no access ladder", s.inner)
	}
	return as.GetBlockAccess(ctx, projectID, stream, blockID)
}

// LimitedBlocks forwards the optional BlockAccessStore capability.
func (s *EventEmittingStore) LimitedBlocks(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]store.BlockAccess, error) {
	as, ok := s.inner.(store.BlockAccessStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no access state", s.inner)
	}
	return as.LimitedBlocks(ctx, projectID, stream, blockIDs)
}

// SetBlockAccess forwards the optional BlockAccessStore capability.
func (s *EventEmittingStore) SetBlockAccess(ctx context.Context, projectID, stream, blockID, access, ownerID string) error {
	as, ok := s.inner.(store.BlockAccessStore)
	if !ok {
		return fmt.Errorf("content store %T keeps no access ladder", s.inner)
	}
	return as.SetBlockAccess(ctx, projectID, stream, blockID, access, ownerID)
}

// LastTargetAuthors forwards the optional TargetAuthorStore capability. The
// server holds this wrapper, so separation of duties at review and at publish
// reaches the underlying store through here or not at all.
func (s *EventEmittingStore) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[store.TargetRef]string, error) {
	as, ok := s.inner.(store.TargetAuthorStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no target authorship", s.inner)
	}
	return as.LastTargetAuthors(ctx, projectID, stream, blockIDs, locales)
}

// TargetCredits forwards the rest of the TargetAuthorStore capability.
func (s *EventEmittingStore) TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[store.TargetRef]store.TargetCredit, error) {
	as, ok := s.inner.(store.TargetAuthorStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no target authorship", s.inner)
	}
	return as.TargetCredits(ctx, projectID, stream, blockIDs, locales)
}

// DirectedTargets forwards the optional TargetAuthorStore capability.
func (s *EventEmittingStore) DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[store.TargetRef]bool, error) {
	as, ok := s.inner.(store.TargetAuthorStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no target authorship", s.inner)
	}
	return as.DirectedTargets(ctx, projectID, stream, blockIDs, locales)
}

// RecordSelfReview forwards the optional TargetAuthorStore capability.
func (s *EventEmittingStore) RecordSelfReview(ctx context.Context, projectID, stream, blockID, locale, member, text string) error {
	as, ok := s.inner.(store.TargetAuthorStore)
	if !ok {
		return fmt.Errorf("content store %T keeps no target authorship", s.inner)
	}
	return as.RecordSelfReview(ctx, projectID, stream, blockID, locale, member, text)
}

// SelfReviews forwards the optional TargetAuthorStore capability.
func (s *EventEmittingStore) SelfReviews(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[store.TargetRef]store.SelfReview, error) {
	as, ok := s.inner.(store.TargetAuthorStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no target authorship", s.inner)
	}
	return as.SelfReviews(ctx, projectID, stream, blockIDs, locales)
}

var _ store.DecisionProvenanceStore = (*EventEmittingStore)(nil)

// DecisionProvenance forwards the optional DecisionProvenanceStore
// capability. Carrying an overlay's review onto main on merge reads through
// here which decisions a member reviewed, and carries none without it.
func (s *EventEmittingStore) DecisionProvenance(ctx context.Context, projectID, stream string) (map[store.DecisionKey]store.DecisionProvenance, error) {
	ps, ok := s.inner.(store.DecisionProvenanceStore)
	if !ok {
		return nil, fmt.Errorf("content store %T records no decision provenance", s.inner)
	}
	return ps.DecisionProvenance(ctx, projectID, stream)
}

// CarryDecisions forwards the optional DecisionProvenanceStore capability. No
// event is emitted here, as for UpsertUnitDecisions.
func (s *EventEmittingStore) CarryDecisions(ctx context.Context, projectID, stream string, carried []store.CarriedDecision) (int, []store.DecisionKey, error) {
	ps, ok := s.inner.(store.DecisionProvenanceStore)
	if !ok {
		return 0, nil, fmt.Errorf("content store %T records no decision provenance", s.inner)
	}
	return ps.CarryDecisions(ctx, projectID, stream, carried)
}

// RefreshStatistics forwards the optional StatisticsStore capability. It changes
// no content, so there is nothing to announce.
func (s *EventEmittingStore) RefreshStatistics(ctx context.Context, projectID string) error {
	st, ok := s.inner.(store.StatisticsStore)
	if !ok {
		return nil
	}
	return st.RefreshStatistics(ctx, projectID)
}

var _ store.PushApplyStore = (*EventEmittingStore)(nil)

// ApplyPush forwards the optional PushApplyStore capability. A governance
// write through the context objects route projects the governance document
// on one transaction through here, and projects nothing without it. Writes
// fn makes on the transaction publish no events, as in the push worker,
// which holds the store undecorated.
func (s *EventEmittingStore) ApplyPush(ctx context.Context, fn func(store.PushApplier) error) error {
	as, ok := s.inner.(store.PushApplyStore)
	if !ok {
		return fmt.Errorf("content store %T applies no push on a transaction", s.inner)
	}
	return as.ApplyPush(ctx, fn)
}

// PushApplied forwards the optional PushApplyStore capability.
func (s *EventEmittingStore) PushApplied(ctx context.Context, jobID string) ([]byte, bool, error) {
	as, ok := s.inner.(store.PushApplyStore)
	if !ok {
		return nil, false, fmt.Errorf("content store %T applies no push on a transaction", s.inner)
	}
	return as.PushApplied(ctx, jobID)
}

// EditionWriters forwards the optional EditionWriterStore capability, which
// the push worker reads separation of duties through.
func (s *EventEmittingStore) EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]store.EditionWriter, error) {
	ws, ok := s.inner.(store.EditionWriterStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no edition writers", s.inner)
	}
	return ws.EditionWriters(ctx, projectID, stream, items)
}

// UpsertChannelAliasProposals forwards the optional ChannelAliasStore
// capability. Same reason as the decision ledger above: the server holds the
// wrapper, and an assertion against the wrapper's method set finds nothing
// without it: the push raises no proposals and the listing answers "store not
// configured", on a server whose store keeps the table.
func (s *EventEmittingStore) UpsertChannelAliasProposals(ctx context.Context, proposals []store.ChannelAliasProposal) (int, error) {
	as, ok := s.inner.(store.ChannelAliasStore)
	if !ok {
		return 0, fmt.Errorf("content store %T keeps no channel alias proposals", s.inner)
	}
	return as.UpsertChannelAliasProposals(ctx, proposals)
}

// ListChannelAliasProposals forwards the optional ChannelAliasStore capability.
func (s *EventEmittingStore) ListChannelAliasProposals(ctx context.Context, workspaceID, status string) ([]store.ChannelAliasProposal, error) {
	as, ok := s.inner.(store.ChannelAliasStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no channel alias proposals", s.inner)
	}
	return as.ListChannelAliasProposals(ctx, workspaceID, status)
}

// JudgeChannelAliasProposal forwards the optional ChannelAliasStore capability.
func (s *EventEmittingStore) JudgeChannelAliasProposal(ctx context.Context, j store.ChannelAliasJudgement) (bool, error) {
	as, ok := s.inner.(store.ChannelAliasStore)
	if !ok {
		return false, fmt.Errorf("content store %T keeps no channel alias proposals", s.inner)
	}
	return as.JudgeChannelAliasProposal(ctx, j)
}
