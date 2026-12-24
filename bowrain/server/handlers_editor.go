package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// HandleGetEditorProject returns an editor project. The default response is the
// full detail view, with every item embedded.
//
// `?view=summary` returns the same shape with an empty items[], the project's
// metadata, collections, streams and aggregates. Embedding the items costs a
// block read per item, so a surface that only needs the project's name,
// locales, streams or collections asks for the summary; the item list itself is
// served, paged and sorted, by the dashboard endpoint. The default is the full
// view because that is the shape existing clients (the Wails desktop, the Go
// editor client) already read.
func (s *Server) HandleGetEditorProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}

	build := editorBuildProjectInfo
	if c.QueryParam("view") == "summary" {
		build = editorBuildProjectSummaryInfo
	}
	info, err := build(ctx, s.ContentStore, proj, streamParamWithProject(c, proj))
	if err != nil {
		return serverErr(c, err)
	}

	wsID, _ := c.Get("workspace_id").(string)
	projectSourced, err := s.projectHasSourceConnector(ctx, wsID, pid)
	if err != nil {
		return ownerUnavailable(c, err)
	}
	annotateProjectOrigin(info, projectSourced)
	if info.SettingsOwner, err = s.projectSettingsOwner(ctx, pid); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, info)
}

// HandleUpdateEditorProject updates a project's name and locales.
func (s *Server) HandleUpdateEditorProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	var req struct {
		Name                string            `json:"name"`
		TargetLanguages     []string          `json:"target_languages"`
		DefaultStream       *string           `json:"default_stream,omitempty"`
		DashboardVisibility string            `json:"dashboard_visibility,omitempty"`
		Properties          map[string]string `json:"properties,omitempty"`
		// ConvergePolicy is what new content starts, whether a push, an
		// upload or a fetch brings it: "on-push" stores it and starts a run,
		// "manual" stores it. The same setting the GitHub setup page offers.
		ConvergePolicy *string `json:"converge_policy,omitempty"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.ConvergePolicy != nil && *req.ConvergePolicy != store.ConvergePolicyOnPush && *req.ConvergePolicy != store.ConvergePolicyManual {
		return apiErr(c, http.StatusBadRequest, `converge_policy must be "on-push" or "manual"`)
	}
	if v, set := req.Properties[venue.PropertyRedraftOnContractChange]; set {
		if _, ok := venue.ParseRedraftPolicy(v); !ok {
			return apiErr(c, http.StatusBadRequest, venue.PropertyRedraftOnContractChange+` must be "never", "ask" or "always"`)
		}
	}

	visibility := platauth.DashboardVisibility(req.DashboardVisibility)
	if visibility != "" && !platauth.ValidDashboardVisibility[visibility] {
		return apiErr(c, http.StatusBadRequest, "invalid dashboard visibility")
	}
	wsID, _ := c.Get("workspace_id").(string)
	if visibility == platauth.DashboardPublic || visibility == platauth.DashboardUnlisted || req.Properties[ShipFeedProperty] == "true" {
		allowed, err := s.workspaceMayPublishProjects(ctx, wsID)
		if err != nil {
			return serverErrStatus(c, http.StatusServiceUnavailable, err)
		}
		if !allowed {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: "personal workspaces cannot expose projects publicly"})
		}
	}
	// Read before anything is written, so that a failed read changes nothing.
	projectSourced, err := s.projectHasSourceConnector(ctx, wsID, pid)
	if err != nil {
		return ownerUnavailable(c, err)
	}
	settingsOwner, err := s.projectSettingsOwner(ctx, pid)
	if err != nil {
		return serverErr(c, err)
	}
	if err := s.refuseRecipeOwnedProperties(ctx, pid, wsID, req.Properties); err != nil {
		return s.recipeOwnedError(c, err)
	}
	owned, governed, err := s.applyRecipeOwnedEdit(c, pid, wsID, req.TargetLanguages, req.ConvergePolicy)
	if err != nil {
		return s.recipeOwnedError(c, err)
	}

	var targets *platev.TargetsChange
	var settings []platev.SettingChange
	wasPublic := false
	proj, _, err := s.ContentStore.EditProject(ctx, pid, func(proj *store.Project) (bool, error) {
		if wsID != "" && proj.WorkspaceID != wsID {
			return false, errNoProject
		}
		wasPublic = proj.DashboardVisibility == string(platauth.DashboardPublic)
		for key, value := range req.Properties {
			if isReviewPlanProperty(key) && value != proj.Properties[key] {
				return false, errReviewPlanProperty
			}
		}
		if req.Name != "" {
			proj.Name = req.Name
		}
		if owned.Targets != nil {
			before := slices.Clone(owned.before)
			if !governed {
				before = make([]string, len(proj.TargetLanguages))
				for i, l := range proj.TargetLanguages {
					before[i] = string(l)
				}
				proj.TargetLanguages = localeIDs(owned.Targets)
			}
			targets = &platev.TargetsChange{Before: before, After: slices.Clone(owned.Targets)}
		}
		if req.DefaultStream != nil {
			proj.DefaultStream = *req.DefaultStream
		}
		if visibility != "" {
			proj.DashboardVisibility = string(visibility)
		}
		if owned.Converge != nil && !governed {
			proj.ConvergePolicy = *owned.Converge
		}
		before := maps.Clone(proj.Properties)
		if proj.Properties == nil {
			proj.Properties = map[string]string{}
		}
		maps.Copy(proj.Properties, req.Properties)
		// A changed voice binding or term rules reach the checks at every
		// point of the project, so the change names them and the project's
		// streams are marked for a recheck (convergence_voice.go).
		settings = changedCheckSettings(before, proj.Properties)
		return true, nil
	})
	switch {
	case errors.Is(err, errNoProject), errors.Is(err, sql.ErrNoRows):
		return apiErr(c, http.StatusNotFound, errNoProject.Error())
	case errors.Is(err, errReviewPlanProperty):
		return apiErr(c, http.StatusBadRequest, errReviewPlanProperty.Error())
	case err != nil:
		return serverErr(c, err)
	}
	if wasPublic && proj.DashboardVisibility != string(platauth.DashboardPublic) {
		// A bundle on the public delivery bucket is only for a public
		// project (delivery.go).
		s.requestContentRevoke(c, proj.WorkspaceID, proj.ID, "no longer public")
	}
	if recipe := (platev.RecipeChange{Source: "project", Targets: targets, Settings: settings}); !recipe.Empty() {
		s.emitAudit(c, auditEvent{
			Type:         platev.EventRecipeChanged,
			WorkspaceID:  proj.WorkspaceID,
			ProjectID:    proj.ID,
			ResourceType: "project",
			ResourceID:   proj.ID,
			Data:         recipe.Data(),
		})
	}

	info, err := editorBuildProjectInfo(ctx, s.ContentStore, proj, streamParamWithProject(c, proj))
	if err != nil {
		return serverErr(c, err)
	}

	annotateProjectOrigin(info, projectSourced)
	info.SettingsOwner = settingsOwner
	return c.JSON(http.StatusOK, info)
}

// HandleUpdateStreamName renames a stream's description.
func (s *Server) HandleUpdateStreamName(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")
	ctx := c.Request().Context()

	stream, err := s.ContentStore.GetStream(ctx, projectID, streamName)
	if err != nil {
		return notFoundOr(c, err, "stream")
	}

	var req struct {
		Description string `json:"description"`
		Visibility  string `json:"visibility"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if req.Description != "" {
		stream.Description = req.Description
	}
	if req.Visibility != "" {
		stream.Visibility = store.StreamVisibility(req.Visibility)
	}

	if err := s.ContentStore.UpdateStream(ctx, stream); err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, stream)
}

// HandleDeleteEditorProject archives a project (soft delete).
func (s *Server) HandleDeleteEditorProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	if err := s.ContentStore.ArchiveProject(c.Request().Context(), pid); err != nil {
		return notFoundOr(c, err, "project")
	}
	if proj, err := s.ContentStore.GetProject(c.Request().Context(), pid); err == nil {
		// An archived project does not publish (delivery.go).
		s.requestContentRevoke(c, proj.WorkspaceID, pid, "archived")
	}

	// Archiving is the delete a person performs; permanent deletion empties the
	// archive afterwards. The funnel counts the first, so a project is
	// counted deleted once whether or not its bytes are later dropped.
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	s.trackEvent(userID, analytics.EventProjectDeleted, analytics.Props(wsID, pid))

	return c.NoContent(http.StatusNoContent)
}

// HandleRestoreProject restores an archived project.
func (s *Server) HandleRestoreProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	if err := s.ContentStore.RestoreProject(c.Request().Context(), pid); err != nil {
		return notFoundOr(c, err, "project")
	}

	return c.NoContent(http.StatusNoContent)
}

// HandleRestoreStream restores an archived stream.
func (s *Server) HandleRestoreStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageStreams); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	projectID := c.Param("id")
	streamName := c.Param("stream")
	ctx := c.Request().Context()

	stream, err := s.ContentStore.GetStream(ctx, projectID, streamName)
	if err != nil {
		return notFoundOr(c, err, "stream")
	}

	stream.Archived = false
	if err := s.ContentStore.UpdateStream(ctx, stream); err != nil {
		return serverErr(c, err)
	}

	return c.NoContent(http.StatusNoContent)
}

// HandleListArchivedProjects lists the archived projects of a workspace whose
// content the caller may view.
func (s *Server) HandleListArchivedProjects(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	wsID, _ := c.Get("workspace_id").(string)
	archived, err := s.ContentStore.ListArchivedProjects(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	projects, err := s.projectsInView(c, archived)
	if err != nil {
		return err
	}

	return c.JSON(http.StatusOK, projects)
}

// HandlePermanentlyDeleteProject permanently deletes an archived project.
func (s *Server) HandlePermanentlyDeleteProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	// Only allow permanent deletion of archived projects.
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	if !proj.Archived {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project must be archived before permanent deletion"})
	}

	if err := s.ContentStore.DeleteProject(ctx, pid); err != nil {
		return serverErr(c, err)
	}
	s.invalidateDashboardCache(proj.WorkspaceID, pid)
	// Archiving requested a revocation already; this one finds the project
	// gone, and covers one archived before revocation existed.
	s.requestContentRevoke(c, proj.WorkspaceID, pid, "deleted")

	return c.NoContent(http.StatusNoContent)
}

// HandleUploadFiles uploads files to a project via multipart form.
func (s *Server) HandleUploadFiles(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	// Refuse the upload when the project's source is connector-sourced (kapi
	// push / GitHub App / git): the repository owns the source there, and an
	// upload would be overwritten on the next sync. A source connector makes the
	// whole project read-only; otherwise a project-level upload lands in the
	// default collection, so gate on that collection's origin.
	defColl, err := s.ContentStore.GetDefaultCollection(ctx, pid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ownerUnavailable(c, err)
	}
	if refused, rerr := s.guardSourceMutation(c, pid, defColl); refused {
		return rerr
	}

	form, err := c.MultipartForm()
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "multipart form required"})
	}

	files, answered, err := readMultipartUploads(c, form)
	if answered {
		return err
	}

	gate := uploadGate(c)
	info, changed, err := editorAddFiles(store.WithImportGate(s.boundStreamWait(ctx), gate), s.ContentStore, s.FormatRegistry, pid, streamParam(c), files)
	wsID, _ := c.Get("workspace_id").(string)
	s.contentArrived(ctx, triggerUpload, wsID, pid, streamParam(c), changed)
	if err != nil {
		return serverErr(c, err)
	}
	info.NotTaken = gate.Kept()
	annotateProjectOrigin(info, false) // the guard above refused a sourced project
	return c.JSON(http.StatusOK, info)
}

// HandleRemoveFile removes a file from a project.
func (s *Server) HandleRemoveFile(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)
	ctx := c.Request().Context()
	stream := streamParam(c)

	// Refuse the delete when the item's source is connector-sourced: removing a
	// synced file here only reappears on the next sync. Gate on the item's own
	// collection (covers a connector-backed collection) plus the project-level
	// source-connector signal.
	itemColl, err := s.collectionForItem(ctx, pid, stream, fname)
	if err != nil {
		return ownerUnavailable(c, err)
	}
	if refused, rerr := s.guardSourceMutation(c, pid, itemColl); refused {
		return rerr
	}

	info, err := editorRemoveFile(s.boundStreamWait(ctx), s.ContentStore, pid, stream, fname)
	if errors.Is(err, store.ErrStreamBusy) {
		return serverErr(c, err)
	}
	if err != nil {
		return notFoundOr(c, err, "item")
	}

	wsID, _ := c.Get("workspace_id").(string)
	s.shipInputsChanged(c.Request().Context(), wsID, pid, streamParam(c))
	annotateProjectOrigin(info, false) // the guard above refused a sourced project
	return c.JSON(http.StatusOK, info)
}

// blockQueryFromRequest reads the block filters off the query string:
// item, locale, status (a per-locale bucket), q (case-insensitive substring
// over source and the locale's target), translatable, limit and offset.
// An unknown status is a 400 rather than a silently empty page.
func blockQueryFromRequest(c *echo.Context, pid string) (store.BlockQuery, error) {
	q := store.BlockQuery{
		ProjectID:    pid,
		Stream:       streamParam(c),
		ItemName:     fileParam(c),
		TargetLocale: c.QueryParam("locale"),
		Text:         strings.TrimSpace(c.QueryParam("q")),
		// The workbench lists a file for someone reading it, so it reads in
		// the order the file is read in rather than the order its rows were
		// stored. See store.BlockOrderDocument.
		Order: store.BlockOrderDocument,
	}
	if raw := c.QueryParam("status"); raw != "" && raw != "all" {
		if !slices.Contains(store.BlockStatusBuckets(), raw) {
			return q, fmt.Errorf("status must be one of %s", strings.Join(store.BlockStatusBuckets(), ", "))
		}
		if q.TargetLocale == "" {
			return q, errors.New("status requires a locale")
		}
		q.Status = raw
	}
	if raw := c.QueryParam("translatable"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return q, errors.New("translatable must be true or false")
		}
		q.Translatable = &v
	}
	return q, nil
}

// HandleGetFileBlocks returns a page of a project's blocks, narrowed by the
// query string.
func (s *Server) HandleGetFileBlocks(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	targetLocales, err := s.projectTargetLocales(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}

	query, err := blockQueryFromRequest(c, pid)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	// Clamp the page: without a file wildcard on this route ItemName is often
	// empty, which reduces the query to WHERE project_id = ?, a full-project
	// hydrate-and-serialize (17k blocks at dogfood scale). Bound it like the
	// sync block endpoint does.
	query.Limit, query.Offset = pageParams(c, store.DefaultBlockLimit, store.DefaultBlockLimit)

	blocks, err := editorQueryBlocks(ctx, s.ContentStore, query, targetLocales)
	if err != nil {
		return notFoundOr(c, err, "block")
	}

	return c.JSON(http.StatusOK, blocks)
}

// projectTargetLocales names a project's target languages as plain strings,
// what the block payload keys its `targets` map by.
func (s *Server) projectTargetLocales(ctx context.Context, pid string) ([]string, error) {
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return nil, err
	}
	locales := make([]string, len(proj.TargetLanguages))
	for i, l := range proj.TargetLanguages {
		locales[i] = string(l)
	}
	return locales, nil
}

// HandleGetBlock returns one block in the same shape the list route returns its
// elements: GET /:ws/:id/blocks/:ref/:bid.
//
// Every other single-block operation already addresses a block this way
// (/history, /notes, /term-matches, /html, and the PUTs), so reading the block
// itself was the one gap. It exists because a client that has just written a
// target had no way to ask what the server now holds: it either re-fetched the
// whole item's blocks or rebuilt the block from its own request plus a local
// copy of the server's demotion rule. The second is what `ReviewSession`
// did: correct only for as long as the two copies of the rule agree.
func (s *Server) HandleGetBlock(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	targetLocales, err := s.projectTargetLocales(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}

	sb, err := s.ContentStore.GetBlock(ctx, pid, streamParam(c), c.Param("bid"))
	if err != nil {
		return notFoundOr(c, err, "block")
	}
	return c.JSON(http.StatusOK, storedBlockToInfoResponse(sb, targetLocales))
}

// BlockStatusCountsResponse is the per-locale status histogram, keyed as the
// editor names its buckets.
type BlockStatusCountsResponse struct {
	NotStarted  int `json:"not-started"`
	Draft       int `json:"draft"`
	Translated  int `json:"translated"`
	Established int `json:"established"`
}

// BlockCountsResponse summarizes a block query. Status partitions
// Translatable for the requested locale; with no locale it is all zeros.
type BlockCountsResponse struct {
	Total        int                       `json:"total"`
	Translatable int                       `json:"translatable"`
	Locale       string                    `json:"locale,omitempty"`
	Status       BlockStatusCountsResponse `json:"status"`
}

// HandleGetBlockCounts answers a file's progress with one aggregate query. It
// takes the same filters as the blocks route (item, locale, q, translatable)
// minus status, which is the histogram it reports.
//
// GET /:ws/:id/blocks/:ref/counts?item=file.json&locale=fr
func (s *Server) HandleGetBlockCounts(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	query, err := blockQueryFromRequest(c, projectParam(c))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	query.Status = ""

	counts, err := s.ContentStore.CountBlocks(c.Request().Context(), query)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, BlockCountsResponse{
		Total:        counts.Total,
		Translatable: counts.Translatable,
		Locale:       query.TargetLocale,
		Status: BlockStatusCountsResponse{
			NotStarted:  counts.NotStarted,
			Draft:       counts.Draft,
			Translated:  counts.Translated,
			Established: counts.Established,
		},
	})
}

// ItemInfoResponse is one item's metadata plus its block tallies, what a
// surface needs to name and size a file without the project's whole item
// list. Word count is not part of it: /:ws/:id/word-count/:ref answers that.
type ItemInfoResponse struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Format       string `json:"format"`
	Type         string `json:"type"`
	CollectionID string `json:"collection_id,omitempty"`
	BlockCount   int    `json:"block_count"`
	Translatable int    `json:"translatable"`
}

// HandleGetItem returns one item's metadata. The item name is a query
// parameter because names carry slashes, and the list route already owns
// /items/:ref.
//
// GET /:ws/:id/items/:ref/one?item=path/to/file.json
func (s *Server) HandleGetItem(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)
	if fname == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "item is required"})
	}
	ctx := c.Request().Context()
	stream := streamParam(c)

	item, err := s.ContentStore.GetItem(ctx, pid, stream, fname)
	if err != nil {
		return notFoundOr(c, err, "item")
	}
	counts, err := s.ContentStore.CountBlocks(ctx, store.BlockQuery{
		ProjectID: pid, Stream: stream, ItemName: item.Name,
	})
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, ItemInfoResponse{
		ID:           item.ID,
		Name:         item.Name,
		Format:       item.Format,
		Type:         item.ItemType,
		CollectionID: item.CollectionID,
		BlockCount:   counts.Total,
		Translatable: counts.Translatable,
	})
}

// HandlePseudoTranslate pseudo-translates all blocks in a file.
func (s *Server) HandlePseudoTranslate(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)

	var req struct {
		TargetLocale string `json:"target_locale"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireLanguagePermission(c, platauth.PermTranslate, req.TargetLocale); err != nil {
		return err
	}

	commit, err := s.requestCommit(c, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	stats, err := editorPseudoTranslate(c.Request().Context(), s.ContentStore, commit, pid, streamParam(c), fname, req.TargetLocale)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, stats)
}

// HandleAITranslate translates all blocks using an AI provider.
func (s *Server) HandleAITranslate(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)

	var req TranslateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireLanguagePermission(c, platauth.PermTranslate, req.TargetLocale); err != nil {
		return err
	}

	// Weekly-credit gate (Epic 004), BYO-aware. This synchronous route is not
	// wrapped by QuotaGuard because the middleware cannot see the request body:
	// a workspace out of platform credits but carrying its own key (saved
	// provider_config_id or inline api_key) must still be allowed, mirroring the
	// async enqueue pre-check. BYO burns no credits, so it is never gated.
	//
	// A request that names neither a saved config nor an inline key runs on the
	// workspace's own saved key when it has one, the way automatic jobs do
	// (workspaceProviderConfig). An explicit "platform" keeps the platform path.
	wsID, _ := c.Get("workspace_id").(string)
	if req.ProviderConfigID == "" && req.APIKey == "" {
		if cfg, ok := s.workspaceProviderConfig(c.Request().Context(), wsID); ok {
			req.ProviderConfigID = cfg.ID
			req.Model = jobs.BYOModel(cfg)
		}
	}
	byo := (req.ProviderConfigID != "" && req.ProviderConfigID != "platform") || req.APIKey != ""
	if err := billing.GuardSyncCredits(c, s.BillingStore, byo, s.billingGuardEvent()); err != nil {
		return err
	}

	// Bind the project's standing brand context from the server's own stores,
	// the same instances the voice and terminology surfaces use. Everything in
	// it is optional: missing stores mean a bare translation, never an error.
	voiceCtx := s.editorVoiceContext()

	commit, err := s.requestCommit(c, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	// The translation is paid for before it is written, so a stream that takes
	// no write is found out first.
	if err := s.streamTakesWrites(c.Request().Context(), pid, streamParam(c)); err != nil {
		return serverErr(c, err)
	}
	stats, err := editorAITranslate(c.Request().Context(), s.ContentStore, commit, s.ProviderStore, s.QuotaStore,
		pid, streamParam(c), fname, req, s.BillingHooks, wsID, c.Param("ws"),
		s.platformProviderConfigForWorkspace(c.Request().Context(), wsID), voiceCtx, s.Config.PseudoAI)
	if err != nil {
		// The provider is circuit-broken: nothing was sent, no credits were
		// spent. Say so with a typed 503 the editor renders as "queued, will
		// retry" rather than a red failure the user cannot act on.
		if resp, ok := unavailableErr(c, err); ok {
			return resp
		}
		if errors.Is(err, credentials.ErrUnknownProvider) {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		}
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, stats)
}

// HandleMemoryTranslate leverages content memory to translate blocks.
func (s *Server) HandleMemoryTranslate(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	pid := projectParam(c)
	fname := fileParam(c)

	var req struct {
		TargetLocale string `json:"target_locale"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireLanguagePermission(c, platauth.PermTranslate, req.TargetLocale); err != nil {
		return err
	}

	commit, err := s.requestCommit(c, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	stats, err := editorMemoryTranslate(c.Request().Context(), s.ContentStore, commit, s.wsStores, ws, pid, streamParam(c), fname, req.TargetLocale)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, stats)
}

// HandleTermEnforce runs terminology enforcement over an item's blocks and
// returns the violations. It is a read-only check owned by the server via the
// framework term-enforce tool.
func (s *Server) HandleTermEnforce(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	pid := projectParam(c)
	fname := fileParam(c)

	var req struct {
		TargetLocale string `json:"target_locale"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.TargetLocale == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "target_locale is required"})
	}

	results, err := editorTermEnforce(c.Request().Context(), s.ContentStore, s.wsStores, ws, pid, streamParam(c), fname, req.TargetLocale)
	if err != nil {
		return serverErr(c, err)
	}
	if results == nil {
		results = []TermEnforceResultResponse{}
	}
	return c.JSON(http.StatusOK, results)
}

// HandleGetWordCount returns word and character counts for a file.
func (s *Server) HandleGetWordCount(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)
	ctx := c.Request().Context()

	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}

	targetLocales := make([]string, len(proj.TargetLanguages))
	for i, l := range proj.TargetLanguages {
		targetLocales[i] = string(l)
	}

	result, err := editorGetWordCount(ctx, s.ContentStore, pid, streamParam(c), fname, targetLocales)
	if err != nil {
		return notFoundOr(c, err, "item")
	}

	return c.JSON(http.StatusOK, result)
}

// HandleExportTranslatedFile answers the editor's export request.
//
// Server-side merged-file export is not available and will not become
// available: source bytes stopped being stored in the Item model in #136, so
// there is nothing to merge into. `kapi pull` is the export path.
//
// That refusal is permanent and expected, so it travels as a 501 rather than a
// 500. A 500 renders "the server hit an unexpected error", buries the sentence
// naming the alternative in the server log, and pages the on-call for a working
// endpoint. A 501 states the condition and puts the sentence in the body, where
// the caller reads it.
func (s *Server) HandleExportTranslatedFile(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	return c.JSON(http.StatusNotImplemented, ErrorResponse{
		Error: "server-side file export is not available: use 'kapi pull' to export translated files",
	})
}

// HandleLookupMemoryForBlock looks up content-memory matches for a specific block.
func (s *Server) HandleLookupMemoryForBlock(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	pid := projectParam(c)
	bid := c.Param("bid")
	targetLocale := c.QueryParam("target_locale")

	viewed, err := s.listInView(c)
	if err != nil {
		return err
	}
	matches, err := editorLookupMemoryForBlock(c.Request().Context(), s.ContentStore, s.wsStores, ws, pid, streamParam(c), bid, targetLocale, viewed.memory())
	if err != nil {
		return notFoundOr(c, err, "block")
	}

	if matches == nil {
		matches = []MemoryMatchInfoResponse{}
	}
	return c.JSON(http.StatusOK, matches)
}

// HandleLookupTermsForBlock looks up term matches for a specific block.
func (s *Server) HandleLookupTermsForBlock(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	pid := projectParam(c)
	bid := c.Param("bid")
	targetLocale := c.QueryParam("target_locale")

	matches, err := editorLookupTermsForBlock(c.Request().Context(), s.ContentStore, s.wsStores, ws, pid, streamParam(c), bid, targetLocale)
	if err != nil {
		return notFoundOr(c, err, "block")
	}

	if matches == nil {
		matches = []BlockTermMatchResponse{}
	}
	return c.JSON(http.StatusOK, matches)
}

// HandleGetMemoryEntries searches content-memory entries. It needs view
// permission on the workspace; a project_id narrows the list to one project
// of the workspace, on which the caller needs view permission too.
func (s *Server) HandleGetMemoryEntries(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	if pid := c.QueryParam("project_id"); pid != "" {
		if err := s.requireViewableProject(c, pid); err != nil {
			return err
		}
	}

	ws := c.Param("ws")
	query := c.QueryParam("q")
	sourceLocale := c.QueryParam("source_locale")
	targetLocale := c.QueryParam("target_locale")
	projectID := c.QueryParam("project_id")
	limit, offset := pageParams(c, 50, maxListPageSize)

	tm, err := s.wsStores.getMemory(c.Request().Context(), ws)
	if err != nil {
		return serverErr(c, err)
	}
	// A list of the whole content memory keeps the entries of no project and
	// of the projects the caller may view; a list narrowed to a project was
	// checked above.
	var filter memory.SearchFilter
	if projectID == "" {
		if filter.AllowProjects, err = s.memoryVisibleProjects(c); err != nil {
			return err
		}
	}

	stream := c.QueryParam("stream")
	ctx := c.Request().Context()
	var entries []memory.Entry
	var total int
	if stream != "" && stream != "main" && s.ContentStore != nil {
		pid := c.QueryParam("project_id")
		chain, cerr := buildStreamChain(ctx, s.ContentStore, pid, stream)
		if cerr != nil {
			return streamUnavailable(c, cerr)
		}
		entries, total, err = tm.SearchEntriesForStream(ctx, memory.SearchParams{
			Query:         query,
			AnyLocale:     sourceLocale,
			RequireLocale: targetLocale,
			Stream:        stream,
			StreamChain:   chain[1:],
			Filter:        filter,
			Offset:        offset,
			Limit:         limit,
		})
	} else {
		entries, total, err = tm.SearchEntriesFiltered(ctx, memory.SearchParams{
			Query:         query,
			AnyLocale:     sourceLocale,
			RequireLocale: targetLocale,
			Filter:        filter,
			Offset:        offset,
			Limit:         limit,
		})
	}
	if err != nil {
		return serverErr(c, err)
	}

	// Post-filter by project_id if specified.
	if projectID != "" {
		filtered := make([]memory.Entry, 0, len(entries))
		for _, e := range entries {
			if e.ProjectID == projectID {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
		total = len(filtered)
	}

	infos := make([]MemoryEntryInfoResponse, len(entries))
	for i, e := range entries {
		infos[i] = editorEntryToInfo(e, sourceLocale, targetLocale)
	}
	if err := withMemoryRevisions(ctx, tm, infos); err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, MemorySearchResponse{Entries: infos, TotalCount: total})
}

// requireViewableProject answers 404 unless projectID names a project of the
// request's workspace that the caller has standing on, and 403 unless the
// caller may view its content. A token none of whose scopes reach the project
// has no standing there, so it learns nothing of the project's existence. It
// returns nil only when it wrote nothing; after writing a response it returns
// a non-nil error, so the handler stops.
func (s *Server) requireViewableProject(c *echo.Context, projectID string) error {
	if s.ContentStore == nil {
		_ = c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content store not configured"})
		return errAnswered
	}
	wsID, _ := c.Get("workspace_id").(string)
	proj, err := s.ContentStore.GetProject(c.Request().Context(), projectID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return serverErr(c, err)
	}
	if err != nil || proj == nil || wsID == "" || proj.WorkspaceID != wsID {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
		return errAnswered
	}
	return s.requireNamedProject(c, projectID, platauth.PermViewContent)
}

// requireViewForProjectRead checks view_content for a workspace read that
// may name a project with ?project= or ?project_id=. A named project is
// judged on that project, so a token bound to it may read what applies to
// it; with none named, the read is judged in the workspace. The caller still
// filters what it returns to the projects the request may view.
func (s *Server) requireViewForProjectRead(c *echo.Context) error {
	named := false
	for _, pid := range []string{c.QueryParam("project"), c.QueryParam("project_id")} {
		if pid == "" {
			continue
		}
		named = true
		if err := s.requireViewableProject(c, pid); err != nil {
			return err
		}
	}
	if named {
		return nil
	}
	return s.requirePermission(c, platauth.PermViewContent)
}

// HandleGetMemoryCount returns the content-memory entry count. It needs view
// permission on the workspace.
func (s *Server) HandleGetMemoryCount(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")

	tm, err := s.wsStores.getMemory(c.Request().Context(), ws)
	if err != nil {
		return serverErr(c, err)
	}

	visible, err := s.memoryVisibleProjects(c)
	if err != nil {
		return err
	}
	_, count, err := tm.SearchEntriesFiltered(c.Request().Context(), memory.SearchParams{
		Filter: memory.SearchFilter{AllowProjects: visible}, Limit: 1,
	})
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]int{"count": count})
}

// memoryVisibleProjects is the projects whose content-memory entries the
// caller may read: the active projects of the request's workspace on which
// the caller holds view permission. The entries of every other project,
// archived, deleted or not of this workspace, are left out. A failure
// returns a non-nil error, which the handler returns.
func (s *Server) memoryVisibleProjects(c *echo.Context) (*memory.ProjectAllowList, error) {
	allowed := &memory.ProjectAllowList{IDs: []string{}}
	wsID, _ := c.Get("workspace_id").(string)
	if s.ContentStore == nil || wsID == "" {
		return allowed, nil
	}
	projects, err := s.ContentStore.ListWorkspaceProjects(c.Request().Context(), wsID)
	if err != nil {
		return nil, serverErr(c, err)
	}
	viewed, err := s.projectsInView(c, projects)
	if err != nil {
		return nil, err
	}
	for _, p := range viewed {
		allowed.IDs = append(allowed.IDs, p.ID)
	}
	return allowed, nil
}

// HandleAddMemoryEntry adds a new content-memory entry.
func (s *Server) HandleAddMemoryEntry(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMemory); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")

	var req MemoryAddRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.ProjectID != "" {
		if err := s.requireNamedProject(c, req.ProjectID, platauth.PermManageMemory); err != nil {
			return err
		}
	}

	tm, err := s.wsStores.getMemory(c.Request().Context(), ws)
	if err != nil {
		return serverErr(c, err)
	}

	if req.ID != "" && !validClientEntryID(req.ID) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "an entry id is 1 to 64 letters, digits, '-' or '_'"})
	}
	srcLoc := model.LocaleID(req.SourceLocale)
	tgtLoc := model.LocaleID(req.TargetLocale)
	entryID := req.ID
	if entryID == "" {
		entryID = id.New()
	}
	entry := memory.Entry{
		ID: entryID,
		Variants: map[model.LocaleID][]model.Run{
			srcLoc: {{Text: &model.TextRun{Text: req.Source}}},
			tgtLoc: {{Text: &model.TextRun{Text: req.Target}}},
		},
		HintSrcLang: srcLoc,
		ProjectID:   req.ProjectID,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	stream := streamParam(c)
	switch {
	case req.ID != "":
		// An entry the client named: stored once, never replacing one.
		return s.addNamedMemoryEntry(c, tm, entry, req)
	case stream != "" && stream != "main":
		err = tm.AddWithStream(c.Request().Context(), entry, stream)
	default:
		err = tm.Add(c.Request().Context(), entry)
	}
	if err != nil {
		return serverErr(c, err)
	}

	info := []MemoryEntryInfoResponse{editorEntryToInfo(entry, req.SourceLocale, req.TargetLocale)}
	if err := withMemoryRevisions(c.Request().Context(), tm, info); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, info[0])
}

// changeableMemoryEntry reads the entry a write names and judges the write on
// the project the entry belongs to: the caller needs manage_memory there. An
// entry of a project the caller may not view is answered as one that does not
// exist. An entry of no project is the workspace's, which the route has judged
// already. A non-nil error means the refusal has been written.
func (s *Server) changeableMemoryEntry(c *echo.Context, tm memory.Store, eid string) (memory.Entry, error) {
	entry, ok, err := tm.GetEntry(c.Request().Context(), eid)
	if err != nil {
		return memory.Entry{}, serverErr(c, err)
	}
	if !ok {
		_ = refuseGone(c, "content-memory entry")
		return memory.Entry{}, errAnswered
	}
	if entry.ProjectID == "" {
		return entry, nil
	}
	if err := s.requireInView(c, entry.ProjectID, goneMessage("content-memory entry")); err != nil {
		return memory.Entry{}, err
	}
	return entry, s.requireLandingPermission(c, entry.ProjectID, platauth.PermManageMemory)
}

// HandleUpdateMemoryEntry updates an existing content-memory entry.
func (s *Server) HandleUpdateMemoryEntry(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMemory); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	eid := c.Param("eid")

	var req MemoryUpdateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if req.BaseRevision == "" {
		return refuseUnversioned(c, "content-memory entries")
	}

	ctx := c.Request().Context()
	tm, err := s.wsStores.getMemory(ctx, ws)
	if err != nil {
		return serverErr(c, err)
	}
	editable, ok := tm.(editableMemory)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this content memory cannot take an edit"})
	}

	existing, err := s.changeableMemoryEntry(c, tm, eid)
	if err != nil {
		return err
	}
	ctx = c.Request().Context()

	srcLoc := model.LocaleID(req.SourceLocale)
	tgtLoc := model.LocaleID(req.TargetLocale)
	if existing.Variants == nil {
		existing.Variants = make(map[model.LocaleID][]model.Run)
	}
	existing.Variants[srcLoc] = []model.Run{{Text: &model.TextRun{Text: req.Source}}}
	existing.Variants[tgtLoc] = []model.Run{{Text: &model.TextRun{Text: req.Target}}}
	if existing.HintSrcLang == "" {
		existing.HintSrcLang = srcLoc
	}
	existing.UpdatedAt = time.Now()

	actor := requestActorOf(c)
	editor := memory.Origin{Key: actor.UserID, AddedBy: actor.UserID, AddedAt: existing.UpdatedAt}
	if actor.isTool() {
		editor.Key, editor.AddedBy = actor.Tool, actor.Tool
	}
	rev, err := editable.Update(ctx, existing, req.BaseRevision, editor)
	switch {
	case errors.Is(err, bmemory.ErrEntryNotFound):
		return refuseGone(c, "content-memory entry")
	case errors.Is(err, storage.ErrStale):
		current, ok, gerr := tm.GetEntry(ctx, eid)
		if gerr != nil {
			return serverErr(c, gerr)
		}
		if !ok {
			return refuseGone(c, "content-memory entry")
		}
		info := []MemoryEntryInfoResponse{editorEntryToInfo(current, req.SourceLocale, req.TargetLocale)}
		if err := withMemoryRevisions(ctx, tm, info); err != nil {
			return serverErr(c, err)
		}
		return refuseChanged(c, "memory_entry_changed", "content-memory entry", info[0])
	case err != nil:
		return serverErr(c, err)
	}

	info := editorEntryToInfo(existing, req.SourceLocale, req.TargetLocale)
	info.Revision = rev
	return c.JSON(http.StatusOK, info)
}

// editableMemory is a content memory a person's edit is checked against: it
// holds a revision per entry and refuses an edit based on an older one.
type editableMemory interface {
	Revisions(ctx context.Context, ids []string) (map[string]string, error)
	Update(ctx context.Context, entry memory.Entry, base string, editor memory.Origin) (string, error)
	DeleteAt(ctx context.Context, id, base string) error
}

// withMemoryRevisions sets each entry's revision, so the client can name it
// when it edits the entry.
func withMemoryRevisions(ctx context.Context, tm memory.Store, infos []MemoryEntryInfoResponse) error {
	editable, ok := tm.(editableMemory)
	if !ok || len(infos) == 0 {
		return nil
	}
	ids := make([]string, len(infos))
	for i, info := range infos {
		ids[i] = info.ID
	}
	revs, err := editable.Revisions(ctx, ids)
	if err != nil {
		return err
	}
	for i := range infos {
		infos[i].Revision = revs[infos[i].ID]
	}
	return nil
}

// HandleDeleteMemoryEntry deletes a content-memory entry.
func (s *Server) HandleDeleteMemoryEntry(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMemory); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	ws := c.Param("ws")
	eid := c.Param("eid")

	tm, err := s.wsStores.getMemory(c.Request().Context(), ws)
	if err != nil {
		return serverErr(c, err)
	}

	base := c.QueryParam("base_revision")
	if base == "" {
		return refuseUnversioned(c, "content-memory entries")
	}
	editable, ok := tm.(editableMemory)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this content memory cannot take a delete"})
	}
	if _, err := s.changeableMemoryEntry(c, tm, eid); err != nil {
		return err
	}
	ctx := c.Request().Context()
	switch err := editable.DeleteAt(ctx, eid, base); {
	case errors.Is(err, bmemory.ErrEntryNotFound):
		return refuseGone(c, "content-memory entry")
	case errors.Is(err, storage.ErrStale):
		current, ok, gerr := tm.GetEntry(ctx, eid)
		if gerr != nil {
			return serverErr(c, gerr)
		}
		if !ok {
			return refuseGone(c, "content-memory entry")
		}
		info := []MemoryEntryInfoResponse{editorEntryToInfo(current, "", "")}
		if err := withMemoryRevisions(ctx, tm, info); err != nil {
			return serverErr(c, err)
		}
		return refuseChanged(c, "memory_entry_changed", "content-memory entry", info[0])
	case err != nil:
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// providerStoreToResponse projects a stored provider config onto the API view
// (never the API key). Epic 004: the provider store is workspace-scoped Postgres.
func providerStoreToResponse(c bstore.ProviderConfig) ProviderConfigResponse {
	return ProviderConfigResponse{
		ID:           c.ID,
		Name:         c.Name,
		ProviderType: c.Type,
		Model:        c.Model,
		BaseURL:      c.BaseURL,
	}
}

// HandleListProviderConfigs lists the calling workspace's saved AI provider
// configurations (Epic 004). Scoped to the :ws workspace; a read is gated by
// PermManageConnectors (the same capability that governs writes) so provider
// settings never leak across tenants. API keys are never returned.
func (s *Server) HandleListProviderConfigs(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ProviderStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "providers not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if wsID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "workspace not resolved"})
	}

	configs, err := s.ProviderStore.List(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	out := make([]ProviderConfigResponse, len(configs))
	for i, cfg := range configs {
		out[i] = providerStoreToResponse(cfg)
	}
	return c.JSON(http.StatusOK, out)
}

// HandleSaveProviderConfig creates or updates a provider configuration for the
// calling workspace (Epic 004). The API key is sealed at rest in Postgres; an
// empty api_key on update leaves the stored key unchanged. This no longer writes
// to the OS keychain, so it works in a headless production container.
func (s *Server) HandleSaveProviderConfig(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ProviderStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "providers not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if wsID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "workspace not resolved"})
	}

	var req SaveProviderConfigRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}
	if err := checkProviderType(req.ProviderType); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.Config.PseudoAI.CheckProvider(req.ProviderType, wsID); err != nil {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error()})
	}

	saved, err := s.ProviderStore.Upsert(c.Request().Context(), &bstore.ProviderConfig{
		ID:            req.ID,
		WorkspaceID:   wsID,
		WorkspaceSlug: c.Param("ws"),
		Name:          req.Name,
		Type:          req.ProviderType,
		Model:         req.Model,
		BaseURL:       req.BaseURL,
		APIKey:        req.APIKey, // sealed on write; empty preserves the stored key
	})
	if errors.Is(err, bstore.ErrProviderConfigNameTaken) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	if errors.Is(err, bstore.ErrProviderConfigKeyRequired) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return notFoundOr(c, fmt.Errorf("save provider config: %w", err), "provider", bstore.ErrProviderConfigNotFound)
	}
	// Work held on the workspace's provider waits for exactly this.
	s.releaseProviderHolds(c.Request().Context(), wsID)
	return c.JSON(http.StatusCreated, providerStoreToResponse(saved))
}

// configurableProvider reports whether a workspace may save a provider config
// of type id: a registered provider, other than "demo" (illustrative output
// for the playground) and "claude-code" (a local CLI subscription, which
// cannot run on a server). PseudoAI.CheckProvider further limits "pseudo-ai"
// to the workspaces the operator lists.
func configurableProvider(id aiprovider.ProviderID) bool {
	if id == aiprovider.Demo || id == aiprovider.ClaudeCode {
		return false
	}
	_, ok := aiprovider.ProviderInfoFor(id)
	return ok
}

// checkProviderType refuses a provider type a workspace may not save,
// naming the types it may.
func checkProviderType(providerType string) error {
	if providerType == "" {
		return errors.New("provider_type is required")
	}
	if configurableProvider(aiprovider.ProviderID(providerType)) {
		return nil
	}
	var known []string
	for _, p := range aiprovider.Providers() {
		if configurableProvider(p.Name) {
			known = append(known, string(p.Name))
		}
	}
	slices.Sort(known)
	return fmt.Errorf("unknown provider_type %q; known types: %s", providerType, strings.Join(known, ", "))
}

// HandleDeleteProviderConfig removes a provider configuration owned by the
// calling workspace (Epic 004). A config that belongs to another workspace is
// indistinguishable from a missing one (404).
func (s *Server) HandleDeleteProviderConfig(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ProviderStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "providers not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if wsID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "workspace not resolved"})
	}

	if err := s.ProviderStore.Delete(c.Request().Context(), wsID, c.Param("id")); err != nil {
		return notFoundOr(c, err, "provider", bstore.ErrProviderConfigNotFound)
	}
	// Without the config the work drafts on the platform's provider.
	s.releaseProviderHolds(c.Request().Context(), wsID)
	return c.NoContent(http.StatusNoContent)
}

// HandleTestProviderConfig tests a provider configuration by making a live
// request. It uses the request-supplied raw API key directly (an unstored BYO
// key) and never persists anything, so it needs no provider store.
func (s *Server) HandleTestProviderConfig(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}

	var req SaveProviderConfigRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := checkProviderType(req.ProviderType); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.Config.PseudoAI.CheckProvider(req.ProviderType, wsID); err != nil {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error()})
	}

	prov, err := editorCreateProvider(req.ProviderType, req.APIKey, req.Model)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	defer prov.Close()

	if _, err := prov.Chat(c.Request().Context(), []aiprovider.Message{
		aiprovider.TextMessage("user", "Hello, respond with OK."),
	}); err != nil {
		// What the provider refuses is the result of the test, and the caller
		// owns the account it is about. A provider that does not answer says
		// nothing of the key.
		if status := resilience.ProviderStatus(err); status >= 400 && status < 500 {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("connection test failed: %s", err)})
		}
		if resp, ok := unavailableErr(c, err); ok {
			return resp
		}
		slog.WarnContext(c.Request().Context(), "AI provider test: no answer", "provider", req.ProviderType, "error", err)
		return apiErr(c, http.StatusBadGateway, "the provider did not answer the connection test; try again")
	}

	return c.NoContent(http.StatusNoContent)
}

// namedHistoryEntry is a history entry as a reader gets it. Author is the user
// id of who made the change or the name of a tool, and AuthorName the member's
// name, empty when no member of the workspace made it. A decision that arrived
// with a push can name its author by address, which reaches nobody: Author is
// empty then.
type namedHistoryEntry struct {
	store.BlockHistoryEntry

	AuthorName string `json:"authorName,omitempty"`
}

// HandleGetBlockHistory returns the history of changes for a block.
func (s *Server) HandleGetBlockHistory(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	bid := c.Param("bid")
	locale := c.QueryParam("locale")
	if locale == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "locale query parameter is required"})
	}

	limit, _ := pageParams(c, 20, maxListPageSize)

	ctx := c.Request().Context()
	entries, err := s.ContentStore.GetBlockHistory(ctx, pid, streamParam(c), bid, locale, limit)
	if err != nil {
		return serverErr(c, err)
	}

	wsID, _ := c.Get("workspace_id").(string)
	names := &actorNames{s: s, workspaceID: wsID}
	named := make([]namedHistoryEntry, 0, len(entries))
	for _, e := range entries {
		name := names.of(ctx, e.Author)
		switch {
		case name == e.Author: // a tool, which goes by its own name
			name = ""
		case strings.Contains(e.Author, "@"):
			e.Author = ""
		}
		named = append(named, namedHistoryEntry{BlockHistoryEntry: e, AuthorName: name})
	}
	return c.JSON(http.StatusOK, named)
}

// HandleGetTranslationDashboard returns aggregated translation stats for a project.
//
// Locale totals and collection rollups are always complete. A `limit` pages the
// per-file item_stats (`offset`, `sort` = name|words|completion, `dir` =
// asc|desc), and `item_total` carries the full count. The computation is cached
// per project and stream, so a page slices the cached result.
//
// `collection=<id>` narrows item_stats and `item_total` to one collection.
// `ungrouped=1` asks for the items in no collection, whose collection id is
// empty. A request carrying both is a 400.
//
// Each rollup carries its collection's `channel` and `coordinates`. Items with
// no collection aggregate under one bucket with an empty `collection_id` and
// `ungrouped: true`, and the consumer names it. Rollups arrive ordered by
// collection name, the ungrouped bucket last.
func (s *Server) HandleGetTranslationDashboard(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	stream := streamParam(c)
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	sortField := c.QueryParam("sort")
	switch sortField {
	case "", "name", "words", "completion":
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "sort must be name, words, or completion"})
	}
	ungrouped := boolParam(c, "ungrouped")
	window := dashboardItemWindow{
		collectionID: c.QueryParam("collection"),
		ungrouped:    ungrouped,
		sortField:    sortField,
		dir:          c.QueryParam("dir"),
	}
	window.limit, _ = strconv.Atoi(c.QueryParam("limit"))
	window.offset, _ = strconv.Atoi(c.QueryParam("offset"))
	if window.collectionID != "" && window.ungrouped {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "collection and ungrouped are mutually exclusive"})
	}

	// Check cache first
	cacheKey := dashboardCacheKey(wsID, pid, stream)
	if cached, ok := s.dashboardCache.Load(cacheKey); ok {
		entry := cached.(*dashboardCacheEntry)
		if time.Now().Before(entry.expiresAt) {
			return c.JSON(http.StatusOK, pageDashboardStats(entry.stats, window))
		}
		s.dashboardCache.Delete(cacheKey)
	}

	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}

	// The cached result carries the ship states and compliance rates of every
	// scope, and each request slices its own page from it.
	stats, err := s.shipDashboardStats(ctx, proj, stream, wsID)
	if err != nil {
		return gateErr(c, err)
	}
	return c.JSON(http.StatusOK, pageDashboardStats(stats, window))
}

// validClientEntryID reports whether a client-chosen entry id has the shape
// the server's own ids have.
func validClientEntryID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// addNamedMemoryEntry stores an entry under the id the client chose. An entry
// the store already holds under that id is answered as it stands when it
// holds the same pair (the same add sent again), and refused when it holds
// other text.
func (s *Server) addNamedMemoryEntry(c *echo.Context, tm memory.Store, entry memory.Entry, req MemoryAddRequest) error {
	ctx := c.Request().Context()
	adder, ok := tm.(interface {
		AddIfAbsent(ctx context.Context, entry memory.Entry) (bool, error)
	})
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this content memory cannot take an entry with a chosen id"})
	}
	created, err := adder.AddIfAbsent(ctx, entry)
	if err != nil {
		return serverErr(c, err)
	}
	stored, ok, err := tm.GetEntry(ctx, entry.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return refuseGone(c, "content-memory entry")
	}
	info := []MemoryEntryInfoResponse{editorEntryToInfo(stored, req.SourceLocale, req.TargetLocale)}
	if err := withMemoryRevisions(ctx, tm, info); err != nil {
		return serverErr(c, err)
	}
	if created {
		return c.JSON(http.StatusCreated, info[0])
	}
	if stored.ProjectID != "" && !s.viewableProjects(c)(stored.ProjectID) {
		return c.JSON(http.StatusConflict, ErrorResponse{
			Code: "memory_entry_id_taken", Error: "this id is taken; add the entry under another id",
		})
	}
	if info[0].Source == req.Source && info[0].Target == req.Target {
		return c.JSON(http.StatusOK, info[0])
	}
	return c.JSON(http.StatusConflict, ChangedResponse{
		Code:    "memory_entry_exists",
		Error:   "a content-memory entry with this id holds other text; the stored entry is attached",
		Current: info[0],
	})
}

// uploadGate is the import gate of an upload by the caller: they may approve
// new wording over an approved translation in the languages they review.
func uploadGate(c *echo.Context) *store.ImportGate {
	return &store.ImportGate{Reviews: func(locale string) bool {
		return allowsLanguage(c, platauth.PermReview, locale)
	}}
}
