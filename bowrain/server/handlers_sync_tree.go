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
	"github.com/neokapi/neokapi/bowrain/core/store"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
)

// HandleSyncTree answers with the stream's content reduced to hashes, and with
// the stream's present ref. A push compares its scan with the tree, so one
// request finds which blocks are missing, and compares the decisions of the ref
// with its own. The commit asserts another ref, the one the checkout observed
// last.
//
// GET /sync/:ref/tree[?scope=<pattern>&scope=<pattern>]
// POST /sync/:ref/tree {"scope": ["<pattern>", ...], "languages": ["<language>", ...], "have": "<tag>"}
//
// The POST form has the scope in the body, because the scope of a large project
// passes the 8 KB URL limit of the CDN in front of the server.
//
// A push that names languages also learns which texts have no translation in
// them (venue.TreeItem.Lacks) and which of the languages the caller may not
// translate into. The answer repeats the languages it covers. It covers none
// for an overlay, which holds no translations of its own.
//
// The answer has a tag (treeTag). A client that kept the answer sends the tag as
// "have" with the same request the next time. When the tree is still the same,
// the answer is {"unchanged": true, "tag": "<tag>", "ref": {...}} without items,
// and most often the server has read no text for it. The client keeps the tag of
// that answer, which can be another one. The ref is always the present one.
//
// The ETag covers the tree alone. A GET with If-None-Match reads the tree.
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
	ask, err := treeRequest(c)
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	got, err := s.readTree(ctx, ask)
	if unread, ok := errors.AsType[*streamUnreadError](err); ok {
		return streamUnavailable(c, unread.err)
	}
	if err != nil {
		return serverErr(c, err)
	}

	// The ref is best-effort in the same way the push's is: one that cannot be
	// computed costs the producer its compare-and-swap, never its content.
	stepCtx, span := treeSpan(ctx, "read ref")
	currentRef, refErr := bowsync.CurrentRef(stepCtx, s.streamRefSource(), ask.projectID, ask.stream)
	span.End(refErr)
	if refErr != nil {
		currentRef = ref.Ref{}
	}
	unchanged := func(tag treeTag) error {
		return writeSyncJSON(c, map[string]any{"unchanged": true, "tag": tag.String(), "ref": currentRef})
	}
	if got.unchanged {
		return unchanged(ask.have)
	}

	_, span = treeSpan(ctx, "fingerprint")
	root := bowsync.TreeRootHash(got.tree)
	tag := bowsync.TreeTag(got.tree)
	answer := treeDigest(ask.key(), tag, got.languages)
	present := treeTag{state: treeDigest(got.state, answer), answer: answer}
	kept := got.state != "" && answer == ask.have.answer
	before, same := s.treesAsked.note(treeAsked(ask.projectID, ask.stream, ask.overlay, ask.scope, got.languages), tag)
	span.SetAttr("asked_before", oneIf(before))
	span.SetAttr("unchanged", oneIf(same))
	span.SetAttr("kept", oneIf(kept))
	span.End(nil)
	if kept {
		return unchanged(present)
	}
	etag := `"` + tag + `"`
	if match := c.Request().Header.Get("If-None-Match"); match != "" && etagMatches(match, etag) {
		c.Response().Header().Set("ETag", etag)
		return c.NoContent(http.StatusNotModified)
	}
	c.Response().Header().Set("ETag", etag)

	// A list rather than a map, in path order, so the body is byte-identical
	// for identical content and the ETag means what it claims.
	paths := bowsync.SortedPaths(got.tree)
	items := make([]venue.TreeItem, 0, len(paths))
	for _, p := range paths {
		items = append(items, got.tree[p])
	}

	body := map[string]any{
		"ref":       currentRef,
		"root_hash": root,
		"items":     items,
	}
	if got.state != "" {
		body["tag"] = present.String()
	}
	if len(got.languages) > 0 {
		body["languages"] = got.languages
		if len(ask.refused) > 0 {
			body["refused_languages"] = ask.refused
		}
	}
	return writeSyncJSON(c, body)
}

// treeAsk is one request for a tree.
type treeAsk struct {
	projectID, stream, overlay string
	scope                      venue.Scope
	languages                  []string
	// refused are the languages the caller may not translate into.
	refused []string
	// have is the tag of the tree the client has, or empty.
	have treeTag
}

// key is all of a request that determines its tree, beside the content. A GET
// without a scope and a POST with an empty one are the same request.
func (a treeAsk) key() []any {
	list := func(l []string) []string { return append([]string{}, l...) }
	return []any{treeForm, a.projectID, a.stream, a.overlay, list(a.scope), list(a.languages), list(a.refused)}
}

// servedTree is what a request gets.
type servedTree struct {
	tree venue.Tree
	// languages are the ones the tree names the missing translations of.
	languages []string
	// state is a digest of the state the tree was read from, or empty where the
	// store has no name for it. The client then gets no tag.
	state string
	// unchanged reports that the client has the tree of this state, so it was
	// not read.
	unchanged bool
}

// streamUnreadError is a stream that could not be read, for another try.
type streamUnreadError struct{ err error }

func (e *streamUnreadError) Error() string { return e.err.Error() }
func (e *streamUnreadError) Unwrap() error { return e.err }

// treeReads are the reads of a tree every content store has. Its verdicts and
// its missing translations are optional.
type treeReads interface {
	bowsync.TreeReads
	GetStream(ctx context.Context, projectID, name string) (*store.Stream, error)
}

// readTree reads the tree a request asks for, all of it from one state of the
// database, and nothing but the state when the client has its tree.
func (s *Server) readTree(ctx context.Context, ask treeAsk) (servedTree, error) {
	snapshots, ok := store.Capability[store.StreamTreeStore](s.ContentStore)
	if !ok {
		return treeOf(ctx, s.ContentStore, nil, ask)
	}
	var got servedTree
	err := snapshots.ReadStreamTree(ctx, func(at store.StreamTreeReads) (err error) {
		got, err = treeOf(ctx, at, at.StreamTreeState, ask)
		return err
	})
	return got, err
}

// treeOf makes the tree a request asks for from reads. stateOf names the state
// of a stream (store.StreamTreeReads.StreamTreeState), and is nil for a store
// that cannot.
func treeOf(ctx context.Context, reads treeReads, stateOf func(ctx context.Context, projectID, stream string, translations bool) (string, error), ask treeAsk) (servedTree, error) {
	// An overlay holds only what differs from main, and reads as main beneath
	// it, less the files its change removes: a preview then sends only what
	// main lacks. Before its first preview an overlay has no row, and a
	// producer about to preview into it asks for the overlay reading
	// (?overlay=1), which is main's tree. A tree without what lies beneath the
	// overlay would have the producer send all of it, so a stream that cannot
	// be read answers for another try.
	st, err := reads.GetStream(ctx, ask.projectID, ask.stream)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return servedTree{}, &streamUnreadError{err}
	}
	if err != nil {
		st = nil
	}
	unborn := st == nil && ask.stream != mainStream && ask.overlay == "1"
	overlay := (st != nil && st.IsOverlay()) || unborn
	streams, languages := []string{ask.stream}, ask.languages
	if overlay {
		streams, languages = []string{mainStream, ask.stream}, nil
	}

	var got servedTree
	if stateOf != nil {
		stepCtx, span := treeSpan(ctx, "read state")
		states := []any{ask.key()}
		for _, stream := range streams {
			state, err := stateOf(stepCtx, ask.projectID, stream, len(languages) > 0)
			if err != nil {
				span.End(err)
				return servedTree{}, err
			}
			states = append(states, state)
		}
		got.state = treeDigest(states...)
		got.unchanged = treeDigest(got.state, ask.have.answer) == ask.have.state
		span.SetAttr("had_tag", oneIf(ask.have != treeTag{}))
		span.SetAttr("unchanged", oneIf(got.unchanged))
		span.End(nil)
		if got.unchanged {
			return got, nil
		}
	}

	trees := bowsync.NewTreeReader(reads)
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
		return trees.LoadTree(ctx, ask.projectID, stream, ask.scope)
	}
	if got.tree, err = load(ask.stream); err != nil {
		return servedTree{}, err
	}
	if overlay {
		under, err := load(mainStream)
		if err != nil {
			return servedTree{}, err
		}
		for _, path := range st.OverlayRemoved() {
			delete(under, path)
		}
		maps.Copy(under, got.tree)
		got.tree = under
	}
	if len(languages) > 0 {
		stepCtx, span := treeSpan(ctx, "mark missing translations")
		said, err := trees.MarkLacking(stepCtx, ask.projectID, ask.stream, got.tree, languages)
		span.SetAttr("languages", strconv.Itoa(len(languages)))
		span.End(err)
		if err != nil {
			return servedTree{}, err
		}
		if said {
			got.languages = languages
		}
	}
	stepCtx, span := treeSpan(ctx, "mark decided")
	err = trees.MarkDecided(stepCtx, ask.projectID, got.tree, streams...)
	span.End(err)
	if err != nil {
		return servedTree{}, err
	}
	return got, nil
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

// treeRequest reads the scope from the query string of a GET, and the scope, the
// languages and the tag of the tree the client has from the JSON body of a POST.
func treeRequest(c *echo.Context) (treeAsk, error) {
	ask := treeAsk{projectID: c.Param("id"), stream: refParam(c), overlay: c.QueryParam("overlay")}
	if c.Request().Method != http.MethodPost {
		ask.scope = venue.Scope(c.QueryParams()["scope"])
		return ask, nil
	}
	var body struct {
		Scope     []string `json:"scope"`
		Languages []string `json:"languages"`
		Have      string   `json:"have"`
	}
	if err := json.NewDecoder(c.Request().Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return treeAsk{}, fmt.Errorf("invalid tree request body: %w", err)
	}
	ask.scope, ask.languages, ask.have = venue.Scope(body.Scope), body.Languages, parseTreeTag(body.Have)
	for _, language := range ask.languages {
		if !allowsLanguage(c, platauth.PermTranslate, language) {
			ask.refused = append(ask.refused, language)
		}
	}
	return ask, nil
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
