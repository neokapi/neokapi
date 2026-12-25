package server

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// The workspace voice compliance rollup lists how compliant every project is. It
// reads the last state recorded of each project's default stream and the days
// before it (voiceStates), so it judges and adds up nothing itself.

const (
	defaultRollupLimit = 50
	maxRollupLimit     = 200
)

// The states of a rollup row that names no profile although one is bound
// (VoiceRollupEntry.VoiceState).
const (
	voiceUnread   = "unread"
	voiceUnusable = "unusable"
)

// VoiceRollupEntry is one project's row in the workspace voice compliance
// rollup. Overall and LastScoredAt are nil when the project has never been
// scored; the effective ProfileID/Name come from the voice resolution
// ladder (#1268), so a project inherits the workspace default when it carries no
// binding of its own. ScoredBlocks counts translations: a block with two of them
// counts twice.
type VoiceRollupEntry struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	ProfileID   string `json:"profile_id,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
	// VoiceState says why the row names no profile: "unread" when the voice
	// could not be read just now, and "unusable" when one is bound that cannot
	// be used (voicescope.LeftOut). It is empty when the row names the profile,
	// and when none is bound.
	VoiceState   string                       `json:"voice_state,omitempty"`
	Overall      *int                         `json:"overall"`
	Dimensions   []coreprofile.DimensionScore `json:"dimensions,omitempty"`
	Trend        string                       `json:"trend"` // "up" | "down" | "flat" | "" (no history)
	Drift        *coreprofile.DriftResult     `json:"drift,omitempty"`
	ScoredBlocks int                          `json:"scored_blocks"`
	LastScoredAt *time.Time                   `json:"last_scored_at"`
}

// VoiceRollupResponse is the workspace-level voice compliance rollup: one entry
// per project in the requested page, plus the pagination envelope so a client
// can page through a workspace with many projects.
type VoiceRollupResponse struct {
	Projects []VoiceRollupEntry `json:"projects"`
	Total    int                `json:"total"`
	Limit    int                `json:"limit"`
	Offset   int                `json:"offset"`
}

// HandleGetVoiceRollup returns the workspace-wide voice compliance rollup:
// for every project of the workspace in view, its effective bound profile, latest
// overall score, per-dimension scores, score-trend direction, drift flag, and
// when that was recorded. The projects are ordered by name and paginated (?limit,?offset). Drift-window
// settings come from the shared drift query params (?recent_days,?min_score,
// ?drop_points,?days). It answers for the projects the caller may view.
func (s *Server) HandleGetVoiceRollup(c *echo.Context) error {
	if s.VoiceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice not configured"})
	}
	if s.Services == nil || s.Services.Project == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "store not configured"})
	}

	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()
	limit, offset := rollupPageParams(c)
	cfg, days := driftConfigFromQuery(c)

	listed, err := s.Services.Project.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}

	// Order by name so the page is stable across requests (ID breaks ties for
	// duplicate names).
	wsProjects, err := s.projectsInView(c, listed)
	if err != nil {
		return err
	}
	sort.SliceStable(wsProjects, func(i, j int) bool {
		if wsProjects[i].Name != wsProjects[j].Name {
			return wsProjects[i].Name < wsProjects[j].Name
		}
		return wsProjects[i].ID < wsProjects[j].ID
	})
	total := len(wsProjects)
	page := paginateProjects(wsProjects, offset, limit)

	// Resolution-ladder inputs: the workspace default rung and the org-scope
	// reads. Both are optional — a missing rung is simply skipped.
	var wd voicescope.WorkspaceDefault
	if s.AuthStore != nil {
		wd = &mcpWorkspaceDefaultAdapter{auth: s.AuthStore}
	}
	var cs voicescope.ScopeStore
	if s.ContentStore != nil {
		cs = s.ContentStore
	}

	states, err := s.voiceStates(ctx, page, min(days, maxVoiceTrendDays))
	if err != nil {
		return serverErr(c, err)
	}
	entries := make([]VoiceRollupEntry, 0, len(page))
	for _, p := range page {
		entries = append(entries, s.voiceRollupEntry(ctx, p, wsID, cs, wd, states[p.ID], cfg))
	}

	return c.JSON(http.StatusOK, VoiceRollupResponse{
		Projects: entries,
		Total:    total,
		Limit:    limit,
		Offset:   offset,
	})
}

// voiceRollupEntry builds one project's rollup row: the effective profile
// (resolution ladder), the averages of the last recorded state, and the trend
// and drift of the recorded days. A voice that cannot be read leaves the row on
// the board, which says so (VoiceState).
func (s *Server) voiceRollupEntry(
	ctx context.Context,
	p *store.Project,
	wsID string,
	cs voicescope.ScopeStore,
	wd voicescope.WorkspaceDefault,
	states []store.VoiceDay,
	cfg coreprofile.DriftConfig,
) VoiceRollupEntry {
	entry := VoiceRollupEntry{ProjectID: p.ID, ProjectName: p.Name}

	// Effective bound profile via the resolution ladder (collection → stream →
	// project → workspace default).
	profile, err := voicescope.Resolve(ctx, cs, wd, s.VoiceStore, voicescope.Scope{
		ProjectID:   p.ID,
		Project:     p,
		WorkspaceID: wsID,
	})
	switch {
	case err != nil && voicescope.LeftOut(err, "") != "":
		entry.VoiceState = voiceUnusable
	case err != nil:
		slog.WarnContext(ctx, "voice rollup: the project's voice was not read", "project", p.ID, "error", err)
		entry.VoiceState = voiceUnread
	case profile != nil:
		entry.ProfileID = profile.ID
		entry.ProfileName = profile.Name
	}

	last := lastVoiceState(states)
	if sum := voiceTotal(last); sum.Texts > 0 {
		entry.Overall = sum.Overall()
		entry.Dimensions = sum.Dimensions()
		entry.ScoredBlocks = sum.Texts
		entry.LastScoredAt = countedAt(last)
	}
	if trend := voiceTrend(states); len(trend) > 0 {
		drift := voiceDrift(trend, cfg)
		entry.Drift = &drift
		entry.Trend = rollupTrend(drift)
	}
	return entry
}

// rollupPageParams reads limit/offset from the query, clamping limit to a sane
// range so a single call can't fan out unboundedly across a large workspace.
func rollupPageParams(c *echo.Context) (limit, offset int) {
	limit, offset = defaultRollupLimit, 0
	if v := c.QueryParam("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > maxRollupLimit {
		limit = maxRollupLimit
	}
	if v := c.QueryParam("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	return limit, offset
}

// paginateProjects returns the [offset, offset+limit) window of projects,
// clamped to the slice bounds.
func paginateProjects(projects []*store.Project, offset, limit int) []*store.Project {
	if offset >= len(projects) {
		return nil
	}
	end := min(offset+limit, len(projects))
	return projects[offset:end]
}

// rollupTrend maps a drift analysis to a coarse trend direction for the matrix:
// the recent window rising a point or more above the baseline reads as "up",
// falling a point or more as "down", otherwise "flat". No recent activity is
// "flat" (nothing moved), and no history at all is "" (unknown), handled by the
// caller.
func rollupTrend(d coreprofile.DriftResult) string {
	if d.RecentCount == 0 {
		return "flat"
	}
	switch diff := d.RecentAvg - d.BaselineAvg; {
	case diff >= 1.0:
		return "up"
	case diff <= -1.0:
		return "down"
	default:
		return "flat"
	}
}
