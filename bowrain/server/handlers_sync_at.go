package server

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/store"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// syncPullAt serves a pull at a release tag: the stream's translated blocks as
// the tag copied them when it was made. The cursor pages through that copy and
// is not a position in the stream's change log, so the client neither reads
// nor moves its own position with it.
//
// The page carries no context, decision ledger or freshness ref: those
// describe the stream now, and a pinned pull writes only the tag's
// translations. It carries no media either; a tag copies no assets.
func (s *Server) syncPullAt(c *echo.Context, projectID, stream, at string, cursor int64, limit int) error {
	ts, ok := s.ContentStore.(store.TagSnapshotStore)
	if !ok {
		return apiErr(c, http.StatusNotImplemented, "this server keeps no release snapshots")
	}
	page, err := ts.ReadTagSnapshot(c.Request().Context(), projectID, stream, at, cursor, limit)
	switch {
	case errors.Is(err, store.ErrTagNotFound):
		return apiErr(c, http.StatusNotFound, "stream "+stream+" has no tag "+at)
	case errors.Is(err, store.ErrNoTagSnapshot):
		return apiErr(c, http.StatusConflict, "tag "+at+" has no snapshot of the translations: only a release tag made by this server version or later has one")
	case err != nil:
		return serverErr(c, err)
	}

	resp := apiclient.RichPullResponse{
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
		At:      at,
		Blocks:  make([]apiclient.SyncBlock, 0, len(page.Blocks)),
	}
	var unaddressed []string
	for _, sb := range page.Blocks {
		if sb.ItemName == "" {
			unaddressed = append(unaddressed, sb.Block.ID)
			continue
		}
		resp.Blocks = append(resp.Blocks, apiclient.StoredBlockToSyncBlock(sb))
	}
	if len(unaddressed) > 0 {
		slog.WarnContext(c.Request().Context(), "sync pull at a tag: left out block rows that belong to no item",
			"project_id", projectID, "stream", stream, "tag", at, "count", len(unaddressed))
	}
	return writePullResponse(c, resp)
}
