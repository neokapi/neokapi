package analytics

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPostHogClient_EmptyKey(t *testing.T) {
	client, err := NewPostHogClient("", "", nil)
	require.NoError(t, err)
	assert.NotNil(t, client)
	assert.Nil(t, client.client, "nil client means no-op mode")
}

func TestPostHogClient_NoOpWhenNilClient(t *testing.T) {
	client := &PostHogClient{client: nil}

	// These should not panic.
	client.CaptureEvent("user-1", "test_event", map[string]any{"key": "value"})
	client.CapturePersonEvent(t.Context(), "user-1", "test_event", nil)

	err := client.Close()
	assert.NoError(t, err)
}

func TestNewPostHogClient_DefaultHost(t *testing.T) {
	// We can't actually connect to PostHog in tests, but we can test
	// that providing an empty host uses the default.
	// The constructor will succeed because PostHog SDK accepts any config.
	client, err := NewPostHogClient("phc_test_key", "", nil)
	require.NoError(t, err)
	require.NotNil(t, client)
	assert.NotNil(t, client.client)
	_ = client.Close()
}

func TestNewPostHogClient_CustomHost(t *testing.T) {
	client, err := NewPostHogClient("phc_test_key", "https://custom.posthog.example.com", nil)
	require.NoError(t, err)
	require.NotNil(t, client)
	assert.NotNil(t, client.client)
	_ = client.Close()
}

func TestPostHogClient_CaptureWithProperties(t *testing.T) {
	client, err := NewPostHogClient("phc_test_key", "", nil)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	// Should not panic with various property types.
	client.CaptureEvent("user-1", "plan_changed", map[string]any{
		"old_plan":   "free",
		"new_plan":   "pro",
		"amount":     2500,
		"is_upgrade": true,
	})
}

// The provisioning placeholder is non-empty, so an emptiness test reads it as
// configured — a client built around an invalid token whose every enqueue is
// dropped without a word. Only a value shaped like a project API key counts.
func TestIsProjectAPIKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		want bool
	}{
		{"a project API key", "phc_abc123", true},
		{"the provisioning placeholder", "CHANGEME", false},
		{"empty", "", false},
		{"a personal API key is not a project key", "phx_abc123", false},
		{"junk", "not-a-key", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsProjectAPIKey(tt.key))
		})
	}
}

// postHogStandIn takes the place of PostHog and returns what it received.
func postHogStandIn(t *testing.T) (url string, received func() string) {
	t.Helper()
	var mu sync.Mutex
	var all strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := io.Reader(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			body = zr
		}
		raw, _ := io.ReadAll(body)
		mu.Lock()
		defer mu.Unlock()
		all.WriteString(r.URL.Path + " " + string(raw) + "\n")
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string {
		mu.Lock()
		defer mu.Unlock()
		return all.String()
	}
}

// What a person did leaves the server only after their yes. An event without a
// person is sent in every case.
func TestCapturePersonEventNeedsAYes(t *testing.T) {
	yes := func(answer bool, err error) Consent {
		return func(_ context.Context, personID string) (bool, error) {
			assert.Equal(t, "u-ada", personID)
			return answer, err
		}
	}
	for _, tc := range []struct {
		name    string
		consent Consent
		sent    bool
	}{
		{"yes", yes(true, nil), true},
		{"no, or no answer", yes(false, nil), false},
		{"the answer cannot be read", yes(true, errors.New("database is away")), false},
		{"no check", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, received := postHogStandIn(t)
			client, err := NewPostHogClient("phc_test_key", url, tc.consent)
			require.NoError(t, err)
			client.CapturePersonEvent(t.Context(), "u-ada", EventProjectCreated, Props("ws-1", "p-1"))
			client.CapturePersonEvent(t.Context(), "", EventProjectCreated, nil)
			client.CaptureEvent("ws-1", EventPaymentFailed, Props("ws-1", ""))
			require.NoError(t, client.Close())

			got := received()
			assert.Contains(t, got, EventPaymentFailed)
			if tc.sent {
				assert.Contains(t, got, "u-ada")
				assert.Equal(t, 1, strings.Count(got, EventProjectCreated), "an event without a person's id is not a person's event")
			} else {
				assert.NotContains(t, got, "u-ada")
				assert.NotContains(t, got, EventProjectCreated)
			}
		})
	}
}

// An action that did the same thing several times reads the answer once, and
// its events are sent also when its request has ended.
func TestCapturePersonEventsReadsTheAnswerOnce(t *testing.T) {
	url, received := postHogStandIn(t)
	reads := 0
	client, err := NewPostHogClient("phc_test_key", url, func(ctx context.Context, _ string) (bool, error) {
		reads++
		return true, ctx.Err()
	})
	require.NoError(t, err)
	ended, end := context.WithCancel(t.Context())
	end()
	client.CapturePersonEvents(ended, "u-ada", EventReviewApproved, []map[string]any{Props("ws-1", "p-1"), Props("ws-1", "p-2")})
	client.CapturePersonEvents(ended, "u-ada", EventReviewRejected, nil)
	require.NoError(t, client.Close())

	assert.Equal(t, 1, reads)
	assert.Equal(t, 2, strings.Count(received(), EventReviewApproved))
	assert.NotContains(t, received(), EventReviewRejected)
}
