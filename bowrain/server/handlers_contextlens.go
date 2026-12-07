package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextnav"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// HandleContextLens answers GET /:ws/:id/context/lens?lens=terms|voices|people|time,
// with group_by, any number of where=<axis>=<value> filters, and for the time
// strip period=day|week, periods and until. It asks the function
// `kapi context map --lens` and the context_lens tool ask locally
// (contextnav.LensSummaryOf). Every read is scoped to the request's workspace
// and project, which the route group has already resolved and gated.
func (s *Server) HandleContextLens(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	lens, err := contextnav.ParseLens(c.QueryParam("lens"))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	req := contextnav.LensRequest{
		Lens: lens, GroupBy: c.QueryParam("group_by"), Period: c.QueryParam("period"),
		Periods: queryInt(c, "periods"), Limit: queryInt(c, "limit"),
	}
	if raw := c.QueryParam("until"); raw != "" {
		until, perr := time.Parse(time.RFC3339, raw)
		if perr != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "until is an RFC 3339 time"})
		}
		req.Until = until
	}
	for _, w := range c.QueryParams()["where"] {
		f, ferr := contextnav.ParseAxisFilter(w)
		if ferr != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: ferr.Error()})
		}
		req.Where = append(req.Where, f)
	}
	src, err := s.navSources(c)
	if err != nil {
		return serverErr(c, err)
	}
	s.attachLensSources(c, &src)
	ans, err := contextnav.LensSummaryOf(c.Request().Context(), src, req)
	if err != nil {
		if _, bad := errors.AsType[*contextnav.RequestError](err); bad {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		}
		return navError(c, err)
	}
	// The ledger names a person by member id; a tile carries the member's
	// name to show.
	if ans.Lens == contextnav.LensPeople {
		wsID, _ := c.Get("workspace_id").(string)
		names := s.feedMemberNames(c.Request().Context(), wsID)
		for i := range ans.Tiles {
			ref := &ans.Tiles[i].Ref
			if ref.Kind == contextnav.KindPerson && ref.ID != "" && ref.Label == "" {
				if name := names(ref.ID); name != "" && name != ref.ID {
					ref.Label = name
				}
			}
		}
	}
	return c.JSON(http.StatusOK, ans)
}

// attachLensSources adds what the lenses and a voice's page read beside the
// navigation sources: the workspace's terms store and voice profiles, and the
// project's pushes from the feed. Each is the request's own workspace's.
func (s *Server) attachLensSources(c *echo.Context, src *contextnav.Sources) {
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	if s.wsStores != nil {
		if tb, err := s.wsStores.getTerms(ctx, c.Param("ws")); err == nil && tb != nil {
			src.Concepts = tb
		}
	}
	if s.VoiceStore != nil && wsID != "" {
		src.Voices = workspaceVoices{store: s.VoiceStore, workspace: wsID}
	}
	if s.ActivityStore != nil {
		src.Pushes = feedPushes{
			store: s.ActivityStore,
			query: bstore.ActivityQuery{
				WorkspaceID:   c.Param("ws"),
				WorkspaceKeys: []string{s.activityWorkspaceID(ctx, c, c.Param("ws"))},
				ProjectID:     c.Param("id"),
				Kinds:         []bstore.FeedKind{bstore.FeedKindPush},
			},
		}
	}
}

// workspaceVoices reads the voice profiles of one workspace only: a name or an
// id another workspace holds answers nothing.
type workspaceVoices struct {
	store     coreprofile.Store
	workspace string
}

func (w workspaceVoices) GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	all, err := w.store.ListProfiles(ctx, w.workspace)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p != nil && p.ID == id {
			return p, nil
		}
	}
	return nil, nil
}

func (w workspaceVoices) ListProfiles(ctx context.Context, _ string) ([]*coreprofile.VoiceProfile, error) {
	return w.store.ListProfiles(ctx, w.workspace)
}

// feedPushes counts the project's pushes per day from its feed, in one grouped
// read (bstore.ActivityStore.CountByDay).
type feedPushes struct {
	store *bstore.ActivityStore
	query bstore.ActivityQuery
}

func (f feedPushes) PushDays(ctx context.Context, since time.Time) ([]contextnav.PushDay, error) {
	q := f.query
	// The feed's since is exclusive; a push at the strip's first instant
	// counts.
	q.Since = since.Add(-time.Nanosecond)
	days, err := f.store.CountByDay(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]contextnav.PushDay, 0, len(days))
	for _, d := range days {
		out = append(out, contextnav.PushDay{Day: d.Day, Pushes: d.Count})
	}
	return out, nil
}
