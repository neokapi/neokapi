package aiprovider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retryAfterer is how a rate limiter reads the wait from a provider error.
type retryAfterer interface {
	error
	RetryAfter() time.Duration
}

// plainClient sends each request once. The providers' own client retries a
// 429 after the wait it names, which would make each case below take seconds;
// TestRetryAfterSurvivesTheClientRetries covers that client.
func plainClient() *http.Client { return &http.Client{Timeout: 10 * time.Second} }

// Each HTTP provider, on each of its call paths, carries the wait a 429
// response names in its headers on the error it returns.
func TestHTTPProvidersCarryRetryAfter(t *testing.T) {
	t.Parallel()
	msgs := []Message{TextMessage("user", "Hi")}
	noop := func(ChatStreamEvent) {}
	calls := []struct {
		name string
		call func(ctx context.Context, url string) error
	}{
		{"anthropic chat", func(ctx context.Context, url string) error {
			p := NewAnthropicProvider(Config{BaseURL: url, APIKey: "k"})
			p.client = plainClient()
			_, err := p.Chat(ctx, msgs)
			return err
		}},
		{"openai chat", func(ctx context.Context, url string) error {
			p := NewOpenAIProvider(Config{BaseURL: url, APIKey: "k", Model: "m"})
			p.client = plainClient()
			_, err := p.Chat(ctx, msgs)
			return err
		}},
		{"gemini chat", func(ctx context.Context, url string) error {
			p := NewGeminiProvider(Config{BaseURL: url, APIKey: "k"})
			p.client = plainClient()
			_, err := p.Chat(ctx, msgs)
			return err
		}},
		{"gemini stream", func(ctx context.Context, url string) error {
			_, err := NewGeminiProvider(Config{BaseURL: url, APIKey: "k"}).ChatStream(ctx, msgs, noop)
			return err
		}},
		{"azureopenai chat", func(ctx context.Context, url string) error {
			p := NewAzureOpenAIProvider(Config{BaseURL: url, APIKey: "k", Model: "m"})
			p.client = plainClient()
			_, err := p.Chat(ctx, msgs)
			return err
		}},
		{"azureopenai structured", func(ctx context.Context, url string) error {
			p := NewAzureOpenAIProvider(Config{BaseURL: url, APIKey: "k", Model: "m"})
			p.client = plainClient()
			_, err := p.ChatStructured(ctx, msgs, JSONSchema{Name: "s", Schema: map[string]any{"type": "object"}})
			return err
		}},
		{"ollama chat", func(ctx context.Context, url string) error {
			p := NewOllamaProvider(Config{BaseURL: url, Model: "m"})
			p.client = plainClient()
			_, err := p.Chat(ctx, msgs)
			return err
		}},
		{"ollama stream", func(ctx context.Context, url string) error {
			p := NewOllamaProvider(Config{BaseURL: url, Model: "m"})
			p.client = plainClient()
			_, err := p.ChatStream(ctx, msgs, noop)
			return err
		}},
	}
	headers := []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"seconds", map[string]string{"Retry-After": "7"}, 7 * time.Second},
		{"milliseconds", map[string]string{"retry-after-ms": "1500", "Retry-After": "2"}, 1500 * time.Millisecond},
		{"none", nil, 0},
	}
	for _, c := range calls {
		for _, h := range headers {
			t.Run(c.name+"/"+h.name, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					for k, v := range h.header {
						w.Header().Set(k, v)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":"rate limited"}`))
				}))
				defer srv.Close()

				err := c.call(t.Context(), srv.URL)
				require.Error(t, err)
				ra, ok := errors.AsType[retryAfterer](err)
				require.True(t, ok, "the error carries a wait: %v", err)
				assert.Equal(t, h.want, ra.RetryAfter())
				hs, ok := errors.AsType[interface {
					error
					HTTPStatus() int
				}](err)
				require.True(t, ok)
				assert.Equal(t, http.StatusTooManyRequests, hs.HTTPStatus())
			})
		}
	}
}

// Through the providers' own retrying client, the error is the last 429's and
// carries its wait.
func TestRetryAfterSurvivesTheClientRetries(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.Header().Set("retry-after-ms", "1200")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	_, err := NewAnthropicProvider(Config{BaseURL: srv.URL, APIKey: "k"}).Chat(t.Context(), []Message{TextMessage("user", "Hi")})
	ra, ok := errors.AsType[retryAfterer](err)
	require.True(t, ok, "the error carries a wait: %v", err)
	assert.Equal(t, 1200*time.Millisecond, ra.RetryAfter())
	assert.Greater(t, calls.Load(), int32(1), "the client retried before giving up")
}

func TestRetryAfterFromHeader(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"missing", nil, 0},
		{"whole seconds", map[string]string{"Retry-After": "30"}, 30 * time.Second},
		{"fractional seconds", map[string]string{"Retry-After": "1.5"}, 1500 * time.Millisecond},
		{"zero", map[string]string{"Retry-After": "0"}, 0},
		{"negative", map[string]string{"Retry-After": "-4"}, 0},
		{"http date", map[string]string{"Retry-After": now.Add(90 * time.Second).Format(http.TimeFormat)}, 90 * time.Second},
		{"past date", map[string]string{"Retry-After": now.Add(-time.Minute).Format(http.TimeFormat)}, 0},
		{"unreadable", map[string]string{"Retry-After": "soon"}, 0},
		{"milliseconds win", map[string]string{"retry-after-ms": "250", "Retry-After": "1"}, 250 * time.Millisecond},
		{"unreadable milliseconds fall back", map[string]string{"retry-after-ms": "x", "Retry-After": "3"}, 3 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := http.Header{}
			for k, v := range tt.header {
				h.Set(k, v)
			}
			assert.Equal(t, tt.want, retryAfterFromHeader(h, now))
		})
	}
}
