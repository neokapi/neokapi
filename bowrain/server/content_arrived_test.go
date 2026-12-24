package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/registry"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// These tests cover content that reaches a project without a push: a file a
// person uploads, and what a connector fetches. Neither publishes a completed
// push, so nothing but the marks they make starts the work.

// arrivals is the outage harness with what an upload and a fetch need: the
// format readers, and a connector that hands out page.json.
func arrivals(t *testing.T) *outageHarness {
	h := newOutageHarness(t)
	h.s.FormatRegistry = registry.NewFormatRegistry()
	formats.RegisterAll(h.s.FormatRegistry)
	h.s.wsStores = newWorkspaceStores()

	reg := platconn.NewRegistry()
	reg.Register("site", venueconn.CategoryCMS, func(map[string]string) (platconn.IntegrationConnector, error) {
		return &pageConnector{}, nil
	})
	h.s.Services = &service.Services{Connector: service.NewConnectorService(h.cs, reg)}
	h.s.checkConnectorUse()
	_, err := h.s.Services.Connector.AddConnector("", "site", nil)
	require.NoError(t, err)
	return h
}

// pageConnector fetches one page of two sentences, and an empty one.
type pageConnector struct{ recordingConnector }

func (*pageConnector) ID() string { return "site" }

func (*pageConnector) Fetch(context.Context, platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	return []*platconn.ContentItem{
		{Path: "page.json", Format: "json", Blocks: numberedBlocks("Arrived", 2, -1, "")},
		{Path: "empty.json", Format: "json"},
	}, nil
}

// upload sends guide.json, which holds two sentences, and a file no reader
// takes through an upload handler.
func (h *outageHarness) upload(handler echo.HandlerFunc, projectID string, path echo.PathValues) {
	h.t.Helper()
	body, contentType := multipartFiles(h.t, map[string]string{
		"guide.json": `{"one": "Arrived sentence one", "two": "Arrived sentence two"}`,
		"notes.xyz":  "no reader takes this",
	})
	r := httptest.NewRequest(http.MethodPost, "/", body)
	r.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.SetPathValues(append(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: projectID}}, path...))
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(h.t, handler(c))
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

// ways are the ways content arrives without a push, and the item each stores.
func (h *outageHarness) ways() map[string]struct {
	item, trigger string
	arrive        func(projectID string)
} {
	type way = struct {
		item, trigger string
		arrive        func(projectID string)
	}
	return map[string]way{
		"a file uploaded to the project": {"guide.json", triggerUpload, func(p string) {
			h.upload(h.s.HandleUploadFiles, p, nil)
		}},
		"a file uploaded to a collection": {"guide.json", triggerUpload, func(p string) {
			coll, err := h.cs.GetDefaultCollection(h.t.Context(), p)
			require.NoError(h.t, err)
			h.upload(h.s.HandleUploadToCollection, p, echo.PathValues{{Name: "cid", Value: coll.ID}})
		}},
		"a fetch": {"page.json", triggerFetch, func(p string) {
			_, err := h.s.Services.Connector.Fetch(h.t.Context(), "", "site", p, platconn.FetchOptions{})
			require.NoError(h.t, err)
		}},
	}
}

// Content that arrives without a push is drafted with no further action, once.
func TestArrivedContent_IsDrafted(t *testing.T) {
	h := arrivals(t)
	for name, way := range h.ways() {
		t.Run(name, func(t *testing.T) {
			p := h.project(name)
			require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
			require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
			h.awaitSettled(p)
			before := h.runCount(p)

			way.arrive(p)
			require.Eventually(t, func() bool { return h.frenchTargets(p, "Arrived") == 2 },
				30*time.Second, 50*time.Millisecond, "both sentences are drafted")
			h.awaitSettled(p)
			assert.Equal(t, before+1, h.runCount(p), "one run drafts them")
			assert.Equal(t, way.trigger, h.latestRun(p).Trigger)
		})
	}
}

// A manual project starts no run for them. The marks name what arrived, and
// the next run a member starts drafts it.
func TestArrivedContent_WaitsInAManualProject(t *testing.T) {
	h := arrivals(t)
	for name, way := range h.ways() {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			p := h.project(name)
			require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
			require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
			h.awaitSettled(p)
			proj, err := h.cs.GetProject(ctx, p)
			require.NoError(t, err)
			proj.ConvergePolicy = platstore.ConvergePolicyManual
			require.NoError(t, h.cs.UpdateProject(ctx, proj))
			before := h.runCount(p)

			way.arrive(p)
			assert.Equal(t, []string{way.item + "/"}, h.workLeft(p), "only what was stored is marked")
			h.s.convergence.reconcile(ctx)
			assert.Equal(t, before, h.runCount(p), "a manual project starts no run")

			run, opened, err := h.s.convergence.StartRun(ctx, p, "main", "cli", nil)
			require.NoError(t, err)
			require.True(t, opened)
			h.await(run.ID)
			assert.Equal(t, 2, h.frenchTargets(p, "Arrived"))
		})
	}
}

// Content that arrives as the project already holds it marks nothing and starts
// no run. An item whose drafts kept leaving it uncovered goes on waiting for a
// person, with its attempts counted.
func TestArrivedContent_UnchangedStartsNothing(t *testing.T) {
	h := arrivals(t)
	for name, way := range h.ways() {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			p := h.project(name)
			way.arrive(p)
			require.Eventually(t, func() bool { return h.frenchTargets(p, "Arrived") == 2 },
				30*time.Second, 50*time.Millisecond, "both sentences are drafted")
			h.awaitSettled(p)
			_, err := h.db.ExecContext(ctx,
				`INSERT INTO convergence_work (project_id, stream, item, locale, state, attempts, generation, read_generation)
				 VALUES ($1, 'main', $2, 'fr', $3, 3, 1, 1)`, p, way.item, bstore.WorkNeedsPerson)
			require.NoError(t, err)
			before := h.runCount(p)

			way.arrive(p)
			var rows, attempts int
			var state string
			require.NoError(t, h.db.QueryRowContext(ctx,
				`SELECT count(*), max(state), max(attempts) FROM convergence_work WHERE project_id = $1`, p).Scan(&rows, &state, &attempts))
			assert.Equal(t, 1, rows, "nothing is marked")
			assert.Equal(t, bstore.WorkNeedsPerson, state, "the item still waits for a person")
			assert.Equal(t, 3, attempts, "with its attempts counted")
			assert.Equal(t, before, h.runCount(p), "no run starts")
		})
	}
}

// Every surface that fetches through a connector marks what it changed.
func TestConnectorUse_EveryFetchMarksItsWork(t *testing.T) {
	env := newConnectorEnv(t)
	db := env.srv.ContentStore.(*bstore.PostgresStore).DB()
	env.srv.ConvergenceRunStore = bstore.NewConvergenceRunStore(db.DB)
	env.srv.convergence = newConvergenceOrchestrator(env.srv)

	require.Equal(t, all(true), env.moves(t, "owner", "shared", env.pid))
	var item string
	var times int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT item, generation FROM convergence_work WHERE project_id = $1`, env.pid).Scan(&item, &times))
	assert.Equal(t, "fetched.txt", item)
	assert.Equal(t, len(all(true)), times, "each surface marks it")
}
