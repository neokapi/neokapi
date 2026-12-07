package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/pinned"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Pinned collections are project settings (core/pinned) folded from the
// project's log. These routes append each change through the log's one writer
// (contextLog.Record), whose segment carries the signed-in member, and a push
// may not write the namespace (pushedPinnedWrite), so every write has an
// author the server stamped.
//
// Every collection is the team's: anyone who can view the project lists them,
// and any member who can write to it pins and unpins. The author of the write
// that created one, or a project manager, renames and deletes it.

// pinnedWritePermission is what pinning needs: any permission that writes to
// the project.
const pinnedWritePermission = platauth.PermEditSource | platauth.PermTranslate | platauth.PermReview |
	platauth.PermManageTerms | platauth.PermManageProject

// registerPinnedRoutes adds the pinned-collection routes under the project
// group /:ws.
func (s *Server) registerPinnedRoutes(g *echo.Group) {
	g.GET("/:id/context/pinned", s.HandleListPinned)
	g.POST("/:id/context/pinned", s.HandleCreatePinned)
	g.PATCH("/:id/context/pinned/:cid", s.HandleRenamePinned)
	g.DELETE("/:id/context/pinned/:cid", s.HandleDeletePinned)
	g.POST("/:id/context/pinned/:cid/items", s.HandleAddPinnedItems)
	g.POST("/:id/context/pinned/:cid/items/remove", s.HandleRemovePinnedItems)
	g.GET("/:id/context/pinned/:cid/review", s.HandlePinnedReview)
}

// PinnedItemInput names one node to pin, as `kind:id`.
type PinnedItemInput struct {
	Ref  string `json:"ref"`
	Note string `json:"note,omitempty"`
}

// CreatePinnedRequest creates a collection, with the items to start it with.
type CreatePinnedRequest struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Items       []PinnedItemInput `json:"items,omitempty"`
}

// RenamePinnedRequest renames a collection and replaces its description.
type RenamePinnedRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// PinnedItemsRequest adds items to a collection.
type PinnedItemsRequest struct {
	Items []PinnedItemInput `json:"items"`
}

// UnpinRequest removes items from a collection, each named `kind:id`.
type UnpinRequest struct {
	Refs []string `json:"refs"`
}

// PinnedListResponse is the project's collections.
type PinnedListResponse struct {
	Collections []pinned.Collection `json:"collections"`
}

// pinnedRequest is what every pinned route reads: the member, the log, and the
// collections folded from it with their authors attributed.
type pinnedRequest struct {
	member      LedgerMember
	log         *contextLog
	key         workspace.ProjectKey
	settings    map[string]string
	collections []pinned.Collection
}

func (s *Server) openPinned(c *echo.Context) (*pinnedRequest, error) {
	ctx := c.Request().Context()
	objects, ok := s.contextObjects()
	if !ok {
		return nil, errors.New("context objects not configured")
	}
	projectID := c.Param("id")
	key, err := objects.ContextKey(ctx, projectID)
	if err != nil {
		return nil, err
	}
	r := &pinnedRequest{
		member: ledgerMemberOf(c),
		key:    workspace.ProjectKey(key),
		log: &contextLog{
			objects: objects, cache: s.contextLogs.project(projectID), project: projectID, gate: s.projectGate(projectID),
			member: ledgerMemberOf(c), nameOf: s.displayName,
		},
		settings: map[string]string{},
	}
	if r.key == "" {
		return r, nil
	}
	if r.settings, err = projector.SettingsAsOf(ctx, r.log, r.key, time.Time{}); err != nil {
		return nil, err
	}
	first, err := projector.SettingsFirstWritten(ctx, r.log, r.key)
	if err != nil {
		return nil, err
	}
	_, _, pushers, err := r.log.cache.readPushers(ctx, objects, projectID)
	if err != nil {
		return nil, err
	}
	author := func(name string) string { return pushers[first[name]].UserID }
	for _, col := range pinned.FromSettings(r.settings) {
		col.CreatedBy = author(pinned.HeaderKey(col.ID))
		for i := range col.Items {
			col.Items[i].AddedBy = author(pinned.ItemKey(col.ID, col.Items[i].Ref))
		}
		r.collections = append(r.collections, col)
	}
	return r, nil
}

// collection finds a collection, or answers 404 and reports false.
func (r *pinnedRequest) collection(c *echo.Context) (pinned.Collection, bool, error) {
	for _, col := range r.collections {
		if col.ID == c.Param("cid") {
			return col, true, nil
		}
	}
	return pinned.Collection{}, false, c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such pinned collection"})
}

// owns reports whether the member may rename or delete a collection.
func (r *pinnedRequest) owns(col pinned.Collection) bool {
	return (col.CreatedBy != "" && col.CreatedBy == r.member.UserID) || r.member.Permissions.Has(platauth.PermManageProject)
}

// touched is a collection's header after a change by the member, as the log
// holds it (the writer's own record, not the attributed author).
func (r *pinnedRequest) touched(col pinned.Collection, at time.Time) (pinned.Header, error) {
	stored, ok := pinned.Find(r.settings, col.ID)
	if !ok {
		return pinned.Header{}, fmt.Errorf("pinned collection %s is not held", col.ID)
	}
	h := stored.Header
	h.UpdatedBy, h.UpdatedAt = r.member.UserID, at
	return h, nil
}

// write appends a change to the project's log as one settings.write.
func (r *pinnedRequest) write(ctx context.Context, ch pinned.Change) error {
	if r.key == "" {
		return ErrNoContextKey
	}
	op, err := projector.SettingsWrite(r.key, time.Now(), projector.Origin{By: contextLedgerWriter}, ch.Put, ch.Remove)
	if err != nil {
		return err
	}
	_, err = r.log.Record(ctx, op)
	return err
}

// pinnedError answers a failure of a pinned-collection route.
func pinnedError(c *echo.Context, err error) error {
	if errors.Is(err, ErrNoContextKey) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	return serverErr(c, err)
}

// requirePinnedWrite refuses a member who cannot write to the project.
func (s *Server) requirePinnedWrite(c *echo.Context) error {
	if perms, _ := c.Get("project_permissions").(platauth.Permission); perms&pinnedWritePermission != 0 {
		return nil
	}
	return s.requirePermission(c, pinnedWritePermission)
}

// pinnedItems reads the items of a request as pins by member, refusing a
// reference that names no node.
func pinnedItems(in []PinnedItemInput, member string, at time.Time) ([]pinned.Item, error) {
	out := make([]pinned.Item, 0, len(in))
	for _, it := range in {
		ref, err := contextnav.ParseRef(it.Ref)
		if err != nil {
			return nil, err
		}
		out = append(out, pinned.Item{Ref: ref, Note: strings.TrimSpace(it.Note), AddedBy: member, AddedAt: at})
	}
	return out, nil
}

// HandleListPinned answers GET /:ws/:id/context/pinned.
func (s *Server) HandleListPinned(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	out := PinnedListResponse{Collections: r.collections}
	if out.Collections == nil {
		out.Collections = []pinned.Collection{}
	}
	return c.JSON(http.StatusOK, out)
}

// HandleCreatePinned answers POST /:ws/:id/context/pinned.
func (s *Server) HandleCreatePinned(c *echo.Context) error {
	if err := s.requirePinnedWrite(c); err != nil {
		return err
	}
	var req CreatePinnedRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	at := time.Now().UTC()
	h := pinned.Header{
		ID: pinned.NewID(), Name: strings.TrimSpace(req.Name), Description: strings.TrimSpace(req.Description),
		CreatedBy: r.member.UserID, CreatedAt: at, UpdatedBy: r.member.UserID, UpdatedAt: at,
	}
	header, err := pinned.PutHeader(h)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	items, err := pinnedItems(req.Items, r.member.UserID, at)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	add, err := pinned.AddItems(h.ID, items)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := r.write(c.Request().Context(), pinned.Merge(header, add)); err != nil {
		return pinnedError(c, err)
	}
	return s.answerPinned(c, h.ID, http.StatusCreated)
}

// HandleRenamePinned answers PATCH /:ws/:id/context/pinned/:cid.
func (s *Server) HandleRenamePinned(c *echo.Context) error {
	if err := s.requirePinnedWrite(c); err != nil {
		return err
	}
	var req RenamePinnedRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, ok, err := r.collection(c)
	if !ok {
		return err
	}
	if !r.owns(col) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "only the collection's creator or a project manager renames it"})
	}
	h, err := r.touched(col, time.Now().UTC())
	if err != nil {
		return serverErr(c, err)
	}
	h.Name, h.Description = strings.TrimSpace(req.Name), strings.TrimSpace(req.Description)
	header, err := pinned.PutHeader(h)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := r.write(c.Request().Context(), header); err != nil {
		return pinnedError(c, err)
	}
	return s.answerPinned(c, col.ID, http.StatusOK)
}

// HandleAddPinnedItems answers POST /:ws/:id/context/pinned/:cid/items.
func (s *Server) HandleAddPinnedItems(c *echo.Context) error {
	if err := s.requirePinnedWrite(c); err != nil {
		return err
	}
	var req PinnedItemsRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, ok, err := r.collection(c)
	if !ok {
		return err
	}
	at := time.Now().UTC()
	items, err := pinnedItems(req.Items, r.member.UserID, at)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	add, err := pinned.AddItems(col.ID, items)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	h, err := r.touched(col, at)
	if err != nil {
		return serverErr(c, err)
	}
	header, err := pinned.PutHeader(h)
	if err != nil {
		return serverErr(c, err)
	}
	if err := r.write(c.Request().Context(), pinned.Merge(header, add)); err != nil {
		return pinnedError(c, err)
	}
	return s.answerPinned(c, col.ID, http.StatusOK)
}

// HandleRemovePinnedItems answers POST /:ws/:id/context/pinned/:cid/items/remove.
func (s *Server) HandleRemovePinnedItems(c *echo.Context) error {
	if err := s.requirePinnedWrite(c); err != nil {
		return err
	}
	var req UnpinRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, ok, err := r.collection(c)
	if !ok {
		return err
	}
	refs := make([]contextnav.Ref, 0, len(req.Refs))
	for _, raw := range req.Refs {
		ref, err := contextnav.ParseRef(raw)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		}
		refs = append(refs, ref)
	}
	h, err := r.touched(col, time.Now().UTC())
	if err != nil {
		return serverErr(c, err)
	}
	header, err := pinned.PutHeader(h)
	if err != nil {
		return serverErr(c, err)
	}
	if err := r.write(c.Request().Context(), pinned.Merge(header, pinned.RemoveItems(col.ID, refs))); err != nil {
		return pinnedError(c, err)
	}
	return s.answerPinned(c, col.ID, http.StatusOK)
}

// HandleDeletePinned answers DELETE /:ws/:id/context/pinned/:cid.
func (s *Server) HandleDeletePinned(c *echo.Context) error {
	if err := s.requirePinnedWrite(c); err != nil {
		return err
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, ok, err := r.collection(c)
	if !ok {
		return err
	}
	if !r.owns(col) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "only the collection's creator or a project manager deletes it"})
	}
	if err := r.write(c.Request().Context(), pinned.Delete(r.settings, col.ID)); err != nil {
		return pinnedError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// answerPinned answers with collection cid as the log now folds it, with its
// authors attributed.
func (s *Server) answerPinned(c *echo.Context, cid string, status int) error {
	r, err := s.openPinned(c)
	if err != nil {
		return serverErr(c, err)
	}
	for _, col := range r.collections {
		if col.ID == cid {
			return c.JSON(status, col)
		}
	}
	return serverErr(c, fmt.Errorf("pinned collection %s is not held after the write", cid))
}

// pushedPinnedWrite returns the id of the first pushed operation that writes a
// setting in the pinned namespace, empty when none does.
func pushedPinnedWrite(ctx context.Context, ops []workspace.Op, blobs projector.LogReader) (string, error) {
	for _, op := range ops {
		names, err := projector.SettingNames(ctx, blobs, op)
		if err != nil {
			return "", err
		}
		for _, name := range names {
			if strings.HasPrefix(name, pinned.Prefix) {
				return op.ID, nil
			}
		}
	}
	return "", nil
}

// batchBlobs reads the blobs a pushed operation names: from the batch that
// carries it, or from what the project holds.
type batchBlobs struct {
	batch   []platstore.ContextObject
	cos     platstore.ContextObjectStore
	project string
}

func (batchBlobs) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) {
	return nil, nil
}

func (b batchBlobs) Blob(ctx context.Context, digest string) ([]byte, error) {
	name := workspace.BlobObjectName(digest)
	for _, obj := range b.batch {
		if obj.Name == name {
			return obj.Data, nil
		}
	}
	obj, err := b.cos.GetContextObject(ctx, b.project, name)
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	return obj.Data, nil
}
