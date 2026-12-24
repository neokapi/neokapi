package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
)

// maxDeliveryBody bounds one delivery request: the files travel in it,
// base64 encoded.
const maxDeliveryBody = 64 << 20

// A delivery runs off the request that carried it, so a large one is never
// cut short by a proxy's timeout on the request.
const (
	// deliveryTimeout bounds one delivery's work against the forge.
	deliveryTimeout = 30 * time.Minute
	// defaultDeliveryMax is how many deliveries an instance runs at once
	// when Config.ConnectorDeliveryMax is unset.
	defaultDeliveryMax = 4
	// defaultDeliveryWorkspaceMax is how many of them one workspace may run
	// when Config.ConnectorDeliveryWorkspaceMax is unset.
	defaultDeliveryWorkspaceMax = 2
	// deliveryRetryAfter is what a client is told to wait when every slot
	// is taken.
	deliveryRetryAfter = 30 * time.Second
	// deliveryDrain is the longest shutdown waits for running deliveries
	// before it stops them.
	deliveryDrain = 15 * time.Second
	// deliveryRecord is how long shutdown waits for stopped deliveries to
	// record that they failed.
	deliveryRecord = 3 * time.Second
)

// deliveryReadTimeout bounds reading a delivery's body. A slot is held from
// before the read, so a client that sends slowly gives it up here. A var, so
// a test can shorten it.
var deliveryReadTimeout = 60 * time.Second

// errDeliveryShutdown is the cause a delivery is stopped with when the
// server shuts down before it finishes.
var errDeliveryShutdown = errors.New("the server shut down")

// deliveryPool runs an instance's deliveries: a fixed number of slots, each
// holding one delivery's files, of which one workspace may hold only some,
// and a context shutdown cancels.
type deliveryPool struct {
	once sync.Once
	ctx  context.Context
	stop context.CancelCauseFunc
	wg   sync.WaitGroup

	mu   sync.Mutex
	used int
	byWS map[string]int
}

func (p *deliveryPool) init() {
	p.once.Do(func() {
		p.byWS = map[string]int{}
		p.ctx, p.stop = context.WithCancelCause(context.Background())
	})
}

// acquire takes a slot for the workspace. It reports false when the instance
// holds size slots, or the workspace holds perWorkspace of them. A size or
// perWorkspace of 0 takes the default.
func (p *deliveryPool) acquire(workspaceID string, size, perWorkspace int) bool {
	p.init()
	if size <= 0 {
		size = defaultDeliveryMax
	}
	if perWorkspace <= 0 {
		perWorkspace = defaultDeliveryWorkspaceMax
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used >= size || p.byWS[workspaceID] >= perWorkspace {
		return false
	}
	p.used++
	p.byWS[workspaceID]++
	return true
}

// release frees the workspace's slot.
func (p *deliveryPool) release(workspaceID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.used--
	if p.byWS[workspaceID]--; p.byWS[workspaceID] <= 0 {
		delete(p.byWS, workspaceID)
	}
}

// run runs fn on the slot acquire took for the workspace, and frees it when
// fn returns.
func (p *deliveryPool) run(workspaceID string, fn func(ctx context.Context)) {
	p.wg.Go(func() {
		defer p.release(workspaceID)
		_ = observe.Contain(p.ctx, "connector delivery", func() error {
			fn(p.ctx)
			return nil
		})
	})
}

// Wait waits for every delivery the pool runs to end.
func (p *deliveryPool) Wait() { p.wg.Wait() }

// DeliveryRequest is the body of POST /:ws/connectors/:id/deliveries.
type DeliveryRequest struct {
	// Base is the commit of the connector's tracked branch the files were
	// made against.
	Base    string          `json:"base"`
	Message string          `json:"message"`
	Title   string          `json:"title"`
	Body    string          `json:"body"`
	Files   []DeliveredFile `json:"files"`
}

// DeliveredFile is one file of a delivery.
type DeliveredFile struct {
	Path string `json:"path"`
	// Content is the file's bytes, base64 encoded in JSON.
	Content []byte `json:"content"`
	Mode    string `json:"mode,omitempty"`
	Delete  bool   `json:"delete,omitempty"`
}

// DeliveryStatus is what POST and GET /:ws/connectors/:id/deliveries answer
// about one delivery.
type DeliveryStatus struct {
	ID string `json:"id"`
	// State is running, done or failed.
	State string `json:"state"`
	// Files is how many files the delivery carries, and Written how many of
	// them are written to the forge so far.
	Files   int `json:"files"`
	Written int `json:"written"`
	// Outcome, once done, is opened, updated or unchanged.
	Outcome string    `json:"outcome,omitempty"`
	Commit  string    `json:"commit,omitempty"`
	PR      *forge.PR `json:"pull_request,omitempty"`
	Error   string    `json:"error,omitempty"`
	// Refused marks a failure caused by what the delivery asked, such as a
	// base commit the tracked branch does not hold.
	Refused bool `json:"refused,omitempty"`
}

func deliveryStatus(d bstore.ConnectorDelivery, now time.Time) DeliveryStatus {
	st := DeliveryStatus{
		ID: d.ID, State: d.State, Files: d.Files, Written: d.Written,
		Outcome: d.Outcome, Commit: d.Commit, Error: d.Error, Refused: d.Refused,
	}
	if d.PRURL != "" {
		st.PR = &forge.PR{Number: d.PRNumber, URL: d.PRURL, Opened: d.Outcome == string(connector.DeliveryOpened)}
	}
	if d.State == bstore.DeliveryRunning && now.Sub(d.UpdatedAt) > bstore.DeliveryStale {
		st.State = bstore.DeliveryFailed
		st.Error = bstore.DeliveryAbandoned
	}
	return st
}

// HandleDeliverFiles accepts files a client produced for delivery through a
// forge connector: POST /:ws/connectors/:id/deliveries. An invalid request
// is answered 400. Otherwise the answer is 202 with the delivery's id, and
// the connector commits the files on its delivery branch, based on the commit
// they were made against, and keeps one pull request open against the
// tracked branch. The client polls GET /:ws/connectors/:id/deliveries/:delivery.
// With `auth: app`, the commit and pull request are the GitHub App's, so the
// repository's workflows run on it.
//
// A connector runs one delivery at a time: while one is running, the answer
// is 409 with its id, for the client to poll. An instance runs
// Config.ConnectorDeliveryMax deliveries at once, and one workspace
// Config.ConnectorDeliveryWorkspaceMax of them; past either, the answer is
// 503 with Retry-After, before the body is read. A body not read within
// deliveryReadTimeout is answered 408, and its slot freed.
func (s *Server) HandleDeliverFiles(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.Services == nil || s.Services.Connector == nil || s.ConnectorDeliveries == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	wsID, _ := c.Get("workspace_id").(string)
	// Asked before the body is read and a slot is taken: the delivery writes
	// to the repository of the project the connector belongs to.
	if err := s.connectorInView(c, wsID, connectorIDParam(c), "connector not found"); err != nil {
		return err
	}
	conn, err := s.Services.Connector.Connector(c.Request().Context(), wsID, connectorIDParam(c))
	if refused := s.connectorRefusal(c, err); refused != nil {
		return refused
	}
	if errors.Is(err, service.ErrConnectorNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "connector not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	fc, ok := conn.(connector.FileDeliverer)
	if !ok {
		return apiErr(c, http.StatusBadRequest, "only a forge connector delivers files")
	}
	if !s.deliveries.acquire(wsID, s.Config.ConnectorDeliveryMax, s.Config.ConnectorDeliveryWorkspaceMax) {
		c.Response().Header().Set("Retry-After", strconv.Itoa(int(deliveryRetryAfter.Seconds())))
		return apiErr(c, http.StatusServiceUnavailable, "the server is running as many deliveries as it takes for this workspace; try again shortly")
	}
	started := false
	defer func() {
		if !started {
			s.deliveries.release(wsID)
		}
	}()
	req, err := readDelivery(c, deliveryReadTimeout)
	if errors.Is(err, errDeliveryReadTimeout) {
		return apiErr(c, http.StatusRequestTimeout, "the delivery's body did not arrive in time")
	}
	if err != nil {
		return apiErr(c, http.StatusBadRequest, "the body is not a delivery: "+err.Error())
	}

	files := make([]forge.FileChange, len(req.Files))
	for i, f := range req.Files {
		files[i] = forge.FileChange{Path: f.Path, Content: f.Content, Mode: f.Mode, Delete: f.Delete}
	}
	d := connector.FileDelivery{
		BaseSHA: req.Base, Files: files, Message: req.Message, Title: req.Title, Body: req.Body,
	}
	if err := fc.CheckDelivery(d); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	row := bstore.ConnectorDelivery{ID: id.New(), WorkspaceID: wsID, ConnectorID: fc.ID(), Files: len(files)}
	if err := s.ConnectorDeliveries.Start(ctx, row); err != nil {
		if running, ok := errors.AsType[*bstore.DeliveryRunningError](err); ok {
			c.Response().Header().Set(echo.HeaderLocation, c.Request().URL.Path+"/"+running.ID)
			return c.JSON(http.StatusConflict, map[string]string{
				"error": "the connector is running another delivery; poll it for its result", "delivery": running.ID,
			})
		}
		slog.ErrorContext(ctx, "forge delivery: not recorded", "connector", fc.ID(), "error", err)
		return apiErr(c, http.StatusInternalServerError, "could not record the delivery")
	}
	started = true
	s.deliveries.run(wsID, func(pool context.Context) {
		s.runDelivery(pool, fc, row, d)
	})
	c.Response().Header().Set(echo.HeaderLocation, c.Request().URL.Path+"/"+row.ID)
	return c.JSON(http.StatusAccepted, DeliveryStatus{ID: row.ID, State: bstore.DeliveryRunning, Files: row.Files})
}

// errDeliveryReadTimeout is returned by readDelivery when the body did not
// arrive within its time.
var errDeliveryReadTimeout = errors.New("the delivery's body did not arrive in time")

// readDelivery decodes the request's delivery, giving the client until
// timeout to send it. The connection's read deadline stops a slow read on a
// real connection; the decode runs aside, so the handler answers at the
// deadline even where the deadline cannot be set.
func readDelivery(c *echo.Context, timeout time.Duration) (DeliveryRequest, error) {
	// A writer that cannot take a read deadline, such as a test recorder,
	// relies on the timer below alone.
	_ = http.NewResponseController(c.Response()).SetReadDeadline(time.Now().Add(timeout))
	type decoded struct {
		req DeliveryRequest
		err error
	}
	done := make(chan decoded, 1)
	body := c.Request().Body
	go func() {
		var d decoded
		d.err = json.NewDecoder(io.LimitReader(body, maxDeliveryBody+1)).Decode(&d.req)
		done <- d
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case d := <-done:
		return d.req, d.err
	case <-timer.C:
		return DeliveryRequest{}, errDeliveryReadTimeout
	}
}

// runDelivery delivers the files and records how it went, for the client
// polling for it.
func (s *Server) runDelivery(ctx context.Context, fc connector.FileDeliverer, row bstore.ConnectorDelivery, d connector.FileDelivery) {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	d.Progress = func(written, _ int) {
		row.Written = written
		if err := s.ConnectorDeliveries.Progress(ctx, row.ID, written); err != nil {
			slog.WarnContext(ctx, "forge delivery: progress not recorded", "delivery", row.ID, "error", err)
		}
	}
	res, err := fc.DeliverFiles(ctx, d)
	// The result is recorded even when the delivery ran out of time or the
	// server stopped it.
	rctx := context.WithoutCancel(ctx)
	switch {
	case err != nil && errors.Is(context.Cause(ctx), errDeliveryShutdown):
		slog.WarnContext(rctx, "forge delivery stopped by shutdown", "connector", fc.ID(), "delivery", row.ID)
		row.State, row.Error, row.Commit = bstore.DeliveryFailed, bstore.DeliveryAbandoned, res.Commit
	case errors.Is(err, connector.ErrDeliveryRefused):
		row.State, row.Error, row.Refused = bstore.DeliveryFailed, err.Error(), true
	case err != nil:
		s.setConnectorLastError(rctx, row.WorkspaceID, fc.ID(), err)
		slog.ErrorContext(rctx, "forge delivery failed", "connector", fc.ID(), "delivery", row.ID, "error", err)
		row.State, row.Error, row.Commit = bstore.DeliveryFailed, err.Error(), res.Commit
	default:
		s.touchConnectorLastSync(rctx, row.WorkspaceID, fc.ID())
		row.State, row.Outcome, row.Commit, row.Written = bstore.DeliveryDone, string(res.Outcome), res.Commit, row.Files
		if res.PR != nil {
			row.PRNumber, row.PRURL = res.PR.Number, res.PR.URL
		}
	}
	if err := s.ConnectorDeliveries.Finish(rctx, row); err != nil {
		slog.ErrorContext(rctx, "forge delivery: result not recorded", "delivery", row.ID, "state", row.State, "error", err)
	}
}

// HandleDeliveryStatus answers how a delivery is going:
// GET /:ws/connectors/:id/deliveries/:delivery.
func (s *Server) HandleDeliveryStatus(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ConnectorDeliveries == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	wsID, _ := c.Get("workspace_id").(string)
	// A delivery names the project's pull request and says what went wrong
	// with its repository.
	if err := s.connectorInView(c, wsID, connectorIDParam(c), "delivery not found"); err != nil {
		return err
	}
	if err := s.connectorUse(c.Request().Context(), wsID, connectorIDParam(c), ""); err != nil {
		if refused := s.connectorRefusal(c, err); refused != nil {
			return refused
		}
		return serverErr(c, err)
	}
	d, err := s.ConnectorDeliveries.Get(c.Request().Context(), wsID, connectorIDParam(c), c.Param("delivery"))
	if errors.Is(err, bstore.ErrConnectorDeliveryNotFound) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "delivery not found"})
	}
	if err != nil {
		return apiErr(c, http.StatusInternalServerError, "could not read the delivery")
	}
	return c.JSON(http.StatusOK, deliveryStatus(d, time.Now()))
}

// awaitDeliveries lets the deliveries this instance is running finish, for up
// to deliveryDrain and within ctx's budget. It then stops the rest, which
// record that they failed with an error asking for the files again, and waits
// deliveryRecord for those records. A delivery that cannot record even then
// reads as failed once its row goes stale.
func (s *Server) awaitDeliveries(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.deliveries.Wait()
	}()
	drain := deliveryDrain
	if dl, ok := ctx.Deadline(); ok {
		drain = min(drain, time.Until(dl)-deliveryRecord)
	}
	select {
	case <-done:
		return
	case <-time.After(max(drain, 0)):
	case <-ctx.Done():
	}
	slog.Warn("shutdown: stopping connector deliveries still running")
	s.deliveries.init()
	s.deliveries.stop(errDeliveryShutdown)
	select {
	case <-done:
	case <-time.After(deliveryRecord):
		slog.Warn("shutdown: connector deliveries did not record that they stopped")
	}
}
