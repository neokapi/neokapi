package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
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
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	// A project that has not opted in is answered exactly like one that does not
	// exist, 404, never 403, so the feed reveals nothing about projects that
	// did not choose to publish it.
	if err != nil || proj.Properties[ShipFeedProperty] != "true" {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}
	allowed, err := s.workspaceMayPublishProjects(ctx, proj.WorkspaceID)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	if !allowed {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}
	// Anyone can ask, for any name, so a stream the project does not have is
	// answered before anything is computed for it.
	stream := streamParamWithProject(c, proj)
	switch known, err := s.projectHasStream(ctx, proj, stream); {
	case err != nil:
		return streamUnavailable(c, err)
	case !known:
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "not found"})
	}

	stats, err := s.shipDashboardStats(ctx, proj, stream, proj.WorkspaceID)
	if err != nil {
		return gateErr(c, err)
	}
	feed, err := s.shipFeed(ctx, proj.ID, stream, stats)
	if errors.Is(err, errShipFeedUnknown) {
		c.Response().Header().Set("Retry-After", strconv.Itoa(int(dashboardPendingTTL.Seconds())))
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errShipFeedUnknown.Error()})
	}
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	body, err := json.Marshal(feed)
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
func (s *Server) shipDashboardStats(ctx context.Context, proj *store.Project, stream, wsID string) (*store.TranslationDashboardStats, error) {
	key := dashboardCacheKey(wsID, proj.ID, stream)
	if cached, ok := s.dashboardCache.Load(key); ok {
		entry := cached.(*dashboardCacheEntry)
		if time.Now().Before(entry.expiresAt) {
			return entry.stats, nil
		}
		s.dashboardCache.Delete(key)
	}
	stats, err := s.shipStats(ctx, proj, stream, wsID)
	if err != nil {
		return nil, err
	}
	// A name the project has no stream for is answered as an empty stream and
	// kept nowhere, so asking for names does not fill the cache.
	if known, err := s.projectHasStream(ctx, proj, stream); err != nil || !known {
		return stats, nil //nolint:nilerr // the stats are whole, and only go uncached
	}
	ttl := dashboardCacheTTL
	if slices.ContainsFunc(stats.LocaleStats, func(ls store.LocaleTranslationStats) bool { return ls.CheckPendingBlocks > 0 }) {
		ttl = dashboardPendingTTL
	}
	now := time.Now()
	s.dashboardCache.Store(key, &dashboardCacheEntry{stats: stats, expiresAt: now.Add(ttl)})
	// Past this grace nothing reads an entry, and its stream may be gone.
	s.dropDashboards(func(_ dashboardKey, e *dashboardCacheEntry) bool {
		return now.Sub(e.expiresAt) > loopRollupCacheGrace
	})
	return stats, nil
}

// projectHasStream reports whether a project has a stream of this name. Every
// project has main and its default stream, also where no row says so.
func (s *Server) projectHasStream(ctx context.Context, proj *store.Project, stream string) (bool, error) {
	stream = runStream(stream)
	if stream == mainStream || stream == projectDefaultStream(proj) {
		return true, nil
	}
	_, err := s.ContentStore.GetStream(ctx, proj.ID, stream)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the stream: %w", err)
	}
	return true, nil
}

// shipFeedWait is how long the public manifest goes on with the last finished
// answer for a language a pass is judging. A pass that has not ended by then is
// at fault, and the language is withheld.
const shipFeedWait = 24 * time.Hour

// errShipFeedUnknown is a manifest nothing can be said in yet: translations
// wait for a pass, and no pass has ever finished under a reader's eyes.
var errShipFeedUnknown = errors.New("the translations are being checked")

// shipFeed is a stream's public manifest. Every language is stated as it
// stands, with one exception: a language that is held back only because a pass
// has yet to judge some of its translations. A site must not lose it over that,
// so it keeps the entry the last finished pass left (store.ShipFeedEntry), for
// at most shipFeedWait and never above what its present approvals allow.
func (s *Server) shipFeed(ctx context.Context, projectID, stream string, stats *store.TranslationDashboardStats) (map[string]shipManifestEntry, error) {
	feed := shipManifestFromStats(stats)
	vs, ok := store.ShipVerdicts(s.ContentStore)
	if !ok {
		// A store that keeps no verdicts has every translation judged by now.
		return feed, nil
	}
	last, err := vs.ShipFeed(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	if len(last) == 0 && slices.ContainsFunc(stats.LocaleStats, shipWaiting) {
		return nil, errShipFeedUnknown
	}
	now := time.Now()
	changed := map[string]store.ShipFeedEntry{}
	for _, ls := range stats.LocaleStats {
		kept, known := last[ls.Locale]
		if !shipWaiting(ls) {
			e := store.ShipFeedEntry{State: string(feed[ls.Locale].State), TermsNotGoverned: len(feed[ls.Locale].NotGoverned) > 0}
			if !known || e != kept {
				changed[ls.Locale] = e
			}
			continue
		}
		if !known {
			// No pass has finished with this language, so no site offers it.
			continue
		}
		if kept.WaitingSince.IsZero() {
			kept.WaitingSince = now
			changed[ls.Locale] = kept
		}
		if now.Sub(kept.WaitingSince) > shipFeedWait && kept.State != string(convergence.ShipStateWithheld) {
			slog.ErrorContext(ctx, "ship feed: a language is withheld, because its translations have waited too long to be judged",
				"project", projectID, "stream", stream, "locale", ls.Locale,
				"waiting_since", kept.WaitingSince, "count", ls.CheckPendingBlocks)
			kept.State = string(convergence.ShipStateWithheld)
			changed[ls.Locale] = kept
		}
		feed[ls.Locale] = keptManifestEntry(kept, ls)
	}
	if err := vs.PutShipFeed(ctx, projectID, stream, changed); err != nil {
		return nil, err
	}
	return feed, nil
}

// keptManifestEntry is a kept entry as the manifest states it now. An approval
// withdrawn since is known without a pass, so the language no longer reads as
// approved.
func keptManifestEntry(kept store.ShipFeedEntry, ls store.LocaleTranslationStats) shipManifestEntry {
	e := shipManifestEntry{State: convergence.ShipState(kept.State)}
	if e.State == convergence.ShipStateEstablished && ls.ApprovedBlocks < ls.TotalBlocks {
		e.State = convergence.ShipStateTranslated
	}
	e.Shippable = e.State != convergence.ShipStateWithheld
	if kept.TermsNotGoverned {
		e.NotGoverned = []string{"terms"}
	}
	return e
}

// refreshShipFeed records what the public manifest says of a stream now that a
// pass has ended, for a project that publishes one.
func (s *Server) refreshShipFeed(ctx context.Context, proj *store.Project, stream string) {
	if proj.Properties[ShipFeedProperty] != "true" {
		return
	}
	stats, err := s.shipDashboardStats(ctx, proj, stream, proj.WorkspaceID)
	if err == nil {
		_, err = s.shipFeed(ctx, proj.ID, stream, stats)
	}
	if err != nil && !errors.Is(err, errShipFeedUnknown) {
		slog.WarnContext(ctx, "ship feed: the finished pass was not recorded, and the next read of the manifest records it",
			"project", proj.ID, "stream", stream, "error", err)
	}
}

// shipUndecided reports whether a language's ship state still waits for a pass:
// some of its translations are not judged, so what it ships as is not known.
func shipUndecided(ls store.LocaleTranslationStats) bool {
	return slices.ContainsFunc(ls.ShipGates, func(g store.ShipGateResult) bool {
		return g.Gate == store.ShipGateNameChecks && g.NotChecked
	})
}

// shipWaiting reports whether nothing but that pass holds a language back. One
// with a known failure, a text to translate or a decision that no longer holds
// is held back whatever the pass finds.
func shipWaiting(ls store.LocaleTranslationStats) bool {
	return shipUndecided(ls) && !slices.ContainsFunc(ls.ShipGates, func(g store.ShipGateResult) bool {
		if g.Gate == store.ShipGateNameChecks {
			return g.Actual > 0
		}
		return !g.Met
	})
}

// shipManifestFromStats projects the project-wide per-locale ship states to the
// picker manifest: state is established or translated for a locale that ships
// and withheld otherwise, and shippable is true for the first two.
// not_governed names terminology when the locale's compliance basis leaves it
// out. The project-wide LocaleStats already carry the weakest-scope answer
// (established requires every block established), so this matches the CLI's
// per-collection BuildShipManifest without re-deriving per collection. A
// language held back only by translations that are their source's text ships
// (heldBySameText).
func shipManifestFromStats(stats *store.TranslationDashboardStats) map[string]shipManifestEntry {
	out := make(map[string]shipManifestEntry, len(stats.LocaleStats))
	for _, ls := range stats.LocaleStats {
		entry := shipManifestEntry{State: convergence.ShipStateWithheld}
		switch {
		case ls.ShipState == store.ShipStateEstablished:
			entry.Shippable, entry.State = true, convergence.ShipStateEstablished
		case ls.ShipState == store.ShipStateTranslated, heldBySameText(ls):
			entry.Shippable, entry.State = true, convergence.ShipStateTranslated
		}
		if ls.ComplianceBasis != "" && !ls.ComplianceBasis.GovernsTerms() {
			entry.NotGoverned = []string{"terms"}
		}
		out[ls.Locale] = entry
	}
	return out
}

// heldBySameText reports whether a language is held back only by translations
// that are their source's text. A site shows the same words for one of them
// with the language as without it, so the public manifest offers the language.
// Everywhere else these translations wait for a person, and the language is
// pending.
func heldBySameText(ls store.LocaleTranslationStats) bool {
	held := false
	for _, g := range ls.ShipGates {
		if g.Met {
			continue
		}
		if g.Gate != store.ShipGateNameChecks || g.NotChecked || g.Actual != ls.SameTextBlocks {
			return false
		}
		held = true
	}
	return held
}

// shipETag is a strong validator over the manifest body, a truncated SHA-256,
// enough to distinguish any two manifests a picker would revalidate against.
func shipETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
