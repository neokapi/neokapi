package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// connectorFeature maps a connector type to the plan feature it requires. Types
// absent from the map are available on every plan. Only entries whose feature is
// actually sold belong here: gating a type nobody advertises would invent a
// paywall, and leaving out one that is advertised gives it away (which is what
// happened to git).
var connectorFeature = map[string]billing.Feature{
	"git":   billing.FeatureConnectorsGit,
	"forge": billing.FeatureConnectorsGit, // the git connector plus PR/MR delivery, the same sold feature
}

// ConnectorAddRequest is the request for adding or updating a connector.
type ConnectorAddRequest struct {
	Type   string            `json:"type"`
	Config map[string]string `json:"config"`
}

// FetchRequest is the request for fetching content from a connector.
type FetchRequest struct {
	ConnectorID string   `json:"connector_id"`
	ProjectID   string   `json:"project_id"`
	Paths       []string `json:"paths,omitempty"`
}

// connectorInfo is the API view of a connector on the listing: identity and
// which config fields are set, never a secret. Config carries the persisted
// config with secret values redacted to "" (the key is kept so a UI can show
// the field is configured).
type connectorInfo struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Name     string             `json:"name"`
	Category venueconn.Category `json:"category"`
	Config   map[string]string  `json:"config,omitempty"`
	// NeedsSecrets lists the config fields whose stored secret does not open
	// with the server's key. The connector does nothing until they are given
	// again.
	NeedsSecrets []string `json:"needs_secrets,omitempty"`
}

// connectorCategory resolves a connector type to its category via the registry.
// Returns "" for an unknown type.
func (s *Server) connectorCategory(connectorType string) venueconn.Category {
	if s.ConnectorReg == nil {
		return ""
	}
	for _, info := range s.ConnectorReg.List() {
		if info.Name == connectorType {
			return info.Category
		}
	}
	return ""
}

// rehydrateConnectors re-instantiates every persisted connector into the live
// ConnectorService at boot, so remote connectors survive a restart. It is
// fail-soft: a connector that no longer instantiates (bad config, retired type)
// or needs its secret again is logged and skipped, never aborting boot. No-op
// when persistence is not wired (the in-memory/desktop path runs connectors
// live-only).
func (s *Server) rehydrateConnectors(ctx context.Context) {
	if s.ConnectorConfigStore == nil || s.Services == nil || s.Services.Connector == nil {
		return
	}
	configs, err := s.ConnectorConfigStore.ListAll(ctx)
	if err != nil {
		slog.Warn("connector rehydration: list failed", "error", err)
		return
	}
	rehydrated := 0
	for _, cfg := range configs {
		if err := cfg.SecretsNeeded(); err != nil {
			slog.Warn("connector rehydration: a connector needs its secret again, because BOWRAIN_SECRETS_KEY does not open the stored one",
				"id", cfg.ID, "type", cfg.Type, "workspace", cfg.WorkspaceID, "fields", cfg.UnreadableSecrets)
			continue
		}
		config := cfg.Config
		if config == nil {
			config = map[string]string{}
		}
		// Pin the persisted id so the live instance stays addressable by the
		// same id after restart, regardless of how the connector derives one.
		config["id"] = cfg.ID
		if _, err := s.Services.Connector.AddConnector(cfg.WorkspaceID, cfg.Type, config); err != nil {
			slog.Warn("connector rehydration: skipped a connector",
				"id", cfg.ID, "type", cfg.Type, "workspace", cfg.WorkspaceID, "error", err)
			continue
		}
		rehydrated++
	}
	if rehydrated > 0 {
		slog.Info("connector rehydration complete", "count", rehydrated)
	}
}

// connectorIDParam returns the :id path parameter percent-decoded. Echo hands
// back the raw matched segment, and connector ids can carry characters the
// client must escape (a WordPress connector id can contain
// ':'), so every handler must unescape before lookups.
func connectorIDParam(c *echo.Context) string {
	raw := c.Param("id")
	if id, err := url.PathUnescape(raw); err == nil {
		return id
	}
	return raw
}

func (s *Server) HandleListActiveConnectors(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	listed, err := s.connectorsInView(c)
	if err != nil {
		return err
	}
	result := []connectorInfo{}

	// When persistence is wired, the persisted set is the source of truth: it
	// carries type + name + redacted config even for connectors not yet touched
	// this process. Without a store (desktop/in-memory), fall back to the live
	// instances.
	if s.ConnectorConfigStore != nil {
		configs, err := s.ConnectorConfigStore.List(c.Request().Context(), wsID)
		if err != nil {
			return serverErr(c, err)
		}
		for _, cfg := range configs {
			if ok, err := listed(cfg.Config["project_id"]); err != nil {
				return serverErr(c, err)
			} else if !ok {
				continue
			}
			result = append(result, connectorInfo{
				ID:           cfg.ID,
				Type:         cfg.Type,
				Name:         cfg.Name,
				Category:     s.connectorCategory(cfg.Type),
				Config:       cfg.Config, // secrets already redacted by the store
				NeedsSecrets: cfg.UnreadableSecrets,
			})
		}
		return c.JSON(http.StatusOK, result)
	}

	for _, conn := range s.Services.Connector.ListActive(wsID) {
		if ok, err := listed(s.Services.Connector.BoundProject(wsID, conn.ID)); err != nil {
			return serverErr(c, err)
		} else if !ok {
			continue
		}
		result = append(result, connectorInfo{
			ID:       conn.ID,
			Name:     conn.Name,
			Category: conn.Category,
		})
	}
	return c.JSON(http.StatusOK, result)
}

func (s *Server) HandleAddConnector(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}

	var req ConnectorAddRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	// Git connectors are a paid feature (AD-018), and the plan matrix has said so
	// since it was written, but nothing enforced it, so a Free workspace could
	// add one. The gate has to live here rather than on the route: every connector
	// type shares this endpoint, and the type only becomes known once the body is
	// bound. It runs before the service check so entitlement never depends on how
	// the server happens to be wired.
	if feature, ok := connectorFeature[req.Type]; ok {
		if err := billing.RequireFeature(c, feature, s.billingGuardEvent()); err != nil {
			return err
		}
	}

	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	wsID, _ := c.Get("workspace_id").(string)
	if err := s.requireConnectorProjects(c, wsID, "", req.Config["project_id"]); err != nil {
		return err
	}
	if err := bstore.CheckAddressLogin(req.Type, req.Config); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireAppRepoOwner(c, wsID, req.Type, req.Config); err != nil {
		return err
	}
	conn, err := s.createConnector(c, wsID, req.Type, req.Config)
	if err != nil {
		return err
	}

	return c.JSON(http.StatusCreated, map[string]string{
		"id":       conn.ID(),
		"name":     conn.Name(),
		"category": string(conn.Category()),
	})
}

// HandleUpdateConnector reconfigures a connector in place. Secret fields follow
// preserve-on-blank semantics: an empty secret in the request keeps the stored
// credential, as long as the connector goes to the same server and the stored
// credential opens with the server's key.
func (s *Server) HandleUpdateConnector(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	if s.ConnectorConfigStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "connector persistence not configured"})
	}

	var req ConnectorAddRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	wsID, _ := c.Get("workspace_id").(string)
	id := connectorIDParam(c)
	if err := s.connectorInView(c, wsID, id, "connector not found"); err != nil {
		return err
	}

	// Load the existing config to learn its type (the request may omit it) and
	// to 404 a missing/cross-tenant id before touching anything.
	existing, err := s.ConnectorConfigStore.Get(c.Request().Context(), wsID, id, bstore.WithRedactedSecrets())
	if err != nil {
		if errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "connector not found"})
		}
		return serverErr(c, err)
	}
	connType := req.Type
	if connType == "" {
		connType = existing.Type
	}

	// The git billing gate applies to updates too. A Free workspace must not be
	// able to reconfigure its way into a git connector.
	if feature, ok := connectorFeature[connType]; ok {
		if err := billing.RequireFeature(c, feature, s.billingGuardEvent()); err != nil {
			return err
		}
	}

	if err := s.requireConnectorProjects(c, wsID, existing.Config["project_id"], req.Config["project_id"]); err != nil {
		return err
	}
	if err := bstore.CheckAddressLogin(connType, req.Config); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireAppRepoOwner(c, wsID, connType, req.Config); err != nil {
		return err
	}

	saved, err := s.updateConnector(c, &bstore.ConnectorConfig{
		ID:          id,
		WorkspaceID: wsID,
		Type:        connType,
		Name:        req.Config["name"],
		Config:      req.Config,
	})
	if err != nil {
		return err
	}

	return c.JSON(http.StatusOK, connectorInfo{
		ID:       saved.ID,
		Type:     saved.Type,
		Name:     saved.Name,
		Category: s.connectorCategory(saved.Type),
		Config:   saved.Config, // secrets redacted by the store
	})
}

func (s *Server) HandleRemoveConnector(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	id := connectorIDParam(c)
	if err := s.connectorInView(c, wsID, id, "connector not found"); err != nil {
		return err
	}
	if err := s.connectorRemoval(c.Request().Context(), wsID, id); err != nil {
		if refused := s.connectorRefusal(c, err); refused != nil {
			return refused
		}
		return serverErr(c, err)
	}

	// With persistence wired, the persisted row is the source of truth: remove
	// the live instance best-effort (it is normally present via rehydration),
	// then delete the row. A missing row is a 404.
	if s.ConnectorConfigStore != nil {
		_ = s.Services.Connector.RemoveConnector(wsID, id)
		if err := s.ConnectorConfigStore.Delete(c.Request().Context(), wsID, id); err != nil {
			if errors.Is(err, bstore.ErrConnectorConfigNotFound) {
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "connector not found"})
			}
			return serverErr(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}

	// Live-only path (desktop/in-memory): the in-memory instance is authoritative.
	if err := s.Services.Connector.RemoveConnector(wsID, id); err != nil {
		return notFoundOr(c, err, "connector", service.ErrConnectorNotFound)
	}
	return c.NoContent(http.StatusNoContent)
}

// connectorIDFromRequest prefers the path :id and falls back to the body's
// connector_id for backward compatibility with the pre-path callers.
func connectorIDFromRequest(c *echo.Context, bodyID string) string {
	if id := connectorIDParam(c); id != "" {
		return id
	}
	return bodyID
}

func (s *Server) HandleFetch(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	var req FetchRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.ProjectID == "" {
		return apiErr(c, http.StatusBadRequest, "project_id is required")
	}

	wsID, _ := c.Get("workspace_id").(string)
	if err := s.authorizeTransferProject(c, wsID, req.ProjectID); err != nil {
		return err
	}
	connID := connectorIDFromRequest(c, req.ConnectorID)
	if err := s.connectorInView(c, wsID, connID, "connector not found"); err != nil {
		return err
	}
	gate := &platstore.ImportGate{}
	items, err := s.Services.Connector.Fetch(platstore.WithImportGate(c.Request().Context(), gate), wsID, connID, req.ProjectID, connector.FetchOptions{
		Paths: req.Paths,
	})
	if refused := s.connectorRefusal(c, err); refused != nil {
		return refused
	}
	if errors.Is(err, service.ErrConnectorNotFound) {
		return s.connectorNotLive(c, wsID, connID)
	}
	if err != nil {
		s.setConnectorLastError(c.Request().Context(), wsID, connID, err)
		return refusedOr(c, http.StatusConflict, err)
	}
	s.touchConnectorLastSync(c.Request().Context(), wsID, connID)

	return c.JSON(http.StatusOK, FetchResponse{ItemsFetched: len(items), NotTaken: gate.Kept()})
}

// HandleConnectorStatus reports one connector's sync state.
//
// The DEFAULT read is cheap. It is all the polling surfaces (the setup
// wizard's 2s import poll, the dashboard delivery panel) consume, since the old
// default ran the live probe and for git/forge that re-runs a clone, so every
// 2s poll paid a full clone (#1362). `?probe=1` opts into the deep probe for
// the explicit "Test"/manual paths. See connectorStatus.
func (s *Server) HandleConnectorStatus(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	connID := connectorIDParam(c)
	probe := boolParam(c, "probe")
	if err := s.connectorInView(c, wsID, connID, "connector not found"); err != nil {
		return err
	}

	status, err := s.connectorStatus(c.Request().Context(), wsID, connID, probe)
	if refused := s.connectorRefusal(c, err); refused != nil {
		return refused
	}
	if err != nil {
		return notFoundOr(c, err, "connector", service.ErrConnectorNotFound)
	}
	return c.JSON(http.StatusOK, status)
}

// maxConnectorStatusBatch bounds one batched status request, so ?ids= cannot
// fan out into an unbounded number of live probes.
const maxConnectorStatusBatch = 100

// ConnectorStatusResponse is a connector's sync state, and how the last
// delivery of its project's translations went. last_delivery is absent before
// the first one. files_not_read is how many files its syncs stored that are not
// read for names and terms until a person starts it, and files_not_translated how
// many files of its first import are not translated until a person starts that.
// Each is absent when there are none.
type ConnectorStatusResponse struct {
	venueconn.SyncStatus
	LastDelivery       *bstore.ConnectorLastDelivery `json:"last_delivery,omitempty"`
	FilesNotRead       int                           `json:"files_not_read,omitempty"`
	FilesNotTranslated int                           `json:"files_not_translated,omitempty"`
}

// ConnectorStatusBatchResponse answers the batched connector-status read.
// `statuses` is keyed by the connector id asked for and carries the same
// element the per-connector route returns; `unknown` names the ids that the
// per-connector route answers with a 404.
type ConnectorStatusBatchResponse struct {
	Statuses map[string]*ConnectorStatusResponse `json:"statuses"`
	Unknown  []string                            `json:"unknown"`
}

// HandleConnectorStatusBatch reports the sync state of many connectors in one
// call: GET /:ws/connectors/status?ids=a,b,c[&probe=1].
//
// A dashboard row per connector otherwise costs a request each, and with
// probe=1 a clone each. The response is keyed by connector id; ?probe applies
// to the whole batch, and the per-connector route stays for a single deep
// probe. A connector that neither the service nor the config store lists, or whose
// project the caller may not view, lands in `unknown` rather than failing the
// batch.
func (s *Server) HandleConnectorStatusBatch(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	ids := csvParam(c, "ids")
	if len(ids) == 0 {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "ids is required"})
	}
	if len(ids) > maxConnectorStatusBatch {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: "too many ids: " + strconv.Itoa(maxConnectorStatusBatch) + " at most",
		})
	}

	wsID, _ := c.Get("workspace_id").(string)
	probe := boolParam(c, "probe")
	ctx := c.Request().Context()

	statuses := make(map[string]*ConnectorStatusResponse, len(ids))
	unknown := []string{}
	visible := s.viewableProjects(c)
	for _, connID := range ids {
		if _, done := statuses[connID]; done {
			continue
		}
		bound, err := s.connectorViewProject(ctx, wsID, connID)
		if err != nil || bound != "" && !visible(bound) {
			unknown = append(unknown, connID)
			continue
		}
		status, err := s.connectorStatus(ctx, wsID, connID, probe)
		if err != nil {
			unknown = append(unknown, connID)
			continue
		}
		statuses[connID] = status
	}

	return c.JSON(http.StatusOK, ConnectorStatusBatchResponse{Statuses: statuses, Unknown: unknown})
}

// connectorStatus resolves one connector's sync state, cheap or probed.
//
// The cheap read is the stored row's last-sync time and recorded last ingest
// error, no connector I/O. probe opts into the live Status() call (item counts,
// pending pull/push, remote reachability). Deployments without a config store
// (desktop/in-memory) always probe: there is no stored row to read.
//
// A failed live probe degrades to the stored state rather than erroring: a
// git/forge probe re-runs the same clone the ingest does, so a broken import
// would otherwise 404 every poll and the recorded last_error (with the failed
// import behind it) would never reach the client. An error is returned only
// when the probe failed AND no stored row exists. A connector that needs its
// secret again is not live, so its stored state is the whole answer.
func (s *Server) connectorStatus(ctx context.Context, wsID, connID string, probe bool) (*ConnectorStatusResponse, error) {
	var cfg *bstore.ConnectorConfig
	if s.ConnectorConfigStore != nil {
		if got, cfgErr := s.ConnectorConfigStore.Get(ctx, wsID, connID, bstore.WithRedactedSecrets()); cfgErr == nil {
			cfg = &got
		}
	}
	status, err := s.connectorSyncState(ctx, wsID, connID, cfg, probe)
	if err == nil && cfg != nil {
		status.FilesNotRead = s.filesLeftOut(ctx, *cfg)
		status.FilesNotTranslated = s.filesNotTranslated(ctx, *cfg)
	}
	return status, err
}

// connectorSyncState is connectorStatus without the files that wait for a person.
// cfg is the connector's stored row, or nil without one.
func (s *Server) connectorSyncState(ctx context.Context, wsID, connID string, cfg *bstore.ConnectorConfig, probe bool) (*ConnectorStatusResponse, error) {
	if cfg != nil && (!probe || cfg.SecretsNeeded() != nil) {
		return storedConnectorStatus(connID, cfg), nil
	}

	status, statusErr := s.Services.Connector.ConnectorStatus(ctx, wsID, connID)
	if cfg != nil && (errors.Is(statusErr, errConnectorProject) || errors.Is(statusErr, errConnectorPermissions)) {
		// The connector was not asked, so the answer is the stored state
		// every member sees, and the refusal is no sync error.
		return storedConnectorStatus(connID, cfg), nil
	}
	if statusErr != nil {
		if cfg == nil {
			return nil, statusErr
		}
		degraded := storedConnectorStatus(connID, cfg)
		if msg := statusErr.Error(); cfg.LastError != msg {
			degraded.Errors = append(degraded.Errors, msg)
		}
		return degraded, nil
	}

	// Replace the connector's own (fabricated) LastSync with the authoritative
	// stored timestamp: the real time of the last successful fetch or delivery, or a
	// zero value the client renders as "never synced" until the first sync. A
	// recorded sync failure (e.g. a background ingest that failed) joins the
	// reported errors so the panel and setup page can surface it.
	answer := &ConnectorStatusResponse{SyncStatus: *status}
	if cfg != nil {
		answer.LastSync = cfg.LastSyncAt
		if cfg.LastError != "" {
			answer.Errors = append(answer.Errors, cfg.LastError)
		}
		answer.LastDelivery = boundDelivery(cfg)
	}
	return answer, nil
}

// storedConnectorStatus projects a stored connector row onto a sync status: the
// authoritative last-sync time plus whatever the last ingest and the last
// delivery recorded, and that it needs its secret again when it does.
func storedConnectorStatus(connID string, cfg *bstore.ConnectorConfig) *ConnectorStatusResponse {
	status := &ConnectorStatusResponse{
		ConnectorID:  connID,
		LastSync:     cfg.LastSyncAt,
		LastDelivery: boundDelivery(cfg),
	}
	if err := cfg.SecretsNeeded(); err != nil {
		status.Errors = append(status.Errors, err.Error())
	}
	if cfg.LastError != "" {
		status.Errors = append(status.Errors, cfg.LastError)
	}
	return status
}

// boundDelivery is the connector's last delivery when it was one of the project
// the connector is bound to. It names files of the project it was made for, and
// the status is shown to whoever may view the project bound now.
func boundDelivery(cfg *bstore.ConnectorConfig) *bstore.ConnectorLastDelivery {
	if d := cfg.LastDelivery; d != nil && d.ProjectID == cfg.Config["project_id"] {
		return d
	}
	return nil
}

// touchConnectorLastSync records a successful sync time for a connector (and
// clears any recorded last error), best effort: a nil store (standalone) or a
// missing row must never fail the sync that just succeeded, so errors are
// logged and swallowed.
func (s *Server) touchConnectorLastSync(ctx context.Context, wsID, connID string) {
	if s.ConnectorConfigStore == nil {
		return
	}
	if err := s.ConnectorConfigStore.TouchLastSync(ctx, wsID, connID, time.Now().UTC()); err != nil {
		slog.WarnContext(ctx, "record connector last-sync", "connector", connID, "error", err)
	}
}

// setConnectorImported is touchConnectorLastSync for a fetch of all content of
// the connector.
func (s *Server) setConnectorImported(ctx context.Context, wsID, connID string) {
	if s.ConnectorConfigStore == nil {
		return
	}
	if err := s.ConnectorConfigStore.SetImported(ctx, wsID, connID, time.Now().UTC()); err != nil {
		slog.WarnContext(ctx, "record connector import", "connector", connID, "error", err)
	}
}

// setConnectorLastError records a failed sync on the connector row, best
// effort: a nil store or a missing row must never mask the original failure,
// so errors are logged and swallowed. The next successful sync clears it
// (TouchLastSync).
func (s *Server) setConnectorLastError(ctx context.Context, wsID, connID string, syncErr error) {
	if s.ConnectorConfigStore == nil {
		return
	}
	if err := s.ConnectorConfigStore.SetLastError(ctx, wsID, connID, jobs.SyncErrorText(syncErr)); err != nil {
		slog.WarnContext(ctx, "record connector last-error", "connector", connID, "error", err)
	}
}

// maxStatusPaths bounds the files a connector's status names under what its
// last delivery left out.
const maxStatusPaths = 3

// setConnectorLastDelivery records how a delivery of a project's translations
// went, best effort like setConnectorLastError. The names of the files are the
// project's own; a failure's cause goes to the log alone.
func (s *Server) setConnectorLastDelivery(ctx context.Context, cfg bstore.ConnectorConfig, outcome string, report connector.PublishReport) {
	if s.ConnectorConfigStore == nil {
		return
	}
	d := bstore.ConnectorLastDelivery{
		ProjectID:    cfg.Config["project_id"],
		At:           time.Now().UTC().Truncate(time.Second),
		Outcome:      outcome,
		Files:        report.Files,
		LeftOut:      len(report.LeftOut),
		LeftOutPaths: []string{},
	}
	for _, left := range report.LeftOut[:min(len(report.LeftOut), maxStatusPaths)] {
		d.LeftOutPaths = append(d.LeftOutPaths, left.Path)
	}
	if err := s.ConnectorConfigStore.SetLastDelivery(ctx, cfg.WorkspaceID, cfg.ID, d); err != nil {
		slog.WarnContext(ctx, "record connector last delivery", "connector", cfg.ID, "error", err)
	}
}

// contentListResponse wraps the content items so the payload has a stable
// top-level shape ({items: [...]}). Each item is a core/connector ContentItem
// marshaled verbatim; the web UI builds its TS types against that struct.
type contentListResponse struct {
	Items []*connector.ContentItem `json:"items"`
}

// HandleConnectorContent lists the content items a connector exposes, mirroring
// the desktop app's in-process ListContentItems binding (a connector-wide List
// that does not fetch full content into the store). Any member may list a
// connector that belongs to no project. One that belongs to a project reads
// that project's source with the project's credentials, so listing it takes
// the permission on the project (connectorUse).
//
// An optional ?paths= (comma-separated paths or IDs) narrows the result. An
// optional ?project_id= is accepted for request symmetry with fetch but does
// not scope the listing: a connector's content set is connector-wide, not
// per-project.
func (s *Server) HandleConnectorContent(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := s.connectorInView(c, wsID, connectorIDParam(c), "connector not found"); err != nil {
		return err
	}
	items, err := s.Services.Connector.ListContent(c.Request().Context(), wsID, connectorIDParam(c))
	if refused := s.connectorRefusal(c, err); refused != nil {
		return refused
	}
	if err != nil {
		if errors.Is(err, service.ErrConnectorNotFound) {
			return s.connectorNotLive(c, wsID, connectorIDParam(c))
		}
		return serverErr(c, err)
	}
	items = filterContentByPaths(items, c.QueryParam("paths"))
	if items == nil {
		items = []*connector.ContentItem{}
	}
	return c.JSON(http.StatusOK, contentListResponse{Items: items})
}

// filterContentByPaths narrows items to those whose Path or ID appears in the
// comma-separated paths list. An empty list is a no-op (returns items as-is).
func filterContentByPaths(items []*connector.ContentItem, paths string) []*connector.ContentItem {
	if strings.TrimSpace(paths) == "" {
		return items
	}
	want := make(map[string]struct{})
	for p := range strings.SplitSeq(paths, ",") {
		if p = strings.TrimSpace(p); p != "" {
			want[p] = struct{}{}
		}
	}
	if len(want) == 0 {
		return items
	}
	filtered := make([]*connector.ContentItem, 0, len(items))
	for _, it := range items {
		if _, ok := want[it.Path]; ok {
			filtered = append(filtered, it)
			continue
		}
		if _, ok := want[it.ID]; ok {
			filtered = append(filtered, it)
		}
	}
	return filtered
}

// requireAppRepoOwner refuses a forge config with `auth: app` unless the
// GitHub App installation covering its repository is claimed by the calling
// workspace. Such a connector carries no credential of its own: it acts with
// the App's authority on whatever repository it names, so without this check
// a workspace could clone, ingest and open pull requests on another tenant's
// repository. The github/setup bind route checks the same ownership through
// requireInstallationOwner. A refusal answers 404, as that route does, so the
// answer does not say whether the App is installed on someone else's
// repository.
func (s *Server) requireAppRepoOwner(c *echo.Context, wsID, connType string, config map[string]string) error {
	if connType != "forge" || config["auth"] != "app" {
		return nil
	}
	ctx := c.Request().Context()
	notFound := func() error {
		_ = apiErr(c, http.StatusNotFound, "no GitHub App installation of this workspace covers that repository")
		return errAccessDenied
	}
	if s.GitHubApp == nil || s.ForgeInstallationStore == nil || wsID == "" {
		return notFound()
	}
	repo, err := s.GitHubApp.AppRepo(config["repo"])
	if err != nil {
		_ = apiErr(c, http.StatusBadRequest, err.Error())
		return errAccessDenied
	}
	instID, err := s.GitHubApp.InstallationForRepo(ctx, repo.Path)
	if err != nil {
		return notFound()
	}
	owned, err := s.ForgeInstallationStore.OwnedBy(ctx, instID, wsID)
	if err != nil {
		slog.WarnContext(ctx, "installation ownership lookup failed; denying",
			"installation", instID, "path", c.Path(), "error", err)
		return notFound()
	}
	if !owned {
		s.emitAudit(c, auditEvent{
			Type:         platev.EventAuthzDenied,
			ResourceType: "github_installation",
			ResourceID:   strconv.FormatInt(instID, 10),
			Effect:       "deny",
			Data: map[string]string{
				"reason": "cross_workspace_installation",
				"path":   c.Path(),
			},
		})
		return notFound()
	}
	return nil
}

// requireConnectorProjects authorizes a connector write against the projects
// it touches. stored is the project the connector is bound to now ("" on
// create), requested the one the request names ("" when it names none). The
// rule:
//
//   - stored, when set, is authorized, so nobody changes or moves a
//     connector bound to a project they may not manage;
//   - the effective project (requested, else stored) is authorized when it
//     is set and differs from stored, so nobody binds one to such a project.
//
// project_id arrives in the request body, where ProjectAccessMiddleware's
// guard (which reads path parameters) never sees it, so the route's own
// permission context is the workspace's and each project is checked here.
func (s *Server) requireConnectorProjects(c *echo.Context, wsID, stored, requested string) error {
	effective := requested
	if effective == "" {
		effective = stored
	}
	if stored != "" {
		if err := s.authorizeConnectorProject(c, wsID, stored); err != nil {
			return err
		}
	}
	if effective != "" && effective != stored {
		if err := s.authorizeConnectorProject(c, wsID, effective); err != nil {
			return err
		}
	}
	return nil
}

// authorizeConnectorProject lets a connector be bound to project id only when
// the project is in the caller's workspace and the caller may manage
// connectors on it. It fails closed: a project that does not exist or sits in
// another workspace answers 404 (as ProjectAccessMiddleware does, so the
// response does not confirm it exists), a store that cannot answer answers
// 5xx, and a project-level refusal answers 403, as
// HandleBindInstallationRepo does.
func (s *Server) authorizeConnectorProject(c *echo.Context, wsID, id string) error {
	if s.ContentStore == nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, errors.New("project store not configured"))
	}
	p, err := s.ContentStore.GetProject(c.Request().Context(), id)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && (p == nil || p.WorkspaceID != wsID):
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
		return errAccessDenied
	case err != nil:
		return serverErr(c, fmt.Errorf("read the connector's project: %w", err))
	}
	return s.requireOnProject(c, p, platauth.PermManageConnectors)
}

// authorizeTransferProject lets a connector move content to or from the
// project a request body names, where the route's own check does not see it.
// It answers as authorizeConnectorProject does. An empty id names no project.
// The project the connector itself is bound to is judged where the connector
// is used (connectorUse).
func (s *Server) authorizeTransferProject(c *echo.Context, wsID, id string) error {
	if id == "" {
		return nil
	}
	return s.authorizeConnectorProject(c, wsID, id)
}

// FetchResponse is what a fetch stored: how many items, and the translations
// it carried that the project kept its approved translation for
// (store.ImportGate).
type FetchResponse struct {
	ItemsFetched int                         `json:"items_fetched"`
	NotTaken     []platstore.KeptTranslation `json:"not_taken,omitempty"`
}
