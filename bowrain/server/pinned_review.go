package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/pinned"
)

// A review batch from a pinned collection is the review deck, or the
// pending-review queue, narrowed to the collection's blocks: the routes take
// `pinned=<collection id>` beside `collection` and `rule`, and the store
// narrows by content key. A pinned block is its content key; a pinned term is
// the blocks that use it, as the context graph's uses_term edges name them,
// at most pinnedTermBlocks per term. The other kinds of item name no blocks
// and are left out, and the scope says how many.

const (
	// pinnedTermBlocks bounds the blocks one pinned term expands to: one
	// page of the term's used_in shelf.
	pinnedTermBlocks = contextnav.MaxLimit
	// pinnedScopeBlocks bounds the content keys one batch holds.
	pinnedScopeBlocks = 1000
)

// pinnedReviewScope is the block set a pinned collection makes, with what a
// client shows about it.
type pinnedReviewScope struct {
	Collection string `json:"collection"`
	Name       string `json:"name"`
	// Blocks counts the content keys in the batch.
	Blocks int `json:"blocks"`
	// PinnedBlocks and Terms count the collection's block and term items;
	// Other counts the items that name no blocks.
	PinnedBlocks int `json:"pinned_blocks"`
	Terms        int `json:"terms"`
	Other        int `json:"other"`
	// TermCap is the most blocks one term expands to, and Capped says a term,
	// or the whole batch (BlockCap), used more blocks than the batch holds.
	TermCap  int      `json:"term_cap"`
	BlockCap int      `json:"block_cap"`
	Capped   bool     `json:"capped,omitempty"`
	Notes    []string `json:"notes"`

	keys []string
}

// pinnedScopeOf reads `pinned` from the request and resolves the collection
// it names to its block set. It returns nil when the request names none, and
// answers the request itself (reporting handled) when the collection cannot
// be read.
func (s *Server) pinnedScopeOf(c *echo.Context) (scope *pinnedReviewScope, handled bool, err error) {
	if !c.QueryParams().Has("pinned") {
		return nil, false, nil
	}
	return s.pinnedScopeByID(c, strings.TrimSpace(c.QueryParam("pinned")))
}

// pinnedScopeByID resolves the pinned collection cid to its block set, as
// pinnedScopeOf does.
func (s *Server) pinnedScopeByID(c *echo.Context, cid string) (scope *pinnedReviewScope, handled bool, err error) {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return nil, true, err
	}
	return s.pinnedScopeIn(c, projectParam(c), cid)
}

// pinnedScopeIn is pinnedScopeByID for a project the route does not name, once
// the caller is known to see it.
func (s *Server) pinnedScopeIn(c *echo.Context, projectID, cid string) (scope *pinnedReviewScope, handled bool, err error) {
	if cid == "" {
		return nil, true, c.JSON(http.StatusBadRequest, ErrorResponse{Error: "pinned names a pinned collection by id"})
	}
	r, err := s.openPinnedOf(c, projectID)
	if err != nil {
		return nil, true, pinnedError(c, err)
	}
	for _, col := range r.collections {
		if col.ID != cid {
			continue
		}
		scope, err := s.resolvePinnedScope(c, projectID, col.ID, col.Name, col.Items)
		if err != nil {
			return nil, true, navError(c, err)
		}
		return scope, false, nil
	}
	return nil, true, c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such pinned collection"})
}

// resolvePinnedScope expands a collection's items to content keys.
func (s *Server) resolvePinnedScope(c *echo.Context, projectID, id, name string, items []pinned.Item) (*pinnedReviewScope, error) {
	scope := &pinnedReviewScope{
		Collection: id, Name: name, TermCap: pinnedTermBlocks, BlockCap: pinnedScopeBlocks,
		Notes: []string{}, keys: []string{},
	}
	seen := map[string]bool{}
	add := func(key string) {
		if key == "" || seen[key] {
			return
		}
		if len(scope.keys) >= pinnedScopeBlocks {
			scope.Capped = true
			return
		}
		seen[key] = true
		scope.keys = append(scope.keys, key)
	}
	var concepts []string
	for _, it := range items {
		switch it.Ref.Kind {
		case contextnav.KindBlock:
			scope.PinnedBlocks++
			add(it.Ref.ID)
		case contextnav.KindConcept:
			scope.Terms++
			concepts = append(concepts, it.Ref.ID)
		default:
			scope.Other++
		}
	}
	if len(concepts) > 0 {
		src, err := s.navSourcesOf(c, projectID)
		if err != nil {
			return nil, err
		}
		capped := 0
		for _, concept := range concepts {
			ans, err := contextnav.Neighbours(c.Request().Context(), src, contextnav.NeighboursRequest{
				Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: concept}, Relation: "used_in", Limit: pinnedTermBlocks,
			})
			if err != nil {
				return nil, err
			}
			for _, sh := range ans.Shelves {
				if sh.Relation != "used_in" {
					continue
				}
				if sh.Total > len(sh.Items) {
					capped++
				}
				for _, item := range sh.Items {
					add(item.Ref.ID)
				}
			}
			for _, n := range ans.Notes {
				if !slices.Contains(scope.Notes, n) {
					scope.Notes = append(scope.Notes, n)
				}
			}
		}
		if capped > 0 {
			scope.Capped = true
			scope.Notes = append(scope.Notes, fmt.Sprintf(
				"%d of the pinned terms are used in more than %d blocks; the batch holds the first %d of each.",
				capped, pinnedTermBlocks, pinnedTermBlocks))
		}
	}
	if len(scope.keys) >= pinnedScopeBlocks && scope.Capped {
		scope.Notes = append(scope.Notes, fmt.Sprintf("The batch holds at most %d blocks.", pinnedScopeBlocks))
	}
	if scope.Other > 0 {
		scope.Notes = append(scope.Notes, fmt.Sprintf(
			"%d pinned items are not blocks or terms, so they add nothing to the batch.", scope.Other))
	}
	scope.Blocks = len(scope.keys)
	return scope, nil
}

// noBlocks stands for an empty block set in a query, which no content key
// matches: a store reads an empty ContentKeys as no narrowing at all.
const noBlocks = "pinned:none"

// contentKeys is the batch as a query's ContentKeys.
func (p *pinnedReviewScope) contentKeys() []string {
	if len(p.keys) == 0 {
		return []string{noBlocks}
	}
	return p.keys
}

// pinnedReviewLanguage is one language of a batch: its translations waiting
// for review among the batch's blocks.
type pinnedReviewLanguage struct {
	Locale string `json:"locale"`
	deckWaiting
}

// pinnedReviewResponse is what a batch from a pinned collection holds, per
// language the caller may review.
type pinnedReviewResponse struct {
	Scope     *pinnedReviewScope     `json:"scope"`
	Languages []pinnedReviewLanguage `json:"languages"`
}

// HandlePinnedReview answers GET /:ws/:id/context/pinned/:cid/review: the
// block set the collection makes and, in each language the caller may
// review, how many of its translations wait for review. A client opens the
// batch as the review deck with `pinned=<cid>` and the language. The route
// reads and writes nothing else.
func (s *Server) HandlePinnedReview(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	decks, ok := platstore.ReviewDeckStores(s.ContentStore)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "the review deck needs the PostgreSQL content store"})
	}
	scope, handled, err := s.pinnedScopeByID(c, c.Param("cid"))
	if handled || err != nil {
		return err
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil || proj == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: errNoProject.Error()})
	}
	perms := callerPermissions(c)
	langs := callerLanguages(c)
	locales := reviewLocalesOf(proj, perms, langs)
	out := pinnedReviewResponse{Scope: scope, Languages: []pinnedReviewLanguage{}}
	if len(scope.keys) == 0 || len(locales) == 0 {
		for _, l := range locales {
			out.Languages = append(out.Languages, pinnedReviewLanguage{Locale: l})
		}
		return c.JSON(http.StatusOK, out)
	}
	// The counts the deck itself answers with: the same scope, involvement
	// and hold, narrowed to the batch's blocks.
	stream := streamParamWithProject(c, proj)
	ds, pi, err := s.involvementScopeOf(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	q := platstore.ReviewDeckQuery{ProjectID: proj.ID, Stream: stream, Policy: deckPolicyKey(s.deckPolicy()), ContentKeys: scope.contentKeys()}
	ds.apply(&q)
	wsID, _ := c.Get("workspace_id").(string)
	held, err := s.translationsHeld(ctx, wsID, proj, pi)
	if err != nil {
		return serverErr(c, err)
	}
	split, err := countDeckSplitByLocale(ctx, decks, q, locales, pi)
	if err != nil {
		return serverErr(c, err)
	}
	for _, l := range locales {
		out.Languages = append(out.Languages, pinnedReviewLanguage{Locale: l, deckWaiting: split[l].waiting(held)})
	}
	return c.JSON(http.StatusOK, out)
}
