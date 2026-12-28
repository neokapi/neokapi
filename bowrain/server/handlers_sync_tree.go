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
// known ref. A push compares its scan with it, so one request says which blocks
// are missing. The commit names the same ref, and a tree that is outdated by
// then is refused.
//
// GET /sync/:ref/tree[?scope=<pattern>&scope=<pattern>]
// POST /sync/:ref/tree {"scope": ["<pattern>", ...], "languages": ["<language>", ...]}
//
// The POST form has the scope in the body, because the scope of a large project
// passes the 8 KB URL limit of the CDN in front of the server.
//
// A push that names languages also learns which texts have no translation in
// them (venue.TreeItem.Lacks) and which of the languages the caller may not
// translate into. The answer repeats the languages it covers. It covers none
// for an overlay, which holds no translations of its own.
//
// The ETag names the whole answer, so a producer that holds it reads nothing
// back.
//
// The answer has three hashes for each block of the stream, so it is compressed
// (writeSyncJSON).
func (s *Server) HandleSyncTree(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "content store not configured")
	}

	projectID := c.Param("id")
	stream := refParam(c)
	scope, languages, err := treeRequest(c)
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
		languages = nil
	}
	if len(languages) > 0 {
		said, err := diffEngine.MarkLacking(ctx, projectID, stream, tree, languages)
		if err != nil {
			return serverErr(c, err)
		}
		if !said {
			languages = nil
		}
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

	body := map[string]any{
		"ref":       currentRef,
		"root_hash": root,
		"items":     items,
	}
	if len(languages) > 0 {
		body["languages"] = languages
		refused := []string{}
		for _, language := range languages {
			if !allowsLanguage(c, platauth.PermTranslate, language) {
				refused = append(refused, language)
			}
		}
		if len(refused) > 0 {
			body["refused_languages"] = refused
		}
	}
	return writeSyncJSON(c, body)
}

// treeRequest reads the scope from the query string of a GET, and the scope and
// the languages from the JSON body of a POST.
func treeRequest(c *echo.Context) (venue.Scope, []string, error) {
	if c.Request().Method != http.MethodPost {
		return venue.Scope(c.QueryParams()["scope"]), nil, nil
	}
	var body struct {
		Scope     []string `json:"scope"`
		Languages []string `json:"languages"`
	}
	if err := json.NewDecoder(c.Request().Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("invalid tree request body: %w", err)
	}
	return venue.Scope(body.Scope), body.Languages, nil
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
