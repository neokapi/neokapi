package server

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// HandleListStreams returns all streams for a project.
// GET /api/v1/projects/:id/streams?include_archived=true
func (s *Server) HandleListStreams(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	includeArchived := boolParam(c, "include_archived")

	streams, err := s.ContentStore.ListStreams(c.Request().Context(), projectID, includeArchived)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, streams)
}

// HandleCreateStream creates a new stream in a project.
// POST /api/v1/projects/:id/streams
func (s *Server) HandleCreateStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")

	var req struct {
		Name        string            `json:"name"`
		Parent      string            `json:"parent"`
		Description string            `json:"description"`
		Visibility  string            `json:"visibility"`
		Properties  map[string]string `json:"properties,omitempty"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "stream name is required"})
	}
	if store.ReservedStream(req.Name) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: store.ErrReservedStream.Error()})
	}
	if err := serverOwnedStreamProperty(req.Properties); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Parent == "" {
		req.Parent = "main"
	}

	visibility := store.StreamPublic
	if req.Visibility != "" {
		visibility = store.StreamVisibility(req.Visibility)
	}

	// Get the parent's latest cursor for branching.
	baseCursor, _ := s.ContentStore.LatestCursor(c.Request().Context(), projectID, req.Parent)

	createdBy := ""
	if claims, ok := c.Get("user_claims").(map[string]any); ok {
		if sub, ok := claims["sub"].(string); ok {
			createdBy = sub
		}
	}

	st := &store.Stream{
		ProjectID:   projectID,
		Name:        req.Name,
		Parent:      req.Parent,
		BaseCursor:  baseCursor,
		Visibility:  visibility,
		Description: req.Description,
		CreatedBy:   createdBy,
		// Properties carry extensible metadata such as the stream-level
		// voice binding (voice_profile_id).
		Properties: req.Properties,
	}

	bs, ok := s.ContentStore.(store.StreamBranchStore)
	if !ok {
		return c.JSON(http.StatusNotImplemented, ErrorResponse{Error: "this deployment's store does not branch"})
	}
	if err := bs.CreateStream(c.Request().Context(), st); err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusCreated, st)
}

// HandleGetStream returns a single stream.
// GET /api/v1/projects/:id/streams/:stream
func (s *Server) HandleGetStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	st, err := s.ContentStore.GetStream(c.Request().Context(), projectID, streamName)
	if err != nil {
		return streamErr(c, err)
	}

	return c.JSON(http.StatusOK, st)
}

// HandleUpdateStream updates a stream's metadata.
// PATCH /api/v1/projects/:id/streams/:stream
func (s *Server) HandleUpdateStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")
	ctx := c.Request().Context()

	st, err := s.ContentStore.GetStream(ctx, projectID, streamName)
	if err != nil {
		return streamErr(c, err)
	}

	var req struct {
		Description *string           `json:"description"`
		Visibility  *string           `json:"visibility"`
		Properties  map[string]string `json:"properties,omitempty"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := serverOwnedStreamProperty(req.Properties); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if req.Description != nil {
		st.Description = *req.Description
	}
	if req.Visibility != nil {
		st.Visibility = store.StreamVisibility(*req.Visibility)
	}
	// Properties carry extensible metadata such as the stream-level voice
	// binding (voice_profile_id). Merge so a single-key update never drops
	// other keys, mirroring the project properties merge.
	var settings []platev.SettingChange
	if req.Properties != nil {
		before := maps.Clone(st.Properties)
		if st.Properties == nil {
			st.Properties = make(map[string]string)
		}
		maps.Copy(st.Properties, req.Properties)
		settings = changedCheckSettings(before, st.Properties)
	}

	if err := s.ContentStore.UpdateStream(ctx, st); err != nil {
		return serverErr(c, err)
	}
	// A changed voice binding reaches the checks at every point of the
	// stream, so the stream is marked for a recheck (convergence_voice.go).
	if len(settings) > 0 {
		if proj, err := s.ContentStore.GetProject(ctx, projectID); err == nil {
			s.emitAudit(c, auditEvent{
				Type:         platev.EventRecipeChanged,
				WorkspaceID:  proj.WorkspaceID,
				ProjectID:    projectID,
				ResourceType: "stream",
				ResourceID:   st.Name,
				Data: platev.RecipeChange{
					Source: recipeChangeSourceStream, Stream: st.Name, Settings: settings,
				}.Data(),
			})
		}
	}

	return c.JSON(http.StatusOK, st)
}

// HandleArchiveStream archives (soft-deletes) a stream.
// DELETE /api/v1/projects/:id/streams/:stream
func (s *Server) HandleArchiveStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	if streamName == "main" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "cannot archive the main stream"})
	}

	ctx := c.Request().Context()
	stream, err := s.ContentStore.GetStream(ctx, projectID, streamName)
	if err != nil {
		return streamErr(c, err)
	}

	stream.Archived = true
	if err := s.ContentStore.UpdateStream(ctx, stream); err != nil {
		return serverErr(c, err)
	}

	return c.NoContent(http.StatusNoContent)
}

// HandleMergeStream merges a stream into its parent.
// POST /api/v1/projects/:id/streams/:stream/merge
func (s *Server) HandleMergeStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	var req struct {
		DryRun bool `json:"dry_run"`
	}
	// A body that will not parse must not be read as "dry_run: false". Echo
	// binds an empty body without error, so omitting the body still means a
	// real merge. A caller who sent a body that does not parse asked for
	// something, and what they most often ask for here is the preview.
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	bs, ok := s.ContentStore.(store.StreamBranchStore)
	if !ok {
		return c.JSON(http.StatusNotImplemented, ErrorResponse{Error: "this deployment's store does not branch"})
	}
	result, err := bs.MergeStream(c.Request().Context(), projectID, streamName, store.MergeOptions{
		DryRun: req.DryRun,
	})
	if err != nil {
		return streamErr(c, err)
	}

	return c.JSON(http.StatusOK, result)
}

// HandleDiffStream returns the diff between a stream and its parent.
// GET /api/v1/projects/:id/streams/:stream/diff
func (s *Server) HandleDiffStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	bs, ok := s.ContentStore.(store.StreamBranchStore)
	if !ok {
		return c.JSON(http.StatusNotImplemented, ErrorResponse{Error: "this deployment's store does not branch"})
	}
	diff, err := bs.DiffStream(c.Request().Context(), projectID, streamName)
	if err != nil {
		return streamErr(c, err)
	}

	return c.JSON(http.StatusOK, diff)
}

// HandleLockStream locks a stream to prevent further content changes.
// POST /api/v1/projects/:id/streams/:stream/lock
func (s *Server) HandleLockStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	userID := ""
	if claims, ok := c.Get("user_claims").(map[string]any); ok {
		if sub, ok := claims["sub"].(string); ok {
			userID = sub
		}
	}

	if err := s.ContentStore.LockStream(c.Request().Context(), projectID, streamName, userID); err != nil {
		if errors.Is(err, store.ErrStreamLocked) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "stream is already locked"})
		}
		return notFoundOr(c, err, "stream")
	}

	st, err := s.ContentStore.GetStream(c.Request().Context(), projectID, streamName)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, st)
}

// HandleUnlockStream unlocks a previously locked stream.
// POST /api/v1/projects/:id/streams/:stream/unlock
func (s *Server) HandleUnlockStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	if err := s.ContentStore.UnlockStream(c.Request().Context(), projectID, streamName); err != nil {
		return notFoundOr(c, err, "stream")
	}

	st, err := s.ContentStore.GetStream(c.Request().Context(), projectID, streamName)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, st)
}

// HandleListStreamTags returns all tags for a stream.
// GET /api/v1/projects/:id/streams/:stream/tags
func (s *Server) HandleListStreamTags(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")

	tags, err := s.ContentStore.ListStreamTags(c.Request().Context(), projectID, streamName)
	if err != nil {
		return serverErr(c, err)
	}
	if tags == nil {
		tags = []*store.StreamTag{}
	}

	return c.JSON(http.StatusOK, tags)
}

// HandleCreateStreamTag creates a new tag on a stream.
// POST /api/v1/projects/:id/streams/:stream/tags
func (s *Server) HandleCreateStreamTag(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")

	var req struct {
		Name     string            `json:"name"`
		Stream   string            `json:"stream"` // Bowrain AD-011: stream specified in body, not URL
		Kind     string            `json:"kind"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "tag name is required"})
	}
	// Bowrain AD-011: stream comes from body (tags are project-level peers to streams).
	// Fall back to :stream param for backward compat with old nested routes.
	streamName := req.Stream
	if streamName == "" {
		streamName = c.Param("stream")
	}
	if streamName == "" {
		streamName = "main"
	}

	kind := store.TagKindCustom
	if req.Kind != "" {
		kind = store.StreamTagKind(req.Kind)
	}

	createdBy := ""
	if claims, ok := c.Get("user_claims").(map[string]any); ok {
		if sub, ok := claims["sub"].(string); ok {
			createdBy = sub
		}
	}

	// A tag names one state for good, so a name already in use is refused
	// in words rather than by the database's unique index.
	if existing, err := s.ContentStore.GetStreamTag(c.Request().Context(), projectID, streamName, req.Name); err == nil && existing != nil {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: fmt.Sprintf("stream %s already has a tag %s; choose another name", streamName, req.Name)})
	}

	// A release tag reads its cursor in the transaction that copies the
	// translations, so the two describe one state.
	var cursor int64
	if kind != store.TagKindRelease {
		cursor, _ = s.ContentStore.LatestCursor(c.Request().Context(), projectID, streamName)
	}

	tag := &store.StreamTag{
		ProjectID: projectID,
		Stream:    streamName,
		Name:      req.Name,
		Kind:      kind,
		Cursor:    cursor,
		Metadata:  req.Metadata,
		CreatedBy: createdBy,
	}

	if err := s.ContentStore.CreateStreamTag(c.Request().Context(), tag); err != nil {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}

	return c.JSON(http.StatusCreated, tag)
}

// HandleGetStreamTag returns a single tag.
// Bowrain AD-011: GET /:ws/:id/tags/:tag (project-level, no stream in URL)
func (s *Server) HandleGetStreamTag(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream") // empty for new routes, present for legacy
	tagName := c.Param("tag")

	tag, err := s.ContentStore.GetStreamTag(c.Request().Context(), projectID, streamName, tagName)
	if errors.Is(err, store.ErrTagNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "tag not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, tag)
}

// HandleDeleteStreamTag removes a tag.
// Bowrain AD-011: DELETE /:ws/:id/tags/:tag (project-level, no stream in URL)
func (s *Server) HandleDeleteStreamTag(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream") // empty for new routes, present for legacy
	tagName := c.Param("tag")

	if err := s.ContentStore.DeleteStreamTag(c.Request().Context(), projectID, streamName, tagName); err != nil {
		return notFoundOr(c, err, "tag", store.ErrTagNotFound)
	}

	return c.NoContent(http.StatusNoContent)
}

// HandleListProjectTags returns all tags across all streams in a project.
// GET /api/v1/projects/:id/tags
func (s *Server) HandleListProjectTags(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	kind := store.StreamTagKind(c.QueryParam("kind"))

	tags, err := s.ContentStore.ListProjectTags(c.Request().Context(), projectID, kind)
	if err != nil {
		return serverErr(c, err)
	}
	if tags == nil {
		tags = []*store.StreamTag{}
	}

	return c.JSON(http.StatusOK, tags)
}

// serverOwnedStreamProperty refuses a stream property only the server sets:
// an overlay's own properties, such as its origin, by which a forge finds
// the overlay, and the content model a push recorded.
func serverOwnedStreamProperty(props map[string]string) error {
	for k := range props {
		if strings.HasPrefix(k, store.StreamPropertyOverlayPrefix) || k == venue.ContentModelEpochProperty {
			return fmt.Errorf("stream property %q is set by the server", k)
		}
	}
	return nil
}

// streamErr answers 404 when err says the stream, or the project it is read
// in, does not exist, and serverErr otherwise. The store's own words for a
// missing row stay out of the answer.
func streamErr(c *echo.Context, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "stream not found"})
	}
	return serverErr(c, err)
}
