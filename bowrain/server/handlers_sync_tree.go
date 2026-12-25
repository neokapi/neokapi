package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
)

// HandleSyncTree answers with the stream's content reduced to hashes, at a
// known ref.
//
// GET /sync/:ref/tree[?scope=<pattern>&scope=<pattern>]
// POST /sync/:ref/tree {"scope": ["<pattern>", ...]}
//
// The POST form carries the scope in the body. A push's scope lists every file
// its patterns match that no format reads, and for a large project that query
// string passes the 8 KB URL limit of the CDN in front of the server, which
// rejects the request before it arrives.
//
// This is the fetch a push is built on. It replaces a negotiation that
// descended one item at a time — a few hundred files were a few hundred
// sequential round trips before a byte of content moved, and a first push,
// having no cache, paid it for every item. The producer now diffs its scan
// against this locally and knows exactly which blocks are missing.
//
// The response carries the ref it was computed at, which is what makes the
// producer's local mirror a mirror rather than a hopeful cache: the commit
// asserts that ref, so a tree that went stale between fetch and push is
// refused rather than acted on.
//
// A root hash is served as the ETag, so a warm producer re-validates in one
// conditional request instead of reading the whole tree back.
func (s *Server) HandleSyncTree(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "content store not configured")
	}

	projectID := c.Param("id")
	stream := refParam(c)
	scope, err := treeScope(c)
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	diffEngine := bowsync.NewDiffEngine(s.ContentStore, s.SyncCache)
	tree, err := diffEngine.LoadTree(ctx, projectID, stream, scope)
	if err != nil {
		return serverErr(c, err)
	}
	// An overlay holds only what differs from main, and reads as main beneath
	// it, less the files its change removes: a preview then sends only what
	// main lacks. Before its first preview an overlay has no row, and a
	// producer about to preview into it asks for the overlay reading
	// (?overlay=1), which is main's tree. A tree without what lies beneath the
	// overlay would have the producer send all of it, so a stream that cannot
	// be read answers for another try.
	st, err := s.ContentStore.GetStream(ctx, projectID, stream)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return streamUnavailable(c, err)
	}
	if err != nil {
		st = nil
	}
	streams := []string{stream}
	unborn := st == nil && stream != mainStream && c.QueryParam("overlay") == "1"
	if (st != nil && st.IsOverlay()) || unborn {
		under, err := diffEngine.LoadTree(ctx, projectID, mainStream, scope)
		if err != nil {
			return serverErr(c, err)
		}
		for _, path := range st.OverlayRemoved() {
			delete(under, path)
		}
		maps.Copy(under, tree)
		tree = under
		streams = []string{mainStream, stream}
	}
	if err := diffEngine.MarkDecided(ctx, projectID, tree, streams...); err != nil {
		return serverErr(c, err)
	}

	// The ref is best-effort in the same way the push's is: one that cannot be
	// computed costs the producer its compare-and-swap, never its content.
	currentRef, refErr := bowsync.CurrentRef(ctx, s.streamRefSource(), projectID, stream)
	if refErr != nil {
		currentRef = ref.Ref{}
	}

	root := bowsync.TreeRootHash(tree)
	etag := `"` + bowsync.TreeTag(tree) + `"`
	if match := c.Request().Header.Get("If-None-Match"); match != "" && etagMatches(match, etag) {
		c.Response().Header().Set("ETag", etag)
		return c.NoContent(http.StatusNotModified)
	}
	c.Response().Header().Set("ETag", etag)

	// A list rather than a map, in path order, so the body is byte-identical
	// for identical content and the ETag means what it claims.
	paths := bowsync.SortedPaths(tree)
	items := make([]venue.TreeItem, 0, len(paths))
	for _, p := range paths {
		items = append(items, tree[p])
	}

	return c.JSON(http.StatusOK, map[string]any{
		"ref":       currentRef,
		"root_hash": root,
		"items":     items,
	})
}

// treeScope reads the scope from the query string of a GET or the JSON body of
// a POST.
func treeScope(c *echo.Context) (venue.Scope, error) {
	if c.Request().Method != http.MethodPost {
		return venue.Scope(c.QueryParams()["scope"]), nil
	}
	var body struct {
		Scope []string `json:"scope"`
	}
	if err := json.NewDecoder(c.Request().Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid tree request body: %w", err)
	}
	return venue.Scope(body.Scope), nil
}

// etagMatches compares a request's If-None-Match against the tag served,
// tolerating the weak prefix and a comma-separated list.
func etagMatches(header, etag string) bool {
	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimSpace(candidate)
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}
