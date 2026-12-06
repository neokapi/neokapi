package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// ShipFeedProperty is the project property that opts a project into the public
// ship-status feed. Absent, or anything but "true", keeps the feed off: a public
// feed is a disclosure the project owner turns on deliberately, so the default
// is always closed.
const ShipFeedProperty = "ship_feed_public"

// shipFeedCacheMaxAge is how long a picker or a CDN may reuse a ship manifest
// before revalidating. Short by design: the feed tracks translation progress,
// which moves as a loop runs, and the ETag makes revalidation a cheap 304.
const shipFeedCacheMaxAge = 60 * time.Second

// shipManifestEntry is one locale's standing in the public feed, the same
// shape the CLI's ship.json carries (host.ShipEntry) and the
// @neokapi/i18n-react picker consumes: shippable (safe to offer) and the ship
// state (established carries no AI badge).
type shipManifestEntry struct {
	Shippable bool `json:"shippable"`
	// State is the locale's ship state in the vocabulary ship.json uses
	// (host.ShipEntry.State): established, translated or withheld. The server
	// holds every locale to the bar store.DeriveShipState applies, so no
	// locale here is not_gated.
	State convergence.ShipState `json:"state"`
	// NotGoverned names the dimensions that govern nothing in the locale
	// ("terms"), as host.ShipEntry does, so a picker never reads an ungoverned
	// locale as a governed one.
	NotGoverned []string `json:"not_governed,omitempty"`
}

// workspaceMayPublishProjects reports whether the workspace may expose its
// projects publicly. A workspace with no record may not; an error is a store
// that could not answer.
func (s *Server) workspaceMayPublishProjects(ctx context.Context, workspaceID string) (bool, error) {
	if s.AuthStore == nil {
		return false, errors.New("workspace store unavailable")
	}
	ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return ws != nil && ws.Type == platauth.WorkspaceTypeTeam, nil
}

// HandlePublicShipManifest serves a project's per-locale ship manifest over a
// public, cacheable URL, the hosted twin of `kapi status --ship --emit
// ship.json`. The body is byte-shape-identical to that file (locale →
// {shippable, state}), so @neokapi/i18n-react's loadShipStatus consumes it
// unchanged by pointing at this URL instead of a bundled file. No auth: a
// language picker on a public site must be able to read it. Off unless the
// project opts in via ShipFeedProperty.
func (s *Server) HandlePublicShipManifest(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	ctx := c.Request().Context()
	pid := projectParam(c)

	proj, err := s.ContentStore.GetProject(ctx, pid)
	// A project that has not opted in is answered exactly like one that does not
	// exist, 404, never 403, so the feed reveals nothing about projects that
	// did not choose to publish it.
	if err != nil || proj == nil || proj.Properties[ShipFeedProperty] != "true" {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}
	allowed, err := s.workspaceMayPublishProjects(ctx, proj.WorkspaceID)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	if !allowed {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}
	stream := streamParamWithProject(c, proj)

	stats, err := s.shipDashboardStats(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	body, err := json.Marshal(shipManifestFromStats(stats))
	if err != nil {
		return serverErr(c, err)
	}

	etag := shipETag(body)
	h := c.Response().Header()
	h.Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(shipFeedCacheMaxAge.Seconds())))
	h.Set("ETag", etag)
	if c.Request().Header.Get("If-None-Match") == etag {
		return c.NoContent(http.StatusNotModified)
	}
	return c.JSONBlob(http.StatusOK, body)
}

// shipDashboardStats returns the project's ship-state-enriched dashboard stats,
// sharing the authenticated dashboard's cache so an anonymous feed hit does not
// re-run the bounded check pass the dashboard already paid for.
func (s *Server) shipDashboardStats(ctx context.Context, proj *store.Project, stream string) (*store.TranslationDashboardStats, error) {
	key := dashboardCacheKey(proj.WorkspaceID, proj.ID, stream)
	if cached, ok := s.dashboardCache.Load(key); ok {
		entry := cached.(*dashboardCacheEntry)
		if time.Now().Before(entry.expiresAt) {
			return entry.stats, nil
		}
		s.dashboardCache.Delete(key)
	}
	stats, err := editorGetDashboardStats(ctx, s.ContentStore, proj, stream)
	if err != nil {
		return nil, err
	}
	gate := s.resolveTermGate(ctx, proj, stream, proj.WorkspaceID)
	if err := applyShipStates(ctx, s.ContentStore, s.voiceIn(proj.WorkspaceID), proj.ID, stream, gate, stats); err != nil {
		return nil, err
	}
	s.dashboardCache.Store(key, &dashboardCacheEntry{stats: stats, expiresAt: time.Now().Add(dashboardCacheTTL)})
	return stats, nil
}

// shipManifestFromStats projects the project-wide per-locale ship states to the
// picker manifest: state is established or translated for a locale that ships
// and withheld otherwise, and shippable is true for the first two.
// not_governed names terminology when the locale's compliance basis leaves it
// out. The project-wide LocaleStats already carry the weakest-scope answer
// (established requires every block established), so this matches the CLI's
// per-collection BuildShipManifest without re-deriving per collection.
func shipManifestFromStats(stats *store.TranslationDashboardStats) map[string]shipManifestEntry {
	out := make(map[string]shipManifestEntry, len(stats.LocaleStats))
	for _, ls := range stats.LocaleStats {
		entry := shipManifestEntry{State: convergence.ShipStateWithheld}
		switch ls.ShipState {
		case store.ShipStateEstablished:
			entry.Shippable, entry.State = true, convergence.ShipStateEstablished
		case store.ShipStateTranslated:
			entry.Shippable, entry.State = true, convergence.ShipStateTranslated
		}
		if ls.ComplianceBasis != "" && !ls.ComplianceBasis.GovernsTerms() {
			entry.NotGoverned = []string{"terms"}
		}
		out[ls.Locale] = entry
	}
	return out
}

// shipETag is a strong validator over the manifest body, a truncated SHA-256,
// enough to distinguish any two manifests a picker would revalidate against.
func shipETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
