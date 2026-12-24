package event

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookDelivery(t *testing.T) {
	var receivedBody []byte
	var receivedSig string
	var receivedType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedSig = r.Header.Get("X-Neokapi-Signature")
		receivedType = r.Header.Get("X-Neokapi-Event")
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh := NewWebhookDelivery(WebhookConfig{
		URL:    srv.URL,
		Secret: "test-secret",
	})

	event := platev.Event{
		ID:        "evt-1",
		Type:      platev.EventBlockCreated,
		Source:    "test",
		ProjectID: "proj-1",
		Data:      map[string]string{"block_id": "b1"},
	}

	err := wh.Deliver(t.Context(), event)
	require.NoError(t, err)

	assert.Equal(t, "block.created", receivedType)
	assert.NotEmpty(t, receivedSig)

	// Verify HMAC signature.
	assert.True(t, VerifySignature(receivedBody, "test-secret", receivedSig))

	// Verify payload.
	var decoded platev.Event
	require.NoError(t, json.Unmarshal(receivedBody, &decoded))
	assert.Equal(t, "evt-1", decoded.ID)
}

func TestWebhookRetry(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := attempts.Add(1)
		if count < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh := NewWebhookDelivery(WebhookConfig{URL: srv.URL, Secret: "s"})

	err := wh.Deliver(t.Context(), platev.Event{Type: platev.EventBlockCreated})
	require.NoError(t, err)
	assert.Equal(t, int32(3), attempts.Load())
}

func TestWebhookDeliveryFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	wh := NewWebhookDelivery(WebhookConfig{URL: srv.URL, Secret: "s"})

	err := wh.Deliver(t.Context(), platev.Event{Type: platev.EventBlockCreated})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed after")
}

// Three attempts spend roughly seven seconds in backoff, so a delivery that
// ignored cancellation would hold a shutting-down process open sleeping against
// an endpoint nobody is waiting for any more.
func TestWebhookDeliveryStopsOnContextCancellation(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	wh := NewWebhookDelivery(WebhookConfig{URL: srv.URL, Secret: "s"})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond) // land inside the first backoff
		cancel()
	}()

	start := time.Now()
	err := wh.Deliver(ctx, platev.Event{Type: platev.EventBlockCreated})
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, elapsed, 2*time.Second, "delivery slept through backoff after cancellation")
	assert.Equal(t, int32(1), attempts.Load(), "delivery retried after cancellation")
}

func TestVerifySignature(t *testing.T) {
	payload := []byte(`{"type":"test"}`)
	secret := "my-secret"

	wh := &WebhookDelivery{config: WebhookConfig{Secret: secret}}
	sig := wh.sign(payload)

	assert.True(t, VerifySignature(payload, secret, sig))
	assert.False(t, VerifySignature(payload, "wrong-secret", sig))
	assert.False(t, VerifySignature([]byte("tampered"), secret, sig))
}

// A delivery that cannot reach its endpoint says why and leaves the address
// out: a webhook's address can hold the token that lets a caller post to it.
func TestWebhookDeliveryErrorNamesNoAddress(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	wh := NewWebhookDelivery(WebhookConfig{URL: srv.URL + "/services/secret?token=secret", Secret: "s"})
	wh.retries = 1

	err := wh.Deliver(t.Context(), platev.Event{Type: platev.EventPushCompleted})
	require.ErrorContains(t, err, "webhook delivery failed after 1 attempts")
	assert.NotContains(t, err.Error(), "secret")
}
