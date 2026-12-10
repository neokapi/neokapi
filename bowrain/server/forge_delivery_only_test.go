package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// A delivery-only forge connector carries a client's files and nothing else:
// a push to its repository ingests nothing, and a converged run on the server
// is not delivered through it.
func TestForgeConnector_DeliveryOnly(t *testing.T) {
	s, stub := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	ctx := context.Background()
	cfg, err := s.ConnectorConfigStore.Get(ctx, "ws1", "conn1")
	require.NoError(t, err)
	cfg.Config["delivery_only"] = "true"
	_, err = s.ConnectorConfigStore.Upsert(ctx, &cfg)
	require.NoError(t, err)

	body := `{"ref":"refs/heads/main","repository":{"full_name":"acme/site"}}`
	rec := postForgeWebhook(s, "conn1", body, map[string]string{"X-Hub-Signature-256": githubSign("s3cret", []byte(body))})
	assert.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, 0, stub.fetched, "a push to the tracked branch ingests nothing")

	require.NoError(t, s.ContentStore.StoreItem(ctx, "proj1", "main", &platstore.Item{
		ID: "item1", ProjectID: "proj1", Name: "locales/en/app.txt", Format: "plaintext",
	}))
	b := model.NewBlock("greeting", "Hello")
	b.SetTargetText("fr", "Bonjour")
	b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "proj1", "main", "locales/en/app.txt", []*model.Block{b}))
	require.NoError(t, s.deliverToForges(ctx, platev.Event{
		Type: platev.EventConvergenceRunCompleted, ProjectID: "proj1",
		Data: map[string]string{"run_id": "run1", "state": bstore.ConvergenceRunConverged},
	}))
	assert.Zero(t, stub.Publishes(), "a server run delivers nothing through it")
}

// The deliveries route answers 404 for a connector the workspace does not
// have and 400 for one that is not a forge connector.
func TestHandleDeliverFiles_Routing(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	post := func(id string) int {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/connectors/"+id+"/deliveries",
			bytes.NewReader([]byte(`{"base":"0123456789abcdef0123456789abcdef01234567","files":[{"path":"a","content":"eA=="}]}`)))
		c := echo.New().NewContext(r, rec)
		c.Set("workspace_id", "ws1")
		c.Set("workspace_role", platauth.RoleOwner)
		setCallerPermissions(c, platauth.PermManageConnectors)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		require.NoError(t, s.HandleDeliverFiles(c))
		return rec.Code
	}
	assert.Equal(t, http.StatusNotFound, post("nope"))
	assert.Equal(t, http.StatusBadRequest, post("conn1"), "the harness's connector is a stub, not a forge connector")
}
