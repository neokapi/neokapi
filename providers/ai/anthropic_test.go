package aiprovider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureAnthropic stands up a stub Messages API and returns the request body
// the provider actually sent.
func captureAnthropic(t *testing.T, call func(p *AnthropicProvider) error) anthropicRequest {
	t.Helper()

	var (
		got       anthropicRequest
		decodeErr error
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Never fail the test from inside the handler goroutine: record the error
		// and assert on it from the test goroutine (testifylint go-require).
		body, err := io.ReadAll(r.Body)
		if err == nil {
			err = json.Unmarshal(body, &got)
		}
		if err != nil {
			decodeErr = err
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		resp := anthropicResponse{
			Model: "claude-sonnet-4-20250514",
			Content: []anthropicContentBlock{
				{Type: "thinking"},
				{Type: "text", Text: `{"ok":true}`},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	p := NewAnthropicProvider(Config{BaseURL: srv.URL, APIKey: "test-key"})
	require.NoError(t, call(p))
	require.NoError(t, decodeErr)
	return got
}

// The Messages API accepts only "user" and "assistant" in messages[] and takes
// system instructions in a top-level parameter. Sending a system-role message
// inside messages[] is a 400 — which is what entity-extract and media-refine
// used to do on the default provider.
func TestAnthropicLiftsSystemToTopLevel(t *testing.T) {
	t.Parallel()

	got := captureAnthropic(t, func(p *AnthropicProvider) error {
		_, err := p.Chat(t.Context(), []Message{
			TextMessage(RoleSystem, "You are a localization specialist."),
			TextMessage(RoleUser, "Extract entities."),
		})
		return err
	})

	assert.Equal(t, "You are a localization specialist.", got.System)
	require.Len(t, got.Messages, 1)
	assert.Equal(t, RoleUser, got.Messages[0].Role)
	for _, m := range got.Messages {
		assert.NotEqual(t, RoleSystem, m.Role, "system role must never appear in messages[]")
	}
}

// ChatStructured shares the same request builder, so it must lift system too.
func TestAnthropicChatStructuredLiftsSystem(t *testing.T) {
	t.Parallel()

	got := captureAnthropic(t, func(p *AnthropicProvider) error {
		_, err := p.ChatStructured(t.Context(), []Message{
			TextMessage(RoleSystem, "You are a translation reviewer."),
			TextMessage(RoleUser, "Check this."),
		}, JSONSchema{Name: "structured_output", Schema: map[string]any{"type": "object"}})
		return err
	})

	assert.Equal(t, "You are a translation reviewer.", got.System)
	require.Len(t, got.Messages, 1)
	assert.Equal(t, RoleUser, got.Messages[0].Role)
}

// Multiple system messages join rather than the last one winning.
func TestAnthropicJoinsMultipleSystemMessages(t *testing.T) {
	t.Parallel()

	got := captureAnthropic(t, func(p *AnthropicProvider) error {
		_, err := p.Chat(t.Context(), []Message{
			TextMessage(RoleSystem, "First."),
			TextMessage(RoleSystem, "Second."),
			TextMessage(RoleUser, "Go."),
		})
		return err
	})

	assert.Equal(t, "First.\n\nSecond.", got.System)
	assert.Len(t, got.Messages, 1)
}

// A prompt with no system message must not emit an empty system parameter.
func TestAnthropicOmitsEmptySystem(t *testing.T) {
	t.Parallel()

	got := captureAnthropic(t, func(p *AnthropicProvider) error {
		_, err := p.Chat(t.Context(), []Message{TextMessage(RoleUser, "Hi.")})
		return err
	})

	assert.Empty(t, got.System)
	assert.Len(t, got.Messages, 1)
}

// The current Claude models return a 400 for a request that forces a tool call,
// so a structured request sends an output format and no tool.
func TestAnthropicChatStructuredSendsAnOutputFormat(t *testing.T) {
	t.Parallel()

	var (
		sent    map[string]any
		sentErr error
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentErr = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = io.WriteString(w, `{"model":"claude-sonnet-5-5","stop_reason":"end_turn",
			"content":[{"type":"thinking","thinking":""},{"type":"text","text":"{\"translation\":\"Hei\"}"}]}`)
	}))
	defer srv.Close()

	p := NewAnthropicProvider(Config{BaseURL: srv.URL, APIKey: "test-key"})
	resp, err := p.ChatStructured(t.Context(), []Message{TextMessage(RoleUser, "Hi")}, SingleTranslationSchema())
	require.NoError(t, err)
	require.NoError(t, sentErr)

	assert.JSONEq(t, `{"translation":"Hei"}`, resp.Content)
	assert.NotContains(t, sent, "tools")
	assert.NotContains(t, sent, "tool_choice")
	assert.Equal(t, map[string]any{"format": map[string]any{
		"type": "json_schema",
		"schema": map[string]any{
			"type":                 "object",
			"description":          "The translation of the user's text",
			"properties":           map[string]any{"translation": map[string]any{"type": "string"}},
			"required":             []any{"translation"},
			"additionalProperties": false,
		},
	}}, sent["output_config"])
}

func TestAnthropicChatStructuredReplies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		reply     string
		content   string
		truncated bool
		err       error
		errText   string
	}{
		{
			name:    "the last text block has the JSON",
			reply:   `{"stop_reason":"end_turn","content":[{"type":"text","text":"Searching."},{"type":"text","text":"{\"a\":1}"}]}`,
			content: `{"a":1}`,
		},
		{
			name:      "a reply cut off in the JSON",
			reply:     `{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"a\":"}]}`,
			content:   `{"a":`,
			truncated: true,
		},
		{
			name:  "a budget spent before the reply",
			reply: `{"model":"m","usage":{"input_tokens":7,"output_tokens":2},"stop_reason":"max_tokens","content":[{"type":"thinking","thinking":""}]}`,
			err:   ErrOutputTruncated,
		},
		{
			name:    "a declined request",
			reply:   `{"model":"m","usage":{"input_tokens":7,"output_tokens":2},"stop_reason":"refusal","content":[{"type":"text","text":"{\"a\":"}]}`,
			errText: "declined the request",
		},
		{
			name:    "a reply outside the schema",
			reply:   `{"model":"m","usage":{"input_tokens":7,"output_tokens":2},"stop_reason":"schema_enforcement_failed","content":[{"type":"text","text":"{\"b\":1}"}]}`,
			errText: "did not match the schema",
		},
		{
			name:    "a reply without text",
			reply:   `{"model":"m","usage":{"input_tokens":7,"output_tokens":2},"stop_reason":"end_turn","content":[]}`,
			errText: "no text in structured response",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.reply)
			}))
			defer srv.Close()
			p := NewAnthropicProvider(Config{BaseURL: srv.URL, APIKey: "test-key"})

			resp, err := p.ChatStructured(t.Context(), []Message{TextMessage(RoleUser, "Hi")}, SingleTranslationSchema())
			if tt.err != nil || tt.errText != "" {
				if tt.err != nil {
					require.ErrorIs(t, err, tt.err)
				}
				require.ErrorContains(t, err, tt.errText)
				assertSpent(t, resp)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.content, resp.Content)
			assert.Equal(t, tt.truncated, resp.Truncated)
		})
	}
}

// A declined request is a 200 with no usable text, so a plain chat reports it too.
func TestAnthropicChatReportsADeclinedRequest(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"model":"m","usage":{"input_tokens":7,"output_tokens":2},"stop_reason":"refusal","content":[]}`)
	}))
	defer srv.Close()

	p := NewAnthropicProvider(Config{BaseURL: srv.URL, APIKey: "test-key"})
	resp, err := p.Chat(t.Context(), []Message{TextMessage(RoleUser, "Hi")})
	require.ErrorContains(t, err, "declined the request")
	assertSpent(t, resp)

	translated, err := p.Translate(t.Context(), TranslateRequest{Source: "Hi", SourceLanguage: "en", TargetLocale: "nb"})
	require.ErrorContains(t, err, "declined the request")
	require.NotNil(t, translated)
	assert.Equal(t, TranslateResponse{Model: "m", Usage: spentUsage, Confidence: translated.Confidence}, *translated)
}

var spentUsage = TokenUsage{InputTokens: 7, OutputTokens: 2}

// assertSpent checks the response beside the error of a call that the model
// answered: what the call used, and no content.
func assertSpent(t *testing.T, resp *ChatResponse) {
	t.Helper()
	require.NotNil(t, resp)
	assert.Equal(t, "m", resp.Model)
	assert.Equal(t, spentUsage, resp.Usage)
	assert.Empty(t, resp.Content)
}

// max_tokens covers the thinking as well as the reply.
func TestAnthropicLeavesRoomForThinking(t *testing.T) {
	t.Parallel()
	p := NewAnthropicProvider(Config{APIKey: "test-key"})
	ceiling := p.Limits().EffectiveMaxOutputTokens()

	assert.Equal(t, min(ceiling, 900+reasoningHeadroomTokens), p.maxTokens(WithMaxOutputTokens(t.Context(), 900)))
	assert.Equal(t, ceiling, p.maxTokens(WithMaxOutputTokens(t.Context(), ceiling)))
}
