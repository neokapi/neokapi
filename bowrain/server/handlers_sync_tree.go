package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	coreobserve "github.com/neokapi/neokapi/core/observe"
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
	load := func(stream string) (tree venue.Tree, err error) {
		ctx, span := treeSpan(ctx, "load")
		defer func() {
			texts := 0
			for _, item := range tree {
				texts += len(item.Keys)
			}
			span.SetAttr("files", strconv.Itoa(len(tree)))
			span.SetAttr("texts", strconv.Itoa(texts))
			span.End(err)
		}()
		return diffEngine.LoadTree(ctx, projectID, stream, scope)
	}
	tree, err := load(stream)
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
		under, err := load(mainStream)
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
		stepCtx, span := treeSpan(ctx, "mark missing translations")
		said, err := diffEngine.MarkLacking(stepCtx, projectID, stream, tree, languages)
		span.SetAttr("languages", strconv.Itoa(len(languages)))
		span.End(err)
		if err != nil {
			return serverErr(c, err)
		}
		if !said {
			languages = nil
		}
	}
	stepCtx, span := treeSpan(ctx, "mark decided")
	err = diffEngine.MarkDecided(stepCtx, projectID, tree, streams...)
	span.End(err)
	if err != nil {
		return serverErr(c, err)
	}

	// The ref is best-effort in the same way the push's is: one that cannot be
	// computed costs the producer its compare-and-swap, never its content.
	stepCtx, span = treeSpan(ctx, "read ref")
	currentRef, refErr := bowsync.CurrentRef(stepCtx, s.streamRefSource(), projectID, stream)
	span.End(refErr)
	if refErr != nil {
		currentRef = ref.Ref{}
	}

	_, span = treeSpan(ctx, "fingerprint")
	root := bowsync.TreeRootHash(tree)
	tag := bowsync.TreeTag(tree)
	before, same := s.treesAsked.note(treeAsked(projectID, stream, c.QueryParam("overlay"), scope, languages), tag)
	span.SetAttr("asked_before", oneIf(before))
	span.SetAttr("unchanged", oneIf(same))
	span.End(nil)
	etag := `"` + tag + `"`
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

// treeSpan traces one step of reading a tree. A trace leaves the workspace, so a
// span holds the step and counts, and no text, name or id.
func treeSpan(ctx context.Context, step string) (context.Context, coreobserve.Span) {
	return coreobserve.Start(ctx, "sync.tree", "sync tree: "+step)
}

// treesAskedLimit bounds the kinds of request whose last tree is held. Past the
// limit all of them are dropped.
const treesAskedLimit = 1024

// treesAsked holds the tag of the last tree served for each kind of request, so
// that a span can count the requests for a tree that did not change since. The
// tags are held in memory alone, and a restart begins again.
type treesAsked struct {
	mu   sync.Mutex
	tags map[[sha256.Size]byte]string
}

// treeAsked is the kind of a request: everything but the caller that determines
// which tree is served.
func treeAsked(projectID, stream, overlay string, scope venue.Scope, languages []string) [sha256.Size]byte {
	kind, _ := json.Marshal([]any{projectID, stream, overlay, scope, languages})
	return sha256.Sum256(kind)
}

// note records the tag served for a kind of request, and reports whether one was
// served before and whether it was the same.
func (a *treesAsked) note(kind [sha256.Size]byte, tag string) (before, same bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	last, before := a.tags[kind]
	if a.tags == nil || !before && len(a.tags) >= treesAskedLimit {
		a.tags = map[[sha256.Size]byte]string{}
	}
	a.tags[kind] = tag
	return before, last == tag
}

// oneIf is a yes or no that a trace can add up.
func oneIf(yes bool) string {
	if yes {
		return "1"
	}
	return "0"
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
