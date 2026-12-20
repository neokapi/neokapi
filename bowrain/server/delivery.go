package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/delivery"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/host/venue/bundle"
)

// registerDeliveryRoutes wires the delivery bars and the manual publish onto
// the workspace group: /:ws/:id/delivery/...
func (s *Server) registerDeliveryRoutes(g *echo.Group) {
	g.GET("/:id/delivery/bars", s.HandleListDeliveryBars)
	g.PUT("/:id/delivery/bars/:locale", s.HandleSetDeliveryBar)
	g.POST("/:id/delivery/publish", s.HandlePublishContent)
	g.GET("/:id/delivery/opt-in", s.HandleGetDeliveryOptIn)
	g.PUT("/:id/delivery/opt-in", s.HandleSetDeliveryOptIn)
}

// requestContentRevoke asks the worker to take a project's bundles off the
// public delivery bucket. Opting out, leaving public visibility, archiving
// and deleting all stop new publications at once, through the check the
// worker makes on each one; this removes what is already there. The worker
// checks again when it runs, so a project that publishes again by then keeps
// its bundles. workspaceID is the project's, read before any delete, since
// the bundles sit under it.
//
// The request goes on the bus after the change commits: sent before, it could
// reach the worker while the project still publishes, and be skipped.
func (s *Server) requestContentRevoke(c *echo.Context, workspaceID, projectID, reason string) {
	s.publishRevoke(c, platev.Event{ProjectID: projectID, WorkspaceID: workspaceID, Data: map[string]string{"reason": reason}})
}

// requestWorkspaceRevoke asks the worker to take the bundles of every project
// of a deleted workspace off the bucket.
func (s *Server) requestWorkspaceRevoke(c *echo.Context, workspaceID, reason string) {
	s.publishRevoke(c, platev.Event{WorkspaceID: workspaceID, Data: map[string]string{"scope": delivery.ScopeWorkspace, "reason": reason}})
}

func (s *Server) publishRevoke(c *echo.Context, ev platev.Event) {
	if s.EventBus == nil {
		return
	}
	ev.Type = platev.EventContentRevokeRequested
	ev.Source = "server"
	ev.Actor, _ = c.Get("user_id").(string)
	ev.Timestamp = time.Now().UTC()
	s.EventBus.Publish(ev)
}

// deliveryOptInView is whether a project publishes, on the API. Public says
// whether the project's visibility allows it: a project publishes only when
// both are true.
type deliveryOptInView struct {
	Enabled bool       `json:"enabled"`
	Public  bool       `json:"public"`
	SetBy   string     `json:"set_by,omitempty"`
	Reason  string     `json:"reason,omitempty"`
	SetAt   *time.Time `json:"set_at,omitempty"`
}

func (s *Server) deliveryOptInView(c *echo.Context, opt bstore.DeliveryOptIn) error {
	proj, err := s.ContentStore.GetProject(c.Request().Context(), c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	v := deliveryOptInView{Enabled: opt.Enabled, Public: proj.DashboardVisibility == string(platauth.DashboardPublic), SetBy: opt.SetBy, Reason: opt.Reason}
	if !opt.SetAt.IsZero() {
		v.SetAt = &opt.SetAt
	}
	return c.JSON(http.StatusOK, v)
}

// HandleGetDeliveryOptIn answers whether the project publishes its
// translations to the delivery bucket: GET /:ws/:id/delivery/opt-in.
func (s *Server) HandleGetDeliveryOptIn(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.DeliveryBars == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content delivery is not configured"})
	}
	opt, err := s.DeliveryBars.OptIn(c.Request().Context(), c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	return s.deliveryOptInView(c, opt)
}

// setDeliveryOptInRequest is the body of PUT /:ws/:id/delivery/opt-in.
type setDeliveryOptInRequest struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason"`
}

// HandleSetDeliveryOptIn turns publishing on or off for the project: PUT
// /:ws/:id/delivery/opt-in. It is off until a member turns it on.
func (s *Server) HandleSetDeliveryOptIn(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.DeliveryBars == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content delivery is not configured"})
	}
	var req setDeliveryOptInRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()
	if err := s.DeliveryBars.SetOptIn(ctx, c.Param("id"), req.Enabled, actor, req.Reason); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if !req.Enabled {
		wsID, _ := c.Get("workspace_id").(string)
		s.requestContentRevoke(c, wsID, c.Param("id"), "opted out")
	}
	opt, err := s.DeliveryBars.OptIn(ctx, c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	return s.deliveryOptInView(c, opt)
}

// deliveryBarView is one language's delivery bar on the API.
type deliveryBarView struct {
	Locale string     `json:"locale"`
	Bar    bundle.Bar `json:"bar"`
	SetBy  string     `json:"set_by"`
	Reason string     `json:"reason,omitempty"`
	SetAt  *time.Time `json:"set_at,omitempty"`
}

// HandleListDeliveryBars answers the delivery bar in force for each target
// language of the project: GET /:ws/:id/delivery/bars.
func (s *Server) HandleListDeliveryBars(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.DeliveryBars == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "delivery bars are not configured"})
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	var locales []string
	for _, l := range platstore.PublishedLanguages(proj) {
		locales = append(locales, string(l))
	}
	bars, err := s.DeliveryBars.Current(ctx, proj.ID, locales)
	if err != nil {
		return serverErr(c, err)
	}
	out := make([]deliveryBarView, 0, len(bars))
	for _, b := range bars {
		v := deliveryBarView{Locale: b.Locale, Bar: b.Bar, SetBy: b.SetBy, Reason: b.Reason}
		if !b.SetAt.IsZero() {
			v.SetAt = &b.SetAt
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b deliveryBarView) int { return strings.Compare(a.Locale, b.Locale) })
	return c.JSON(http.StatusOK, map[string]any{"bars": out})
}

// setDeliveryBarRequest is the body of PUT /:ws/:id/delivery/bars/:locale.
type setDeliveryBarRequest struct {
	Origins         []string `json:"origins"`
	MinReview       string   `json:"min_review"`
	NoFailingChecks bool     `json:"no_failing_checks"`
	Reason          string   `json:"reason"`
}

// HandleSetDeliveryBar sets the delivery bar of one language of the project.
// The previous bar is kept as history.
func (s *Server) HandleSetDeliveryBar(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.DeliveryBars == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "delivery bars are not configured"})
	}
	var req setDeliveryBarRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	actor, _ := c.Get("user_id").(string)
	bar := bundle.Bar{Origins: req.Origins, MinReview: req.MinReview, NoFailingChecks: req.NoFailingChecks}
	if err := s.DeliveryBars.Set(c.Request().Context(), c.Param("id"), c.Param("locale"), bar, actor, req.Reason); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	bars, err := s.DeliveryBars.Current(c.Request().Context(), c.Param("id"), []string{c.Param("locale")})
	if err != nil {
		return serverErr(c, err)
	}
	b := bars[c.Param("locale")]
	return c.JSON(http.StatusOK, deliveryBarView{Locale: b.Locale, Bar: b.Bar, SetBy: b.SetBy, Reason: b.Reason, SetAt: &b.SetAt})
}

// publishContentRequest is the body of POST /:ws/:id/delivery/publish.
type publishContentRequest struct {
	Stream string `json:"stream"`
}

// HandlePublishContent asks the content publisher to publish the bundle of
// one stream of the project: POST /:ws/:id/delivery/publish. The publisher
// runs in the worker, which alone may write to the delivery bucket, so the
// route answers 202 once the request is on the bus. The worker logs what it
// wrote and moves the stream's latest.json.
func (s *Server) HandlePublishContent(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.EventBus == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "no event bus to reach the publisher on"})
	}
	var req publishContentRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if s.DeliveryBars == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content delivery is not configured"})
	}
	// The worker checks again when it builds the publication, since either
	// can change in between; this answers the member now.
	if s.AuthStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content delivery is not configured"})
	}
	gate := delivery.Publisher{Content: s.ContentStore, Bars: s.DeliveryBars, Workspaces: s.AuthStore}
	if _, err := gate.Publishable(c.Request().Context(), c.Param("id")); err != nil {
		if errors.Is(err, delivery.ErrNotPublishable) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "this project does not publish its translations: the delivery bucket is public, so a project publishes only when it is public and publishing is turned on (PUT .../delivery/opt-in)"})
		}
		return serverErr(c, err)
	}
	actor, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)
	stream := runStream(req.Stream)
	s.EventBus.Publish(platev.Event{
		Type:        platev.EventContentPublishRequested,
		Source:      "server",
		ProjectID:   c.Param("id"),
		WorkspaceID: wsID,
		Actor:       actor,
		Data:        map[string]string{"stream": stream},
		Timestamp:   time.Now().UTC(),
	})
	return c.JSON(http.StatusAccepted, map[string]string{"stream": stream, "state": "requested"})
}
