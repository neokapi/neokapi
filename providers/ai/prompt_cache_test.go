package aiprovider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ownEndpoint returns a provider with the settings for OpenAI's own endpoint that
// sends its requests to srv.
func ownEndpoint(srv, model string) *OpenAIProvider {
	p := NewOpenAIProvider(Config{APIKey: "k", Model: model})
	p.newRequest = NewOpenAIProvider(Config{APIKey: "k", Model: model, BaseURL: srv}).newRequest
	return p
}

func TestOpenAIPromptCache(t *testing.T) {
	const options = "prompt_cache_options"
	hi := []Message{TextMessage("user", "hi")}
	off := WithoutPromptCache(t.Context())

	t.Run("a request with the mark is not cached", func(t *testing.T) {
		srv, bodies := paramServer(t)
		p := ownEndpoint(srv.URL, "cache-1")
		_, err := p.Chat(off, hi)
		require.NoError(t, err)
		_, err = p.ChatStructured(off, hi, JSONSchema{Name: "s"})
		require.NoError(t, err)
		_, err = p.Chat(t.Context(), hi)
		require.NoError(t, err)
		require.Len(t, bodies(), 3)
		assert.Equal(t, map[string]any{"mode": "explicit"}, bodies()[0][options])
		assert.Equal(t, map[string]any{"mode": "explicit"}, bodies()[1][options])
		assert.NotContains(t, bodies()[2], options)
	})
	t.Run("another endpoint does not get the options", func(t *testing.T) {
		srv, bodies := paramServer(t)
		_, err := NewOpenAIProvider(Config{APIKey: "k", Model: "cache-2", BaseURL: srv.URL}).Chat(off, hi)
		require.NoError(t, err)
		assert.NotContains(t, bodies()[0], options)
	})
	// The reply of gpt-4.1, and the form for an argument that the endpoint does not
	// have, with the name in the message alone.
	for name, body := range map[string]string{
		"param":   `{"error":{"message":"prompt_cache_options is not supported on this model","type":"invalid_request_error","param":"prompt_cache_options","code":"invalid_parameter"}}`,
		"message": `{"error":{"message":"Unrecognized request argument supplied: prompt_cache_options","type":"invalid_request_error","param":null,"code":null}}`,
	} {
		t.Run("after a rejection by "+name+" no provider of the process sends them", func(t *testing.T) {
			var mu sync.Mutex
			var sent []bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				_, has := req[options]
				mu.Lock()
				sent = append(sent, has)
				mu.Unlock()
				if has {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			}))
			defer srv.Close()
			for range 3 {
				resp, err := ownEndpoint(srv.URL, "cache-rejected-by-"+name).Chat(off, hi)
				require.NoError(t, err)
				assert.Equal(t, "ok", resp.Content)
			}
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []bool{true, false, false, false}, sent, "one request is sent again")
		})
	}
	t.Run("a second rejected parameter still has its retry", func(t *testing.T) {
		temp := 0.3
		srv, bodies := paramServer(t, options, "temperature")
		p := ownEndpoint(srv.URL, "cache-4")
		p.config.Temperature = &temp
		_, err := p.Chat(off, hi)
		require.NoError(t, err)
		assert.Len(t, bodies(), 3)
	})
	t.Run("another error is not a rejection", func(t *testing.T) {
		srv, bodies := paramServer(t, "messages")
		_, err := ownEndpoint(srv.URL, "cache-5").Chat(off, hi)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
		assert.Len(t, bodies(), 1)
	})
}
