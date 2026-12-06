package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/pinned"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Pinned collections are project settings (core/pinned), a projection of the
// project's operation log. These routes read them by folding the log
// (projector.SettingsAsOf) and change them by appending a settings.write
// through the log's one writer (contextLog.Record). The server keeps no table
// of its own for them.
//
// Any member who can view the project may list, create and pin. A collection
// that is not shared is its creator's alone. A shared one takes pins from every
// member; its creator or a project manager shares or deletes it.

// registerPinnedRoutes adds the pinned-collection routes under the project
// group /:ws.
func (s *Server) registerPinnedRoutes(g *echo.Group) {
	g.GET("/:id/context/pinned", s.HandleListPinned)
	g.POST("/:id/context/pinned", s.HandleCreatePinned)
	g.DELETE("/:id/context/pinned/:cid", s.HandleDeletePinned)
	g.POST("/:id/context/pinned/:cid/items", s.HandleAddPinnedItems)
	g.POST("/:id/context/pinned/:cid/items/remove", s.HandleRemovePinnedItems)
	g.POST("/:id/context/pinned/:cid/share", s.HandleSharePinned)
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
	Shared      bool              `json:"shared"`
	Items       []PinnedItemInput `json:"items,omitempty"`
}

// PinnedItemsRequest adds items to a collection.
type PinnedItemsRequest struct {
	Items []PinnedItemInput `json:"items"`
}

// UnpinRequest removes items from a collection, each named `kind:id`.
type UnpinRequest struct {
	Refs []string `json:"refs"`
}

// SharePinnedRequest shares a collection with the team, or takes it back.
type SharePinnedRequest struct {
	Shared bool `json:"shared"`
}

// PinnedListResponse is the collections a member sees.
type PinnedListResponse struct {
	Collections []pinned.Collection `json:"collections"`
}

// pinnedLog is the project's log for reading and writing pinned collections,
// as member, and the project key its operations are recorded under.
func (s *Server) pinnedLog(ctx context.Context, projectID string, member LedgerMember) (*contextLog, workspace.ProjectKey, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, "", errors.New("context objects not configured")
	}
	key, err := objects.ContextKey(ctx, projectID)
	if err != nil {
		return nil, "", err
	}
	return &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(projectID),
		project: projectID,
		member:  member,
		nameOf:  s.displayName,
	}, workspace.ProjectKey(key), nil
}

// pinnedSettings is the project's settings, folded from its log.
func pinnedSettings(ctx context.Context, log *contextLog, key workspace.ProjectKey) (map[string]string, error) {
	if key == "" {
		return map[string]string{}, nil
	}
	return projector.SettingsAsOf(ctx, log, key, time.Time{})
}

// writePinned appends a change to the project's log as one settings.write.
func writePinned(ctx context.Context, log *contextLog, key workspace.ProjectKey, ch pinned.Change) error {
	if key == "" {
		return ErrNoContextKey
	}
	op, err := projector.SettingsWrite(key, time.Now(), projector.Origin{By: contextLedgerWriter}, ch.Put, ch.Remove)
	if err != nil {
		return err
	}
	_, err = log.Record(ctx, op)
	return err
}

// pinnedError answers a failure of a pinned-collection route.
func pinnedError(c *echo.Context, err error) error {
	if errors.Is(err, ErrNoContextKey) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	return serverErr(c, err)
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

// pinnedRequest opens what every pinned route needs: the member, the log and
// the settings folded from it.
type pinnedRequest struct {
	member   LedgerMember
	log      *contextLog
	key      workspace.ProjectKey
	settings map[string]string
}

func (s *Server) openPinned(c *echo.Context) (*pinnedRequest, error) {
	member := ledgerMemberOf(c)
	log, key, err := s.pinnedLog(c.Request().Context(), c.Param("id"), member)
	if err != nil {
		return nil, err
	}
	settings, err := pinnedSettings(c.Request().Context(), log, key)
	if err != nil {
		return nil, err
	}
	return &pinnedRequest{member: member, log: log, key: key, settings: settings}, nil
}

// collection finds a collection the member sees, or answers 404.
func (r *pinnedRequest) collection(c *echo.Context) (pinned.Collection, error) {
	col, ok := pinned.Find(r.settings, c.Param("cid"))
	if !ok || !col.Visible(r.member.UserID) {
		return pinned.Collection{}, c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such pinned collection"})
	}
	return col, nil
}

// owns reports whether the member may share, unshare or delete a collection.
func (r *pinnedRequest) owns(col pinned.Collection) bool {
	return col.CreatedBy == r.member.UserID || r.member.Permissions.Has(platauth.PermManageProject)
}

// touched is a collection's header after a change by the member.
func (r *pinnedRequest) touched(col pinned.Collection, at time.Time) pinned.Header {
	h := col.Header
	h.UpdatedBy, h.UpdatedAt = r.member.UserID, at
	return h
}

// HandleListPinned answers GET /:ws/:id/context/pinned: the collections the
// member sees.
func (s *Server) HandleListPinned(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	out := PinnedListResponse{Collections: []pinned.Collection{}}
	for _, col := range pinned.FromSettings(r.settings) {
		if col.Visible(r.member.UserID) {
			out.Collections = append(out.Collections, col)
		}
	}
	return c.JSON(http.StatusOK, out)
}

// HandleCreatePinned answers POST /:ws/:id/context/pinned.
func (s *Server) HandleCreatePinned(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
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
		CreatedBy: r.member.UserID, CreatedAt: at, UpdatedBy: r.member.UserID, UpdatedAt: at, Shared: req.Shared,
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
	if err := writePinned(c.Request().Context(), r.log, r.key, pinned.Merge(header, add)); err != nil {
		return pinnedError(c, err)
	}
	if items == nil {
		items = []pinned.Item{}
	}
	return c.JSON(http.StatusCreated, pinned.Collection{Header: h, Items: items})
}

// HandleAddPinnedItems answers POST /:ws/:id/context/pinned/:cid/items.
func (s *Server) HandleAddPinnedItems(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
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
	col, err := r.collection(c)
	if err != nil || col.ID == "" {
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
	header, err := pinned.PutHeader(r.touched(col, at))
	if err != nil {
		return serverErr(c, err)
	}
	return s.writePinnedAndAnswer(c, r, col.ID, pinned.Merge(header, add))
}

// HandleRemovePinnedItems answers POST /:ws/:id/context/pinned/:cid/items/remove.
func (s *Server) HandleRemovePinnedItems(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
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
	col, err := r.collection(c)
	if err != nil || col.ID == "" {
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
	header, err := pinned.PutHeader(r.touched(col, time.Now().UTC()))
	if err != nil {
		return serverErr(c, err)
	}
	return s.writePinnedAndAnswer(c, r, col.ID, pinned.Merge(header, pinned.RemoveItems(col.ID, refs)))
}

// HandleSharePinned answers POST /:ws/:id/context/pinned/:cid/share.
func (s *Server) HandleSharePinned(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	var req SharePinnedRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, err := r.collection(c)
	if err != nil || col.ID == "" {
		return err
	}
	if !r.owns(col) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "only the collection's creator or a project manager shares it"})
	}
	h := r.touched(col, time.Now().UTC())
	h.Shared = req.Shared
	header, err := pinned.PutHeader(h)
	if err != nil {
		return serverErr(c, err)
	}
	return s.writePinnedAndAnswer(c, r, col.ID, header)
}

// HandleDeletePinned answers DELETE /:ws/:id/context/pinned/:cid.
func (s *Server) HandleDeletePinned(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	r, err := s.openPinned(c)
	if err != nil {
		return pinnedError(c, err)
	}
	col, err := r.collection(c)
	if err != nil || col.ID == "" {
		return err
	}
	if !r.owns(col) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "only the collection's creator or a project manager deletes it"})
	}
	if err := writePinned(c.Request().Context(), r.log, r.key, pinned.Delete(r.settings, col.ID)); err != nil {
		return pinnedError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// writePinnedAndAnswer writes a change to collection cid and answers with the
// collection as the log now folds it.
func (s *Server) writePinnedAndAnswer(c *echo.Context, r *pinnedRequest, cid string, ch pinned.Change) error {
	ctx := c.Request().Context()
	if err := writePinned(ctx, r.log, r.key, ch); err != nil {
		return pinnedError(c, err)
	}
	settings, err := pinnedSettings(ctx, r.log, r.key)
	if err != nil {
		return serverErr(c, err)
	}
	col, _ := pinned.Find(settings, cid)
	return c.JSON(http.StatusOK, col)
}
