package aiprovider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAzureOpenAIProviderName(t *testing.T) {
	t.Parallel()
	p := NewAzureOpenAIProvider(Config{
		BaseURL: "https://myresource.openai.azure.com",
		APIKey:  "test-key",
		Model:   "gpt-4o",
	})
	assert.Equal(t, AzureOpenAI, p.Name())
}

func TestAzureOpenAIProviderChat(t *testing.T) {
	t.Parallel()
	// Mock server that verifies Azure-specific URL and auth.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify Azure-style URL path.
		assert.Contains(t, r.URL.Path, "/openai/deployments/gpt-4o/chat/completions")
		assert.Contains(t, r.URL.RawQuery, "api-version=")

		// Verify api-key header (not Bearer token).
		assert.Equal(t, "test-key", r.Header.Get("api-key"))
		assert.Empty(t, r.Header.Get("Authorization"))

		resp := openaiResponse{
			Choices: []openaiChoice{{Message: openaiMessage{Content: "Hello!"}}},
			Model:   "gpt-4o",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	p := NewAzureOpenAIProvider(Config{
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "gpt-4o",
	})

	resp, err := p.Chat(t.Context(), []Message{
		TextMessage("user", "Hi"),
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello!", resp.Content)
	assert.Equal(t, "gpt-4o", resp.Model)
}

func TestAzureOpenAIProviderTranslate(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openaiRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if assert.NotNil(t, req.ResponseFormat, "a single translation is held to the translation schema") {
			assert.Equal(t, "json_schema", req.ResponseFormat.Type)
		}
		resp := openaiResponse{
			Choices: []openaiChoice{{Message: openaiMessage{Content: `{"translation":"Bonjour"}`}}},
			Model:   "gpt-4o",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	p := NewAzureOpenAIProvider(Config{
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "gpt-4o",
	})

	resp, err := p.Translate(t.Context(), TranslateRequest{
		Source:         "Hello",
		SourceLanguage: "en",
		TargetLocale:   "fr",
	})
	require.NoError(t, err)
	assert.Equal(t, "Bonjour", resp.Translation)
}

func TestAzureOpenAIProviderTokenAuth(t *testing.T) {
	t.Parallel()
	// Mock server that verifies Bearer token auth (not api-key).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.URL.Path, "/openai/deployments/gpt-4o/chat/completions")
		assert.Equal(t, "Bearer test-managed-token", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("api-key"))

		resp := openaiResponse{
			Choices: []openaiChoice{{Message: openaiMessage{Content: "Hei"}}},
			Model:   "gpt-4o",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	tp := func(ctx context.Context) (string, error) {
		return "test-managed-token", nil
	}
	p := NewAzureOpenAITokenProvider(srv.URL, "gpt-4o", tp)

	resp, err := p.Chat(t.Context(), []Message{
		TextMessage("user", "Translate Hello to Norwegian"),
	})
	require.NoError(t, err)
	assert.Equal(t, "Hei", resp.Content)
}

func TestAzureOpenAIProviderClose(t *testing.T) {
	t.Parallel()
	p := NewAzureOpenAIProvider(Config{BaseURL: "https://test.openai.azure.com", Model: "gpt-4o"})
	require.NoError(t, p.Close())
}

// A deployment that accepts max_tokens gets one request. One of a reasoning
// model rejects it, and the provider then sends the limit as
// max_completion_tokens, with room for the reasoning whatever the name of the
// deployment.
func TestAzureOpenAIAdaptsToRejectedParameters(t *testing.T) {
	t.Parallel()
	temp := 0.3
	for name, c := range map[string]struct {
		deployment string
		reject     []string
		want       map[string]any // the parameters of the accepted request
		calls      int            // requests for the first Chat call
	}{
		"no parameter": {
			deployment: "gpt-4o", want: map[string]any{"max_tokens": 4096.0, "temperature": temp}, calls: 1,
		},
		"max_tokens, and the catalog has the model": {
			deployment: "gpt-6.1-terra", reject: []string{"max_tokens"},
			want: map[string]any{"max_completion_tokens": 16000.0, "temperature": temp}, calls: 2,
		},
		"max_tokens, and the deployment has a name of its own": {
			deployment: "our-writer", reject: []string{"max_tokens"},
			want: map[string]any{"max_completion_tokens": 16000.0, "temperature": temp}, calls: 2,
		},
		"temperature": {
			deployment: "gpt-4o", reject: []string{"temperature"}, want: map[string]any{"max_tokens": 4096.0}, calls: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, bodies := paramServer(t, c.reject...)
			p := NewAzureOpenAIProvider(Config{
				APIKey: "k", Model: c.deployment, BaseURL: srv.URL, Temperature: &temp, ReasoningEffort: "low",
			})
			params := func() map[string]any {
				sent := bodies()
				got := map[string]any{}
				for _, k := range []string{"max_tokens", "max_completion_tokens", "temperature", "reasoning_effort"} {
					if v, ok := sent[len(sent)-1][k]; ok {
						got[k] = v
					}
				}
				return got
			}

			resp, err := p.Chat(t.Context(), []Message{TextMessage("user", "hi")})
			require.NoError(t, err)
			assert.Equal(t, "ok", resp.Content)
			assert.Len(t, bodies(), c.calls)
			assert.Equal(t, c.want, params())

			// The provider keeps the accepted form: the next call is one request.
			_, err = p.ChatStructured(t.Context(), []Message{TextMessage("user", "again")}, JSONSchema{Name: "s"})
			require.NoError(t, err)
			assert.Len(t, bodies(), c.calls+1)
			assert.Equal(t, c.want, params())
		})
	}
}

// Only a rejected parameter is worth a second request.
func TestAzureOpenAIReturnsOtherErrorsAtOnce(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"The prompt was filtered","param":"prompt","code":"content_filter"}}`))
	}))
	defer srv.Close()

	p := NewAzureOpenAIProvider(Config{APIKey: "k", Model: "gpt-4o", BaseURL: srv.URL})
	_, err := p.Chat(t.Context(), []Message{TextMessage("user", "hi")})
	require.ErrorContains(t, err, "azureopenai: API error 400")
	assert.EqualValues(t, 1, calls.Load())
}
