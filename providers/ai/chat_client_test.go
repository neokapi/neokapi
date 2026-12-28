package aiprovider

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reasoning model can take minutes on one batch, so every chat provider's
// client allows chatRequestTimeout instead of the 30-second HTTP default.
func TestChatProvidersAllowLongModelRequests(t *testing.T) {
	assert.Equal(t, chatRequestTimeout, NewOpenAIProvider(Config{APIKey: "k"}).client.Timeout)
	assert.Equal(t, chatRequestTimeout, NewAnthropicProvider(Config{APIKey: "k"}).client.Timeout)
	assert.Equal(t, chatRequestTimeout, NewAzureOpenAIProvider(Config{APIKey: "k"}).client.Timeout)
	assert.Equal(t, chatRequestTimeout, NewOllamaProvider(Config{}).client.Timeout)
}

// A used-up quota rejects every further attempt, so a chat client sends the call once,
// whatever wait the answer asks for, and the error keeps the whole answer.
func TestChatProvidersSendACallOnceWhenTheQuotaIsUsedUp(t *testing.T) {
	const spendLimit = `{"error":{"message":"Your organization has reached its configured enforced spend limit.",` +
		`"type":"insufficient_quota","param":null,"code":"organization_spend_limit_exceeded"}}`
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(spendLimit))
	}))
	t.Cleanup(srv.Close)
	cfg := Config{APIKey: "k", Model: "m", BaseURL: srv.URL}

	for name, p := range map[string]LLMProvider{
		"openai": NewOpenAIProvider(cfg), "azure": NewAzureOpenAIProvider(cfg),
	} {
		t.Run(name, func(t *testing.T) {
			calls.Store(0)
			_, err := p.Chat(t.Context(), []Message{TextMessage(RoleUser, "Hello")})
			var api *APIError
			require.ErrorAs(t, err, &api)
			assert.True(t, api.QuotaExhausted())
			assert.Equal(t, spendLimit, api.Body)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

// A rate limit ends by itself, so the call is sent again.
func TestChatProvidersRepeatACallAfterARateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)

	got, err := NewOpenAIProvider(Config{APIKey: "k", Model: "m", BaseURL: srv.URL}).
		Chat(t.Context(), []Message{TextMessage(RoleUser, "Hello")})
	require.NoError(t, err)
	assert.Equal(t, "Hi", got.Content)
	assert.Equal(t, int32(2), calls.Load())
}
