package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// registerConceptRoutes registers the concept half of the brand knowledge-graph
// REST API (AD-021) on the workspace content group. /:ws/concepts is the
// workspace terminology surface, which every consumer (web, desktop, MCP)
// uses. Reads gate on workspace membership (view_content). A write to the
// terms (create, ordinary edits, relations other than REPLACED_BY) is judged
// by admission, so a member who may not manage terms writes a suggestion.
// Observations, comments and markets gate on manage_terms. Governed
// transitions (banning or promoting a term, deleting a concept, REPLACED_BY
// relations) are refused on the direct path with a 409 and a change-set hint,
// since they travel through a reviewed change-set.
func (s *Server) registerConceptRoutes(g *echo.Group) {
	// Concept collection + single concept.
	g.GET("/concepts", s.HandleListConcepts)
	g.GET("/concepts/count", s.HandleGetConceptCount)
	g.GET("/concepts/status-counts", s.HandleGetConceptStatusCounts)
	g.GET("/concepts/locale-coverage", s.HandleGetConceptLocaleCoverage)
	g.POST("/concepts", s.HandleCreateConcept)

	// Import/export.
	g.POST("/concepts/import/csv", s.HandleImportConceptsCSV)
	g.GET("/concepts/imports", s.HandleListConceptImports)
	g.POST("/concepts/import/json", s.HandleImportConceptsJSON)
	g.GET("/concepts/export/json", s.HandleExportConceptsJSON)

	g.POST("/concepts/bulk-delete", s.HandleBulkDeleteConcepts)
	g.POST("/concepts/rebuild", s.HandleRebuildTerms)

	g.GET("/concepts/:cid", s.HandleGetConcept)
	g.PUT("/concepts/:cid", s.HandleUpdateConcept)
	g.DELETE("/concepts/:cid", s.HandleDeleteConcept)
	g.POST("/concepts/:cid/widen", s.HandleWidenConcept)

	// Concept story: the merged chronological timeline.
	g.GET("/concepts/:cid/story", s.HandleGetConceptStory)

	// Relations.
	g.GET("/concepts/:cid/relations", s.HandleListConceptRelations)
	g.POST("/concepts/:cid/relations", s.HandleAddConceptRelation)
	g.DELETE("/concepts/:cid/relations/:rid", s.HandleDeleteConceptRelation)

	// Where-used / blast radius for a single concept.
	g.GET("/concepts/:cid/blast-radius", s.HandleConceptBlastRadius)

	// Observations: external evidence attached to a concept.
	g.GET("/concepts/:cid/observations", s.HandleListObservations)
	g.POST("/concepts/:cid/observations", s.HandleAddObservation)
	g.DELETE("/concepts/:cid/observations/:oid", s.HandleDeleteObservation)

	// Comments: threaded discussion on a concept.
	g.GET("/concepts/:cid/comments", s.HandleListConceptComments)
	g.POST("/concepts/:cid/comments", s.HandleAddConceptComment)
	g.POST("/concepts/:cid/comments/:id/resolve", s.HandleResolveConceptComment)
	g.DELETE("/concepts/:cid/comments/:id", s.HandleDeleteConceptComment)

	// Markets: workspace-defined scopes for validity tags.
	g.GET("/markets", s.HandleListMarkets)
	g.POST("/markets", s.HandleCreateMarket)
	g.PUT("/markets/:mid", s.HandleUpdateMarket)
	g.DELETE("/markets/:mid", s.HandleDeleteMarket)
}

// ---------------------------------------------------------------------------
// Shared request/response DTOs (concept-graph-specific; concept and term DTOs
// are reused from editor.go: ConceptInfoResponse, TermInfoResponse,
// AddConceptRequest, UpdateConceptRequest, TermSearchResponse).
// ---------------------------------------------------------------------------

// AddConceptRelationRequest creates a relation from the path concept (the
// source) to TargetID. A REPLACED_BY relation is governed and refused on this
// direct path with a change-set hint.
type AddConceptRelationRequest struct {
	TargetID     string          `json:"target_id"`
	RelationType string          `json:"relation_type"`
	Note         string          `json:"note,omitempty"`
	Validity     *graph.Validity `json:"validity,omitempty"`
}

// AddObservationRequest attaches external evidence to a concept.
type AddObservationRequest struct {
	Kind   string `json:"kind"`
	Quote  string `json:"quote"`
	Source string `json:"source"`
	URL    string `json:"url,omitempty"`
	Locale string `json:"locale,omitempty"`
	Market string `json:"market,omitempty"`
	Note   string `json:"note,omitempty"`
}

// AddCommentRequest posts a comment on a concept (or, when ChangesetID is set,
// on a change-set thread anchored to the concept).
type AddCommentRequest struct {
	Body        string `json:"body"`
	ParentID    string `json:"parent_id,omitempty"`
	ChangesetID string `json:"changeset_id,omitempty"`
}

// ResolveCommentRequest toggles a comment's resolved flag (defaults to true).
type ResolveCommentRequest struct {
	Resolved *bool `json:"resolved,omitempty"`
}

// MarketRequest creates or updates a market. An update names the revision it
// was based on in BaseRevision.
type MarketRequest struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Locales      []string `json:"locales,omitempty"`
	BaseRevision string   `json:"base_revision,omitempty"`
}

// ConceptStoryEntry is one event on a concept's merged timeline. Kind discriminates
// the source (revision, observation, comment, changeset); Data carries the
// kind-specific record.
type ConceptStoryEntry struct {
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Actor   string    `json:"actor,omitempty"`
	Summary string    `json:"summary,omitempty"`
	Ref     string    `json:"ref,omitempty"`
	Data    any       `json:"data,omitempty"`
}

// ConceptStoryResponse is the merged chronological timeline of a concept.
type ConceptStoryResponse struct {
	ConceptID string              `json:"concept_id"`
	Entries   []ConceptStoryEntry `json:"entries"`
}

// ---------------------------------------------------------------------------
// Concept CRUD
// ---------------------------------------------------------------------------

// conceptSortUpdatedAt is the one value the concept list's sort param accepts:
// most recently updated first.
const conceptSortUpdatedAt = "updated_at"

// HandleListConcepts searches the workspace's concepts, narrowing the page by
// status, domain, market, locale, and source. The locale query param scopes the
// text search to a source locale; stream inheritance is honored when a non-main
// stream is given; sort=updated_at pages the workspace newest-changed first.
//
// ?project= narrows the search to the concepts that apply in that project:
// the ones of the whole workspace and the ones limited to it
// (termscope.StoreView). A client syncing one project's terms asks this way,
// so it never receives a term another project keeps.
//
// ?at= resolves the page at an instant: a term whose own validity window does
// not cover it drops out, and a concept left with no term in force drops with
// it. Without it the answer is the as-declared view: every term the workspace
// holds, window unapplied. That answers another question than what governs
// here now. ?market= narrows the same resolution to one validity tag.
func (s *Server) HandleListConcepts(c *echo.Context) error {
	if err := s.requireViewForProjectRead(c); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	query := c.QueryParam("q")
	locale := model.LocaleID(c.QueryParam("locale"))
	statusFilter := model.TermStatus(c.QueryParam("status"))
	domainFilter := c.QueryParam("domain")
	marketFilter := c.QueryParam("market")
	sourceFilter := termtypes.TermSource(c.QueryParam("source"))
	offset, _ := strconv.Atoi(c.QueryParam("offset"))
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	if limit <= 0 {
		limit = 50
	}
	sortBy := c.QueryParam("sort")
	if sortBy != "" && sortBy != conceptSortUpdatedAt {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("unknown sort %q (the concept list sorts by %q)", sortBy, conceptSortUpdatedAt),
		})
	}

	tb, err := s.wsStores.getProjectTerms(c.Request().Context(), ws, c.QueryParam("project"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	tb = termscope.VisibleStoreView(tb, s.viewableProjects(c))

	ctx := c.Request().Context()
	stream := c.QueryParam("stream")
	var concepts []termtypes.Concept
	var total int
	switch {
	case stream != "" && stream != "main" && s.ContentStore != nil:
		chain := buildStreamChain(ctx, s.ContentStore, c.QueryParam("project_id"), stream)
		concepts, total, err = tb.SearchForStream(ctx, query, locale, "", stream, chain[1:], offset, limit)
	case sortBy == conceptSortUpdatedAt:
		concepts, total, err = searchConceptsByRecency(ctx, tb, query, locale, offset, limit)
	default:
		concepts, total, err = tb.Search(ctx, query, locale, "", offset, limit)
	}
	if err != nil {
		return serverErr(c, err)
	}
	if sortBy == conceptSortUpdatedAt {
		sort.SliceStable(concepts, func(i, j int) bool {
			return concepts[i].UpdatedAt.After(concepts[j].UpdatedAt)
		})
	}

	// Post-filter the page by the graph-specific facets. These facets are derived
	// from a concept's terms (status, market, source) or its domain, which the
	// terms text search does not index, so they are applied to the page here.
	// total stays the terms store's match count over the whole database, an
	// upper bound once a facet narrows the page. The post-filtered page count
	// would collapse a workspace of hundreds to a single digit whenever a facet
	// is active.
	if statusFilter != "" || domainFilter != "" || marketFilter != "" || sourceFilter != "" {
		filtered := make([]termtypes.Concept, 0, len(concepts))
		for _, cp := range concepts {
			if conceptMatchesFacets(cp, statusFilter, domainFilter, marketFilter, sourceFilter) {
				filtered = append(filtered, cp)
			}
		}
		concepts = filtered
	}

	// The window is resolved last, over the page the facets left, because it is
	// not a facet: it decides which of a concept's terms are in force at the
	// point asked about rather than which concepts match a search.
	if raw := strings.TrimSpace(c.QueryParam("at")); raw != "" {
		at, atErr := validityScopeAt(raw, marketFilter)
		if atErr != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: atErr.Error()})
		}
		concepts = conceptsInForce(concepts, at)
	}

	infos := make([]ConceptInfoResponse, len(concepts))
	for i, cp := range concepts {
		infos[i] = editorConceptToInfo(cp)
	}
	// The project view filters what is read; the revisions are the
	// workspace store's, which every concept write goes through.
	wsTerms, err := s.wsStores.getTerms(c.Request().Context(), ws)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	if err := withConceptRevisions(c.Request().Context(), wsTerms, infos); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, TermSearchResponse{Concepts: infos, TotalCount: total})
}

// HandleGetConceptCount returns the workspace concept count.
func (s *Server) HandleGetConceptCount(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	count, err := tb.Count(c.Request().Context())
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]int{"count": count})
}

// ConceptStatusCountsResponse is the workspace vocabulary counted by term
// lifecycle status. Every known status is present, zero included, so a caller
// renders a stable set of bars.
type ConceptStatusCountsResponse struct {
	Total    int            `json:"total"`
	ByStatus map[string]int `json:"by_status"`
}

// LocaleCoverageResponse is per-locale concept coverage over the whole
// workspace, most complete locale first.
type LocaleCoverageResponse struct {
	Total   int                       `json:"total"`
	Locales []sqlterms.LocaleCoverage `json:"locales"`
}

// HandleGetConceptStatusCounts returns the workspace's concept total and the
// number of concepts carrying a term at each lifecycle status, from one grouped
// query rather than a list call per status.
func (s *Server) HandleGetConceptStatusCounts(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}

	ctx := c.Request().Context()
	var counts sqlterms.ConceptCounts
	if agg, ok := tb.(sqlterms.ConceptAggregates); ok {
		counts, err = agg.ConceptCounts(ctx)
	} else {
		var all []termtypes.Concept
		all, err = tb.Concepts(ctx)
		counts = sqlterms.CountsFromConcepts(all)
	}
	if err != nil {
		return serverErr(c, err)
	}

	byStatus := make(map[string]int, len(sqlterms.TermStatusOrder))
	for _, status := range sqlterms.TermStatusOrder {
		byStatus[string(status)] = counts.ByStatus[status]
	}
	return c.JSON(http.StatusOK, ConceptStatusCountsResponse{Total: counts.Total, ByStatus: byStatus})
}

// HandleGetConceptLocaleCoverage returns, per locale, how many of the
// workspace's concepts define a term in it, computed over every concept rather
// than a page of them.
func (s *Server) HandleGetConceptLocaleCoverage(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}

	ctx := c.Request().Context()
	var coverage []sqlterms.LocaleCoverage
	if agg, ok := tb.(sqlterms.ConceptAggregates); ok {
		coverage, err = agg.ConceptLocaleCoverage(ctx)
	} else {
		var all []termtypes.Concept
		all, err = tb.Concepts(ctx)
		coverage = sqlterms.CoverageFromConcepts(all)
	}
	if err != nil {
		return serverErr(c, err)
	}

	total := 0
	if len(coverage) > 0 {
		total = coverage[0].Total
	} else if total, err = tb.Count(ctx); err != nil {
		return serverErr(c, err)
	}
	if coverage == nil {
		coverage = []sqlterms.LocaleCoverage{}
	}
	return c.JSON(http.StatusOK, LocaleCoverageResponse{Total: total, Locales: coverage})
}

// searchConceptsByRecency pages concepts newest-updated first, in the database
// when the store can order there and over the requested page otherwise.
func searchConceptsByRecency(ctx context.Context, tb terms.Store, query string, locale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error) {
	if rs, ok := tb.(sqlterms.RecentSearcher); ok {
		return rs.SearchRecent(ctx, query, locale, "", offset, limit)
	}
	return tb.Search(ctx, query, locale, "", offset, limit)
}

// HandleCreateConcept creates a concept through ordinary curation. Creating a
// term that is already forbidden or preferred is a governed transition and is
// refused with a change-set hint.
func (s *Server) HandleCreateConcept(c *echo.Context) error {
	var req AddConceptRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	// The concept is judged where it lands: a concept limited to one project
	// by the principal's permission on that project, and any other by its
	// permission in the workspace.
	out, err := s.requireTermsWrite(c, req.ProjectID)
	if err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	termList := venue.EditedTerms(nil, req.Terms)
	if terms.GovernedCreate(termList) {
		return conceptGovernedConflict(c, "a concept whose term is created as forbidden or preferred")
	}
	if req.DoNotTranslate {
		return conceptGovernedConflict(c, "a concept created with its do-not-translate flag set")
	}

	tb, err := s.wsStores.getTerms(c.Request().Context(), ws)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concept := termtypes.Concept{
		ID:         id.New(),
		Domain:     req.Domain,
		Definition: req.Definition,
		Terms:      termList,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}
	// The PostgreSQL store keeps no project column, so the limit travels as
	// the property every reader honours.
	termscope.Limit(&concept, req.ProjectID)
	stream := streamParam(c)
	if stream == "main" {
		stream = ""
	}
	rev, err := tb.CreateConcept(c.Request().Context(), concept, stream)
	if err != nil {
		if resp, ok := termsWriteRefused(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}

	if !out.Suggested() {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptCreated, wsID, concept.ID, actor),
		})
	}
	return termsWritten(c, out, http.StatusCreated, conceptInfoAt(concept, rev))
}

// HandleGetConcept returns a single concept by ID.
func (s *Server) HandleGetConcept(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concept, rev, ok, err := tb.GetConceptAt(c.Request().Context(), c.Param("cid"))
	if err != nil {
		return serverErr(c, err)
	}
	if !ok || !termscope.VisibleTo(concept, s.viewableProjects(c)) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", c.Param("cid"))})
	}
	return c.JSON(http.StatusOK, conceptInfoAt(concept, rev))
}

// HandleUpdateConcept applies ordinary concept edits (definition, notes,
// non-status term metadata, adding admitted/approved/proposed/deprecated terms).
// A governed transition (setting a term forbidden or preferred, un-forbidding a
// term) is refused with a change-set hint; it travels through a change-set.
func (s *Server) HandleUpdateConcept(c *echo.Context) error {
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	var req UpdateConceptRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	tb, err := s.wsStores.getTerms(c.Request().Context(), ws)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}

	existing, ok, err := tb.GetConcept(c.Request().Context(), cid)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", cid)})
	}
	if !termscope.VisibleTo(existing, s.viewableProjects(c)) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", cid)})
	}
	out, err := s.requireConceptWrite(c, existing)
	if err != nil {
		return err
	}
	if req.BaseRevision == "" {
		return refuseUnversioned(c, "this concept")
	}

	newTerms := venue.EditedTerms(existing.Terms, req.Terms)
	if terms.GovernedUpdate(existing.Terms, newTerms) {
		return conceptGovernedConflict(c, "a term status transition to/from forbidden or preferred")
	}
	if req.DoNotTranslate != nil && *req.DoNotTranslate != existing.DoNotTranslate {
		return conceptGovernedConflict(c, "setting or clearing a concept's do-not-translate flag")
	}

	existing.Domain = req.Domain
	existing.Definition = req.Definition
	existing.Terms = newTerms
	existing.UpdatedAt = time.Now()

	// The edit was made on what the person read: the store writes it only
	// when the concept is still at that revision, in the statement that
	// writes. The governed-transition checks above read the stored concept,
	// and a concept that moved since is refused before it could matter.
	if _, err := tb.UpdateConcept(c.Request().Context(), existing, "", req.BaseRevision); err != nil {
		return refuseConceptWrite(c, err)
	}

	if !out.Suggested() {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptUpdated, wsID, cid, actor),
		})
	}
	return termsWritten(c, out, http.StatusNoContent, nil)
}

// HandleDeleteConcept refuses a direct concept deletion: a deletion is governed
// and must travel through a reviewed change-set. It returns a 409 with the hint.
func (s *Server) HandleDeleteConcept(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	return conceptGovernedConflict(c, "deleting a concept")
}

// ---------------------------------------------------------------------------
// Concept story
// ---------------------------------------------------------------------------

// HandleGetConceptStory assembles a concept's merged chronological timeline from
// the knowledge store (revisions, observations, comments) and the change-sets
// whose ops touch the concept. Entries are sorted oldest-first.
func (s *Server) HandleGetConceptStory(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}

	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	// An empty slice, never nil: `entries` is an array on the wire, and a concept
	// with no history yet must serialise as `[]`, which every client maps over
	// as an empty timeline. A nil slice encodes as `null` instead.
	entries := []ConceptStoryEntry{}

	revisions, err := s.KnowledgeStore.ListRevisions(ctx, wsID, cid)
	if err != nil {
		return serverErr(c, err)
	}
	for _, r := range revisions {
		entries = append(entries, ConceptStoryEntry{
			Kind:    "revision",
			At:      r.CreatedAt,
			Actor:   r.Actor,
			Summary: r.Summary,
			Ref:     strconv.FormatInt(r.Rev, 10),
			Data:    r,
		})
	}

	observations, err := s.KnowledgeStore.ListObservationsByConcept(ctx, wsID, cid)
	if err != nil {
		return serverErr(c, err)
	}
	for _, o := range observations {
		entries = append(entries, ConceptStoryEntry{
			Kind:    "observation",
			At:      o.CreatedAt,
			Actor:   o.CreatedBy,
			Summary: fmt.Sprintf("%s observation: %s", o.Kind, o.Quote),
			Ref:     o.ID,
			Data:    o,
		})
	}

	comments, err := s.KnowledgeStore.ListCommentsByConcept(ctx, wsID, cid)
	if err != nil {
		return serverErr(c, err)
	}
	for _, cm := range comments {
		entries = append(entries, ConceptStoryEntry{
			Kind:    "comment",
			At:      cm.CreatedAt,
			Actor:   cm.Author,
			Summary: cm.Body,
			Ref:     cm.ID,
			Data:    cm,
		})
	}

	// Change-sets whose ops touch this concept.
	changesets, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, "")
	if err != nil {
		return serverErr(c, err)
	}
	for _, cs := range changesets {
		ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
		if err != nil {
			return serverErr(c, err)
		}
		if !changeSetTouchesConcept(ops, cid) {
			continue
		}
		at := cs.UpdatedAt
		if at.IsZero() {
			at = cs.CreatedAt
		}
		entries = append(entries, ConceptStoryEntry{
			Kind:    "changeset",
			At:      at,
			Actor:   cs.CreatedBy,
			Summary: fmt.Sprintf("change-set %q (%s)", changeSetName(cs), cs.Status),
			Ref:     cs.ID,
			Data:    cs,
		})
	}

	sort.SliceStable(entries, func(i, j int) bool { return entries[i].At.Before(entries[j].At) })
	return c.JSON(http.StatusOK, ConceptStoryResponse{ConceptID: cid, Entries: entries})
}

// ---------------------------------------------------------------------------
// Relations
// ---------------------------------------------------------------------------

// HandleListConceptRelations returns the relations touching a concept (either
// direction), optionally scoped by as_of (RFC3339) and market.
func (s *Server) HandleListConceptRelations(c *echo.Context) error {
	if err := s.requireViewForProjectRead(c); err != nil {
		return err
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	rels, err := termscope.VisibleStoreView(tb, s.viewableProjects(c)).RelationsOf(c.Request().Context(), c.Param("cid"), scopeFromQuery(c))
	if err != nil {
		return serverErr(c, err)
	}
	if rels == nil {
		rels = []termtypes.ConceptRelation{}
	}
	return c.JSON(http.StatusOK, rels)
}

// HandleAddConceptRelation adds an ordinary relation from the path concept to a
// target. A REPLACED_BY relation is governed and refused with a change-set hint.
func (s *Server) HandleAddConceptRelation(c *echo.Context) error {
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	var req AddConceptRelationRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.TargetID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "target_id is required"})
	}
	if req.RelationType == graph.LabelReplacedBy {
		return conceptGovernedConflict(c, "a REPLACED_BY relation")
	}

	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	visible := s.viewableProjects(c)
	source, ok, err := tb.GetConcept(c.Request().Context(), cid)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok || !termscope.VisibleTo(source, visible) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", cid)})
	}
	target, ok, err := tb.GetConcept(c.Request().Context(), req.TargetID)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok || !termscope.VisibleTo(target, visible) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("target concept %q not found", req.TargetID)})
	}
	out, err := s.requireConceptWrite(c, source, target)
	if err != nil {
		return err
	}
	rel := termtypes.ConceptRelation{
		ID:           id.New(),
		SourceID:     cid,
		TargetID:     req.TargetID,
		RelationType: req.RelationType,
		Note:         req.Note,
		Validity:     req.Validity,
		CreatedAt:    time.Now(),
	}
	if err := tb.AddRelation(c.Request().Context(), rel); err != nil {
		if resp, ok := termsWriteRefused(c, err); ok {
			return resp
		}
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if !out.Suggested() {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptRelationAdded, wsID, cid, actor),
		})
	}
	return termsWritten(c, out, http.StatusCreated, rel)
}

// HandleDeleteConceptRelation removes a relation by ID (an ordinary edit).
func (s *Server) HandleDeleteConceptRelation(c *echo.Context) error {
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	// The relation is removed through a concept it joins, and changes both.
	ends, found, err := relationEnds(c.Request().Context(), tb, cid, c.Param("rid"))
	if err != nil {
		return serverErr(c, err)
	}
	visible := s.viewableProjects(c)
	if !found || slices.ContainsFunc(ends, func(cp termtypes.Concept) bool { return !termscope.VisibleTo(cp, visible) }) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q has no relation %q", cid, c.Param("rid"))})
	}
	out, err := s.requireConceptRemoval(c, ends...)
	if err != nil {
		return err
	}
	if err := tb.DeleteRelation(c.Request().Context(), c.Param("rid")); err != nil {
		if resp, ok := termsWriteRefused(c, err); ok {
			return resp
		}
		return notFoundOr(c, err, "relation")
	}

	if !out.Suggested() {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptRelationRemoved, wsID, cid, actor),
		})
	}
	return termsWritten(c, out, http.StatusNoContent, nil)
}

// relationEnds reads the concepts a relation of concept cid joins. found is
// false when cid holds no relation rid.
func relationEnds(ctx context.Context, tb terms.Store, cid, rid string) ([]termtypes.Concept, bool, error) {
	rels, err := tb.RelationsOf(ctx, cid, nil)
	if err != nil {
		return nil, false, err
	}
	i := slices.IndexFunc(rels, func(r termtypes.ConceptRelation) bool { return r.ID == rid })
	if i < 0 {
		return nil, false, nil
	}
	var ends []termtypes.Concept
	for _, id := range []string{rels[i].SourceID, rels[i].TargetID} {
		cp, ok, err := tb.GetConcept(ctx, id)
		if err != nil {
			return nil, false, err
		}
		if ok {
			ends = append(ends, cp)
		}
	}
	return ends, true, nil
}

// ---------------------------------------------------------------------------
// Blast radius (where used)
// ---------------------------------------------------------------------------

// HandleConceptBlastRadius reports where a concept's terms occur across the
// workspace's stored content (engine.ConceptUsage): the consequences a steward
// sees before proposing a change.
//
// By default the walk evaluates each block in its source locale (the canonical
// compliant text). Passing ?locales=fr,de evaluates the translations instead, so
// the mark-term UI can preview the RV-E re-check honestly as "re-checks N
// translations across M locales" before a term is marked forbidden.
func (s *Server) HandleConceptBlastRadius(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	opts := knowledge.EvalOptions{Visible: s.viewableProjects(c)}
	if raw := c.QueryParam("locales"); raw != "" {
		for part := range strings.SplitSeq(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				opts.Locales = append(opts.Locales, model.LocaleID(p))
			}
		}
	}
	wsID, _ := c.Get("workspace_id").(string)
	usage, err := engine.ConceptUsage(c.Request().Context(), wsID, c.Param("cid"), opts)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, usage)
}

// ---------------------------------------------------------------------------
// Observations
// ---------------------------------------------------------------------------

// HandleListObservations returns a concept's observations, newest first.
func (s *Server) HandleListObservations(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	obs, err := s.KnowledgeStore.ListObservationsByConcept(c.Request().Context(), wsID, c.Param("cid"))
	if err != nil {
		return serverErr(c, err)
	}
	if obs == nil {
		obs = []*knowledge.Observation{}
	}
	return c.JSON(http.StatusOK, obs)
}

// HandleAddObservation attaches external evidence to a concept.
func (s *Server) HandleAddObservation(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}

	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	var req AddObservationRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	kind := knowledge.ObservationKind(req.Kind)
	if !kind.IsValid() {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("unknown observation kind %q", req.Kind)})
	}
	if strings.TrimSpace(req.Quote) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "quote is required"})
	}

	obs := &knowledge.Observation{
		WorkspaceID: wsID,
		ConceptID:   cid,
		Kind:        kind,
		Quote:       req.Quote,
		Source:      req.Source,
		URL:         req.URL,
		Locale:      model.LocaleID(req.Locale),
		Market:      req.Market,
		Note:        req.Note,
		CreatedBy:   actor,
	}
	if err := s.KnowledgeStore.AddObservation(c.Request().Context(), obs); err != nil {
		return serverErr(c, err)
	}

	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		conceptEvent(knowledge.EventObservationAdded, wsID, cid, actor),
	})
	return c.JSON(http.StatusCreated, obs)
}

// HandleDeleteObservation removes an observation by ID.
func (s *Server) HandleDeleteObservation(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.KnowledgeStore.DeleteObservation(c.Request().Context(), wsID, c.Param("cid"), c.Param("oid")); err != nil {
		return notFoundOr(c, err, "observation")
	}
	return c.NoContent(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Comments
// ---------------------------------------------------------------------------

// HandleListConceptComments returns a concept's comments in thread order.
func (s *Server) HandleListConceptComments(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	comments, err := s.KnowledgeStore.ListCommentsByConcept(c.Request().Context(), wsID, c.Param("cid"))
	if err != nil {
		return serverErr(c, err)
	}
	if comments == nil {
		comments = []*knowledge.Comment{}
	}
	return c.JSON(http.StatusOK, comments)
}

// HandleAddConceptComment posts a comment on a concept thread.
func (s *Server) HandleAddConceptComment(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}

	cid := c.Param("cid")
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)

	var req AddCommentRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if strings.TrimSpace(req.Body) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "body is required"})
	}

	comment := &knowledge.Comment{
		WorkspaceID: wsID,
		ConceptID:   cid,
		ParentID:    req.ParentID,
		ChangesetID: req.ChangesetID,
		Body:        req.Body,
		Author:      actor,
	}
	if err := s.KnowledgeStore.AddComment(c.Request().Context(), comment); err != nil {
		return serverErr(c, err)
	}

	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		conceptEvent(knowledge.EventConceptCommentAdded, wsID, cid, actor),
	})
	return c.JSON(http.StatusCreated, comment)
}

// HandleResolveConceptComment toggles a comment's resolved flag (default true).
func (s *Server) HandleResolveConceptComment(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	resolved := true
	var req ResolveCommentRequest
	if err := c.Bind(&req); err == nil && req.Resolved != nil {
		resolved = *req.Resolved
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.KnowledgeStore.ResolveComment(c.Request().Context(), wsID, c.Param("cid"), c.Param("id"), resolved); err != nil {
		return notFoundOr(c, err, "comment")
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleDeleteConceptComment removes a comment by ID.
func (s *Server) HandleDeleteConceptComment(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if err := s.requireVisibleConcept(c); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.KnowledgeStore.DeleteComment(c.Request().Context(), wsID, c.Param("cid"), c.Param("id")); err != nil {
		return notFoundOr(c, err, "comment")
	}
	return c.NoContent(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Markets
// ---------------------------------------------------------------------------

// HandleListMarkets returns the workspace's markets, ordered by name.
func (s *Server) HandleListMarkets(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	markets, err := s.KnowledgeStore.ListMarkets(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if markets == nil {
		markets = []*knowledge.Market{}
	}
	return c.JSON(http.StatusOK, markets)
}

// HandleCreateMarket creates a market.
func (s *Server) HandleCreateMarket(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}

	wsID, _ := c.Get("workspace_id").(string)
	var req MarketRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if strings.TrimSpace(req.Name) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}

	market := &knowledge.Market{
		WorkspaceID: wsID,
		Name:        req.Name,
		Description: req.Description,
		Locales:     localeIDs(req.Locales),
	}
	if err := s.KnowledgeStore.CreateMarket(c.Request().Context(), market); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, market)
}

// HandleUpdateMarket updates a market's name, description, and locales.
func (s *Server) HandleUpdateMarket(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}

	wsID, _ := c.Get("workspace_id").(string)
	mid := c.Param("mid")
	ctx := c.Request().Context()

	var req MarketRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.BaseRevision == "" {
		return refuseUnversioned(c, "markets")
	}

	existing, err := s.KnowledgeStore.GetMarket(ctx, wsID, mid)
	if errors.Is(err, knowledge.ErrMarketNotFound) {
		return refuseGone(c, "market")
	}
	if err != nil {
		return serverErr(c, err)
	}
	if strings.TrimSpace(req.Name) != "" {
		existing.Name = req.Name
	}
	existing.Description = req.Description
	if req.Locales != nil {
		existing.Locales = localeIDs(req.Locales)
	}
	switch err := s.KnowledgeStore.UpdateMarket(ctx, existing, req.BaseRevision); {
	case errors.Is(err, knowledge.ErrMarketNotFound):
		return refuseGone(c, "market")
	case errors.Is(err, storage.ErrStale):
		current, gerr := s.KnowledgeStore.GetMarket(ctx, wsID, mid)
		if errors.Is(gerr, knowledge.ErrMarketNotFound) {
			return refuseGone(c, "market")
		}
		if gerr != nil {
			return serverErr(c, gerr)
		}
		return refuseChanged(c, "market_changed", "market", current)
	case err != nil:
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, existing)
}

// HandleDeleteMarket removes a market by ID.
func (s *Server) HandleDeleteMarket(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()
	mid := c.Param("mid")
	base := c.QueryParam("base_revision")
	if base == "" {
		return refuseUnversioned(c, "markets")
	}
	switch err := s.KnowledgeStore.DeleteMarketAt(ctx, wsID, mid, base); {
	case errors.Is(err, knowledge.ErrMarketNotFound):
		return refuseGone(c, "market")
	case errors.Is(err, storage.ErrStale):
		current, gerr := s.KnowledgeStore.GetMarket(ctx, wsID, mid)
		if gerr != nil {
			return refuseGone(c, "market")
		}
		return refuseChanged(c, "market_changed", "market", current)
	case err != nil:
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Import / export
// ---------------------------------------------------------------------------

// HandleImportConceptsCSV imports concepts from CSV.
func (s *Server) HandleImportConceptsCSV(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	var req ImportCSVRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	rows, err := terms.ParseCSV(strings.NewReader(req.CSVContent), terms.CSVImportOptions{
		HasHeader:    req.HasHeader,
		SourceLocale: model.LocaleID(req.SourceLocale),
		TargetLocale: model.LocaleID(req.TargetLocale),
		Domain:       req.Domain,
	})
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	return s.importConcepts(c, tb, rows, req.Source, req.UpdateOf)
}

// importConceptsResponse is what an import did: Imported counts the concepts
// it wrote, and each conflict is a row it left unapplied, with the reason
// and the remedy.
type importConceptsResponse struct {
	Imported int `json:"imported"`
	sqlterms.ImportReport
	// Import is the id of the import the rows were written as, which a later
	// import names to update them.
	Import string `json:"import"`
}

// importConcepts writes the rows of a terms file (sqlterms.ImportRows) and
// answers with what it did. Conflicts do not fail the import: the rows
// around them are applied.
//
// Each import gets an id the server mints, recorded on every concept it
// writes. An import changes concepts an earlier one wrote only when the
// person names that import in updateOf (HandleListConceptImports lists
// them); the file name is shown beside the import and decides nothing.
func (s *Server) importConcepts(c *echo.Context, tb sqlterms.Store, rows []terms.ImportRow, fileName, updateOf string) error {
	ctx := c.Request().Context()
	if fileName == "" && len(rows) > 0 {
		fileName = rows[0].Document
	}
	by, now := authorIdentity(c), sessionNow().UTC()
	src := sqlterms.ImportSource{ID: updateOf}
	if updateOf != "" {
		// The record keeps who created the import; this run is its update.
		if _, err := tb.TouchImport(ctx, updateOf, fileName, by, now); errors.Is(err, sqlterms.ErrImportNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "update_of names no import of this workspace"})
		} else if err != nil {
			return serverErr(c, err)
		}
	} else {
		// Recorded before any row is written, so an import that writes
		// nothing is still listed.
		src.ID = "import-" + id.New()
		if err := tb.CreateImport(ctx, sqlterms.ImportRecord{ID: src.ID, Name: fileName, CreatedBy: by, CreatedAt: now}); err != nil {
			return serverErr(c, err)
		}
	}
	report, err := sqlterms.ImportRows(ctx, tb, rows, src)
	if err != nil {
		return serverErr(c, err)
	}
	if report.Imported() > 0 {
		wsID, _ := c.Get("workspace_id").(string)
		wsSlug := c.Param("ws")
		s.goContained(context.WithoutCancel(ctx), "workspace reach recount", func(ctx context.Context) {
			s.recountWorkspaceReach(ctx, wsID, wsSlug)
		})
	}
	return c.JSON(http.StatusOK, importConceptsResponse{Imported: report.Imported(), ImportReport: report, Import: src.ID})
}

// conceptImportsListed is how many imports HandleListConceptImports lists,
// the latest updated first.
const conceptImportsListed = 100

// HandleListConceptImports lists the workspace's latest imports from their
// records, with the file name, who created each and who last updated it,
// and when, so a person can name one as the import a new file updates.
func (s *Server) HandleListConceptImports(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	imports, err := tb.Imports(c.Request().Context(), conceptImportsListed)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, imports)
}

// HandleImportConceptsJSON imports concepts from JSON.
func (s *Server) HandleImportConceptsJSON(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	var req ImportJSONRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	rows, err := terms.ParseJSON(strings.NewReader(req.JSONContent))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	return s.importConcepts(c, tb, rows, req.Source, req.UpdateOf)
}

// HandleExportConceptsJSON exports the workspace concepts as JSON.
func (s *Server) HandleExportConceptsJSON(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	store, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	// The file holds the concepts the caller sees (VisibleStoreView), and the
	// revisions of those alone.
	tb := termscope.VisibleStoreView(store, s.viewableProjects(c))
	// The file carries the revision each concept had, so importing it back
	// applies each concept as an edit at that revision (sqlterms.ImportRows)
	// and reports one that changed since. The revisions are read before the
	// content: a write landing between the two leaves a revision older than
	// the content exported, which the import then refuses, so no revision
	// ever vouches for content the file does not hold.
	ctx := c.Request().Context()
	all, err := tb.Concepts(ctx)
	if err != nil {
		return serverErr(c, err)
	}
	ids := make([]string, len(all))
	for i, cp := range all {
		ids[i] = cp.ID
	}
	revs, err := store.ConceptRevisions(ctx, ids)
	if err != nil {
		return serverErr(c, err)
	}
	var buf strings.Builder
	if err := terms.ExportJSON(ctx, tb, &buf, c.QueryParam("name")); err != nil {
		return serverErr(c, err)
	}
	var doc terms.JSONStore
	if err := json.Unmarshal([]byte(buf.String()), &doc); err != nil {
		return serverErr(c, err)
	}
	doc.Revisions = revs
	return c.JSON(http.StatusOK, doc)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// requireVisibleConcept answers 404 when the concept the path names does not
// exist, and the same when it is limited to projects of which the caller may
// view none (termscope.VisibleTo). A concept the store no longer holds exists
// by its history: its scope is the one the newest revision records
// (knowledge.ConceptRevision.Scope), and one whose history records none counts
// as one of the whole workspace. After writing a response it returns a non-nil
// error, so the handler stops.
func (s *Server) requireVisibleConcept(c *echo.Context) error {
	if s.wsStores == nil {
		return nil
	}
	ctx := c.Request().Context()
	cid := c.Param("cid")
	tb, err := s.wsStores.getTerms(ctx, c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concept, ok, err := tb.GetConcept(ctx, cid)
	if err != nil {
		return serverErr(c, err)
	}
	var projects []string
	if ok {
		projects = termscope.Projects(concept)
	} else if s.KnowledgeStore != nil {
		wsID, _ := c.Get("workspace_id").(string)
		revs, err := s.KnowledgeStore.ListRevisions(ctx, wsID, cid)
		if err != nil {
			return serverErr(c, err)
		}
		ok = len(revs) > 0
		for _, rev := range slices.Backward(revs) {
			if ps, known := rev.Scope(); known {
				projects = ps
				break
			}
		}
	}
	if !ok || len(projects) > 0 && !slices.ContainsFunc(projects, s.viewableProjects(c)) {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", cid)})
		return errAnswered
	}
	return nil
}

// conceptGovernedConflict refuses a governed edit on the direct path with a 409
// and a hint to route it through a change-set.
func conceptGovernedConflict(c *echo.Context, detail string) error {
	return c.JSON(http.StatusConflict, map[string]any{
		"error":  "governed change requires a change-set",
		"detail": detail,
		"hint":   "open a change-set (POST /:ws/changesets), add the governed op, and submit it for review",
	})
}

// conceptMatchesFacets reports whether a concept passes the optional list facets
// (status, domain, market, source). Empty facets always pass.
func conceptMatchesFacets(cp termtypes.Concept, status model.TermStatus, domain, market string, source termtypes.TermSource) bool {
	if domain != "" && cp.Domain != domain {
		return false
	}
	if source != "" && conceptSource(cp) != source {
		return false
	}
	if status != "" && !conceptHasStatus(cp, status) {
		return false
	}
	if market != "" && !conceptHasMarket(cp, market) {
		return false
	}
	return true
}

// conceptsInForce keeps the terms whose own window covers the point, and drops
// the concepts left with none.
//
// It is the workspace's spelling of what a project resolves locally. A term is
// bound at a coordinate, not at a workspace, so a list has to apply the window
// to say whether a word is discouraged here.
func conceptsInForce(in []termtypes.Concept, at graph.Scope) []termtypes.Concept {
	out := make([]termtypes.Concept, 0, len(in))
	for _, cp := range in {
		kept := make([]termtypes.Term, 0, len(cp.Terms))
		for _, t := range cp.Terms {
			if t.Validity.Matches(at) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			continue
		}
		cp.Terms = kept
		out = append(out, cp)
	}
	return out
}

// conceptHasStatus reports whether any of a concept's terms carries the status.
func conceptHasStatus(cp termtypes.Concept, status model.TermStatus) bool {
	for _, t := range cp.Terms {
		if t.Status == status {
			return true
		}
	}
	return false
}

// conceptHasMarket reports whether any of a concept's terms is validity-scoped to
// the named market.
func conceptHasMarket(cp termtypes.Concept, market string) bool {
	for _, t := range cp.Terms {
		if t.Validity != nil && t.Validity.Tags[validityMarketTag] == market {
			return true
		}
	}
	return false
}

// conceptSource returns a concept's source, defaulting an unset source to
// terminology (matching the terms store's own default).
func conceptSource(cp termtypes.Concept) termtypes.TermSource {
	if cp.Source == "" {
		return termtypes.TermSourceTerminology
	}
	return cp.Source
}

// scopeFromQuery builds a validity scope from as_of (RFC3339) and market query
// params, or returns nil when neither is set.
func scopeFromQuery(c *echo.Context) *graph.Scope {
	asOf := c.QueryParam("as_of")
	market := c.QueryParam("market")
	if asOf == "" && market == "" {
		return nil
	}
	sc := &graph.Scope{At: time.Now().UTC()}
	if asOf != "" {
		if t, err := time.Parse(time.RFC3339, asOf); err == nil {
			sc.At = t
		}
	}
	if market != "" {
		sc.Tags = map[string]string{"market": market}
	}
	return sc
}

// changeSetTouchesConcept reports whether any op in a change-set references the
// concept (by concept_id for concept/term ops, or by relation endpoint for
// relation.add ops).
func changeSetTouchesConcept(ops []*knowledge.ChangeSetOp, cid string) bool {
	var probe struct {
		ConceptID string `json:"concept_id"`
		Relation  struct {
			SourceID string `json:"source_id"`
			TargetID string `json:"target_id"`
		} `json:"relation"`
	}
	for _, op := range ops {
		if op == nil || len(op.Payload) == 0 {
			continue
		}
		probe.ConceptID = ""
		probe.Relation.SourceID = ""
		probe.Relation.TargetID = ""
		if json.Unmarshal(op.Payload, &probe) != nil {
			continue
		}
		if probe.ConceptID == cid || probe.Relation.SourceID == cid || probe.Relation.TargetID == cid {
			return true
		}
	}
	return false
}

// changeSetName returns a change-set's display name, falling back to its ID.
func changeSetName(cs *knowledge.ChangeSet) string {
	if cs.Name != "" {
		return cs.Name
	}
	return cs.ID
}

// localeIDs converts a slice of locale strings to model.LocaleID.
func localeIDs(locales []string) []model.LocaleID {
	out := make([]model.LocaleID, len(locales))
	for i, l := range locales {
		out[i] = model.LocaleID(l)
	}
	return out
}
