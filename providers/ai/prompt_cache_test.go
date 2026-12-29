package aiprovider

import (
	"net/http"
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
	t.Run("after a rejection no provider of the process sends them", func(t *testing.T) {
		srv, bodies := paramServer(t, options)
		for range 3 {
			resp, err := ownEndpoint(srv.URL, "cache-3").Chat(off, hi)
			require.NoError(t, err)
			assert.Equal(t, "ok", resp.Content)
		}
		got := bodies()
		require.Len(t, got, 4, "one request is sent again")
		assert.Contains(t, got[0], options)
		for _, body := range got[1:] {
			assert.NotContains(t, body, options)
		}
	})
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
