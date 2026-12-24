package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// fakeDeliverer is a connector that delivers files. Each delivery reports
// progress, then waits for the test to release it with a result.
type fakeDeliverer struct {
	*stubForgeConnector
	progressed chan struct{}
	release    chan deliveryAnswer
}

type deliveryAnswer struct {
	res connector.DeliveryResult
	err error
}

func (f *fakeDeliverer) CheckDelivery(d connector.FileDelivery) error {
	if len(d.Files) == 0 {
		return connector.ErrDeliveryRefused
	}
	return nil
}

func (f *fakeDeliverer) DeliverFiles(ctx context.Context, d connector.FileDelivery) (connector.DeliveryResult, error) {
	d.Progress(len(d.Files)-1, len(d.Files))
	f.progressed <- struct{}{}
	select {
	case a := <-f.release:
		return a.res, a.err
	case <-ctx.Done():
		return connector.DeliveryResult{}, ctx.Err()
	}
}

func deliveryTestServer(t *testing.T) (*Server, *fakeDeliverer) {
	t.Helper()
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	fake := &fakeDeliverer{
		stubForgeConnector: &stubForgeConnector{id: "del1"},
		progressed:         make(chan struct{}, 1),
		release:            make(chan deliveryAnswer, 1),
	}
	s.ConnectorReg.Register("deliverer", venueconn.CategoryCode, func(map[string]string) (platconn.IntegrationConnector, error) {
		return fake, nil
	})
	_, err := s.Services.Connector.AddConnector("ws1", "deliverer", map[string]string{"id": "del1"})
	require.NoError(t, err)
	return s, fake
}

func deliveryCall(t *testing.T, s *Server, method, path, body string, handler func(*echo.Context) error, params ...string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	c := echo.New().NewContext(r, rec)
	c.Set("workspace_id", "ws1")
	c.Set("workspace_role", platauth.RoleOwner)
	setCallerPermissions(c, platauth.PermViewContent|platauth.PermManageConnectors)
	var pv echo.PathValues
	for i := 0; i+1 < len(params); i += 2 {
		pv = append(pv, echo.PathValue{Name: params[i], Value: params[i+1]})
	}
	c.SetPathValues(pv)
	require.NoError(t, handler(c))
	return rec
}

const twoFiles = `{"base":"0123456789abcdef0123456789abcdef01234567","files":[{"path":"a","content":"eA=="},{"path":"b","content":"eQ=="}]}`

func postDelivery(t *testing.T, s *Server, body string) (int, DeliveryStatus, string) {
	t.Helper()
	rec := deliveryCall(t, s, http.MethodPost, "/api/v1/ws1/connectors/del1/deliveries", body, s.HandleDeliverFiles, "id", "del1")
	var st DeliveryStatus
	if rec.Code == http.StatusAccepted {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &st))
	}
	return rec.Code, st, rec.Header().Get(echo.HeaderLocation)
}

func getDelivery(t *testing.T, s *Server, connID, id string) (int, DeliveryStatus) {
	t.Helper()
	rec := deliveryCall(t, s, http.MethodGet, "/", "", s.HandleDeliveryStatus, "id", connID, "delivery", id)
	var st DeliveryStatus
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &st))
	}
	return rec.Code, st
}

// A delivery is accepted at once and delivered in the background. The client
// reads its progress while it runs and, once it ends, the pull request it
// opened.
func TestDeliverFiles_AcceptedAndPolled(t *testing.T) {
	s, fake := deliveryTestServer(t)

	code, st, loc := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	require.NotEmpty(t, st.ID)
	assert.Equal(t, bstore.DeliveryRunning, st.State)
	assert.Equal(t, 2, st.Files)
	assert.Equal(t, "/api/v1/ws1/connectors/del1/deliveries/"+st.ID, loc)

	<-fake.progressed
	code, running := getDelivery(t, s, "del1", st.ID)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, bstore.DeliveryRunning, running.State)
	assert.Equal(t, 1, running.Written)

	fake.release <- deliveryAnswer{res: connector.DeliveryResult{
		Outcome: connector.DeliveryOpened, Commit: "c0ffee",
		PR: &forge.PR{Number: 4352, URL: "https://github.com/acme/site/pull/4352", Opened: true},
	}}
	s.deliveries.Wait()
	_, done := getDelivery(t, s, "del1", st.ID)
	assert.Equal(t, bstore.DeliveryDone, done.State)
	assert.Equal(t, "opened", done.Outcome)
	assert.Equal(t, 2, done.Written)
	assert.Equal(t, "c0ffee", done.Commit)
	require.NotNil(t, done.PR)
	assert.Equal(t, 4352, done.PR.Number)
	assert.True(t, done.PR.Opened)

	code, _ = getDelivery(t, s, "conn1", st.ID)
	assert.Equal(t, http.StatusNotFound, code, "another connector's delivery")
	code, _ = getDelivery(t, s, "del1", "nope")
	assert.Equal(t, http.StatusNotFound, code)
}

// A delivery whose files match the base ends unchanged, with no pull request.
func TestDeliverFiles_Unchanged(t *testing.T) {
	s, fake := deliveryTestServer(t)
	code, st, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed
	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
	_, done := getDelivery(t, s, "del1", st.ID)
	assert.Equal(t, bstore.DeliveryDone, done.State)
	assert.Equal(t, "unchanged", done.Outcome)
	assert.Nil(t, done.PR)
}

// A delivery refused for what it asks is answered 400 at once when that can
// be seen without the forge, and ends refused when only the forge can say.
// Any other failure ends failed with its error.
func TestDeliverFiles_Failures(t *testing.T) {
	s, fake := deliveryTestServer(t)

	code, _, _ := postDelivery(t, s, `{"base":"0123456789abcdef0123456789abcdef01234567","files":[]}`)
	assert.Equal(t, http.StatusBadRequest, code)

	_, refused, _ := postDelivery(t, s, twoFiles)
	<-fake.progressed
	fake.release <- deliveryAnswer{err: errors.Join(connector.ErrDeliveryRefused, errors.New("base is not on main"))}
	s.deliveries.Wait()
	_, st := getDelivery(t, s, "del1", refused.ID)
	assert.Equal(t, bstore.DeliveryFailed, st.State)
	assert.True(t, st.Refused)
	assert.Contains(t, st.Error, "base is not on main")

	_, failed, _ := postDelivery(t, s, twoFiles)
	<-fake.progressed
	fake.release <- deliveryAnswer{err: errors.New("github POST /git/trees: 502 Bad Gateway")}
	s.deliveries.Wait()
	_, st = getDelivery(t, s, "del1", failed.ID)
	assert.Equal(t, bstore.DeliveryFailed, st.State)
	assert.False(t, st.Refused)
	assert.Contains(t, st.Error, "502 Bad Gateway")
}

// A running delivery whose row has not moved for deliveryStale was on a
// server instance that stopped, and reads as failed.
func TestDeliveryStatus_StaleRunReadsFailed(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	row := bstore.ConnectorDelivery{ID: "d1", State: bstore.DeliveryRunning, Files: 141, Written: 60}

	row.UpdatedAt = now.Add(-bstore.DeliveryStale + time.Second)
	assert.Equal(t, bstore.DeliveryRunning, deliveryStatus(row, now).State)

	row.UpdatedAt = now.Add(-bstore.DeliveryStale - time.Second)
	st := deliveryStatus(row, now)
	assert.Equal(t, bstore.DeliveryFailed, st.State)
	assert.Contains(t, st.Error, "deliver the files again")
}

// A connector runs one delivery at a time: a second request is answered 409
// with the running delivery's id and Location, for the client to poll.
func TestDeliverFiles_SecondDeliveryOfAConnectorIsAConflict(t *testing.T) {
	s, fake := deliveryTestServer(t)
	code, first, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed

	rec := deliveryCall(t, s, http.MethodPost, "/api/v1/ws1/connectors/del1/deliveries", twoFiles, s.HandleDeliverFiles, "id", "del1")
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, first.ID, body["delivery"])
	assert.Equal(t, "/api/v1/ws1/connectors/del1/deliveries/"+first.ID, rec.Header().Get(echo.HeaderLocation))

	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
	code, _, _ = postDelivery(t, s, twoFiles)
	assert.Equal(t, http.StatusAccepted, code, "the connector takes a delivery once the last ended")
	<-fake.progressed
	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
}

// An instance runs Config.ConnectorDeliveryMax deliveries at once. With every
// slot taken a request is answered 503 with Retry-After, and nothing is
// recorded; a slot that frees takes the next request.
func TestDeliverFiles_FullPoolAnswersRetryLater(t *testing.T) {
	s, fake := deliveryTestServer(t)
	s.Config.ConnectorDeliveryMax = 1
	other := &fakeDeliverer{
		stubForgeConnector: &stubForgeConnector{id: "del2"},
		progressed:         make(chan struct{}, 1),
		release:            make(chan deliveryAnswer, 1),
	}
	s.ConnectorReg.Register("deliverer2", venueconn.CategoryCode, func(map[string]string) (platconn.IntegrationConnector, error) {
		return other, nil
	})
	_, err := s.Services.Connector.AddConnector("ws1", "deliverer2", map[string]string{"id": "del2"})
	require.NoError(t, err)

	code, _, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed

	post2 := func() *httptest.ResponseRecorder {
		return deliveryCall(t, s, http.MethodPost, "/api/v1/ws1/connectors/del2/deliveries", twoFiles, s.HandleDeliverFiles, "id", "del2")
	}
	rec := post2()
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Equal(t, "30", rec.Header().Get("Retry-After"))

	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
	rec = post2()
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	<-other.progressed
	other.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
}

// addDeliverer adds another delivering connector, with its id, to the
// workspace.
func addDeliverer(t *testing.T, s *Server, ws, connID string) *fakeDeliverer {
	t.Helper()
	f := &fakeDeliverer{
		stubForgeConnector: &stubForgeConnector{id: connID},
		progressed:         make(chan struct{}, 1),
		release:            make(chan deliveryAnswer, 1),
	}
	s.ConnectorReg.Register("deliverer-"+connID, venueconn.CategoryCode, func(map[string]string) (platconn.IntegrationConnector, error) {
		return f, nil
	})
	_, err := s.Services.Connector.AddConnector(ws, "deliverer-"+connID, map[string]string{"id": connID})
	require.NoError(t, err)
	return f
}

func postDeliveryIn(t *testing.T, s *Server, ws, connID string, body io.Reader) (*httptest.ResponseRecorder, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/"+ws+"/connectors/"+connID+"/deliveries", body)
	c := echo.New().NewContext(r, rec)
	c.Set("workspace_id", ws)
	c.Set("workspace_role", platauth.RoleOwner)
	setCallerPermissions(c, platauth.PermViewContent|platauth.PermManageConnectors)
	c.SetPathValues(echo.PathValues{{Name: "id", Value: connID}})
	return rec, s.HandleDeliverFiles(c)
}

// One workspace runs Config.ConnectorDeliveryWorkspaceMax deliveries at once,
// so it cannot take every slot: past that it is answered 503, while another
// workspace is still accepted.
func TestDeliverFiles_WorkspaceCapLeavesSlotsForOthers(t *testing.T) {
	s, fake := deliveryTestServer(t)
	s.Config.ConnectorDeliveryMax = 4
	s.Config.ConnectorDeliveryWorkspaceMax = 1
	second := addDeliverer(t, s, "ws1", "del2")
	other := addDeliverer(t, s, "ws2", "del3")

	code, _, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed

	rec, err := postDeliveryIn(t, s, "ws1", "del2", strings.NewReader(twoFiles))
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "the workspace holds its one slot")
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))

	rec, err = postDeliveryIn(t, s, "ws2", "del3", strings.NewReader(twoFiles))
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, rec.Code, "another workspace takes a free slot: %s", rec.Body.String())
	<-other.progressed

	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	other.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
	rec, err = postDeliveryIn(t, s, "ws1", "del2", strings.NewReader(twoFiles))
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	<-second.progressed
	second.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
}

// A client that sends its body too slowly holds its slot only until the read
// deadline: it is answered 408, and the slot takes the next delivery.
func TestDeliverFiles_SlowBodyReleasesItsSlot(t *testing.T) {
	s, fake := deliveryTestServer(t)
	s.Config.ConnectorDeliveryMax = 1
	old := deliveryReadTimeout
	deliveryReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { deliveryReadTimeout = old })

	slow, sender := io.Pipe()
	t.Cleanup(func() { _ = sender.Close() })
	go func() { _, _ = sender.Write([]byte(`{"base":"0123`)) }()

	start := time.Now()
	rec, err := postDeliveryIn(t, s, "ws1", "del1", slow)
	require.NoError(t, err)
	assert.Equal(t, http.StatusRequestTimeout, rec.Code, rec.Body.String())
	assert.Less(t, time.Since(start), 5*time.Second, "answered at the deadline")

	code, _, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code, "the slot was freed")
	<-fake.progressed
	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()
}

// A delivery still running when the server shuts down is stopped once the
// drain budget is spent, and records that it failed with an error asking for
// the files again, so a polling client is never left with "running".
func TestDeliverFiles_ShutdownFailsRunningDelivery(t *testing.T) {
	s, fake := deliveryTestServer(t)
	code, st, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed

	// A budget already spent: shutdown stops the delivery at once.
	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	s.awaitDeliveries(ctx)

	_, got := getDelivery(t, s, "del1", st.ID)
	assert.Equal(t, bstore.DeliveryFailed, got.State)
	assert.Equal(t, bstore.DeliveryAbandoned, got.Error)
}

// The status route applies the rules of the route that starts a delivery: a
// caller in another workspace reads nothing, and a member who may not manage
// connectors is refused.
func TestDeliveryStatus_AccessRules(t *testing.T) {
	s, fake := deliveryTestServer(t)
	code, st, _ := postDelivery(t, s, twoFiles)
	require.Equal(t, http.StatusAccepted, code)
	<-fake.progressed
	fake.release <- deliveryAnswer{res: connector.DeliveryResult{Outcome: connector.DeliveryUnchanged}}
	s.deliveries.Wait()

	read := func(ws string, perms platauth.Permission) (*httptest.ResponseRecorder, error) {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
		c.Set("workspace_id", ws)
		c.Set("workspace_role", platauth.RoleMember)
		setCallerPermissions(c, perms)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: "del1"}, {Name: "delivery", Value: st.ID}})
		return rec, s.HandleDeliveryStatus(c)
	}

	rec, err := read("ws2", platauth.PermManageConnectors)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, rec.Code, "another workspace reads nothing")
	assert.NotContains(t, rec.Body.String(), "unchanged")

	rec, err = read("ws1", 0)
	require.ErrorIs(t, err, errAccessDenied)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.NotContains(t, rec.Body.String(), "unchanged")
}
