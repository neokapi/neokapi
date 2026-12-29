package aiprovider

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
)

// DefaultOpenAIModel is the model a fresh provider uses when the caller names none.
const DefaultOpenAIModel = "gpt-6.1-terra"

// openaiBaseURL is OpenAI's own endpoint.
const openaiBaseURL = "https://api.openai.com"

// OpenAIProvider implements LLMProvider for OpenAI-compatible APIs.
type OpenAIProvider struct {
	openaiChat
}

// NewOpenAIProvider creates a new OpenAI provider.
func NewOpenAIProvider(cfg Config) *OpenAIProvider {
	if cfg.BaseURL == "" {
		cfg.BaseURL = openaiBaseURL
	}
	if cfg.Model == "" {
		cfg.Model = DefaultOpenAIModel
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 4096
	}
	inCatalog, _ := ModelForID(cfg.Model)
	return &OpenAIProvider{openaiChat{
		id:     OpenAI,
		config: cfg,
		client: newChatClient(),
		effort: cmp.Or(cfg.ReasoningEffort, inCatalog.ReasoningEffort),
		newRequest: func(ctx context.Context, body io.Reader) (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/v1/chat/completions", body)
			if err != nil {
				return nil, fmt.Errorf("create request: %w", err)
			}
			req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
			return req, nil
		},
	}}
}

// OpenAI API types

// openaiMessage is the response-side message (content is always a string).
type openaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// openaiReqMessage is the request-side message: Content is a plain string for
// text-only messages, or an array of parts when media is present.
type openaiReqMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openaiContentPart struct {
	Type     string          `json:"type"` // "text" | "image_url"
	Text     string          `json:"text,omitempty"`
	ImageURL *openaiImageURL `json:"image_url,omitempty"`
}

type openaiImageURL struct {
	URL string `json:"url"` // data: URL or http(s) URL
}

func toOpenAIMessages(messages []Message) ([]openaiReqMessage, error) {
	out := make([]openaiReqMessage, len(messages))
	for i, m := range messages {
		if !hasMedia(m.Parts) {
			out[i] = openaiReqMessage{Role: m.Role, Content: m.Text()}
			continue
		}
		parts := make([]openaiContentPart, 0, len(m.Parts))
		for _, part := range m.Parts {
			switch part.Kind {
			case ContentText:
				parts = append(parts, openaiContentPart{Type: "text", Text: part.Text})
			case ContentImage:
				durl, err := resolveMediaDataURL(part.Media)
				if err != nil {
					return nil, fmt.Errorf("openai: %w", err)
				}
				parts = append(parts, openaiContentPart{Type: "image_url", ImageURL: &openaiImageURL{URL: durl}})
			default:
				return nil, fmt.Errorf("openai: unsupported content kind %q (provider accepts text, image)", part.Kind)
			}
		}
		out[i] = openaiReqMessage{Role: m.Role, Content: parts}
	}
	return out, nil
}

type openaiRequest struct {
	Model     string             `json:"model"`
	Messages  []openaiReqMessage `json:"messages"`
	MaxTokens *int               `json:"max_tokens,omitempty"`
	// MaxCompletionTokens replaces MaxTokens on OpenAI's current models.
	MaxCompletionTokens *int `json:"max_completion_tokens,omitempty"`
	// Shared with the Azure provider, which builds the same body.
	Temperature        *float64                  `json:"temperature,omitempty"`
	ReasoningEffort    string                    `json:"reasoning_effort,omitempty"`
	ResponseFormat     *openaiResponseFormat     `json:"response_format,omitempty"`
	PromptCacheOptions *openaiPromptCacheOptions `json:"prompt_cache_options,omitempty"`
}

type openaiResponseFormat struct {
	Type       string               `json:"type"` // "json_schema"
	JSONSchema *openaiJSONSchemaRef `json:"json_schema,omitempty"`
}

type openaiJSONSchemaRef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Schema      map[string]any `json:"schema"`
	Strict      bool           `json:"strict"`
}

type openaiResponse struct {
	Choices []openaiChoice `json:"choices"`
	Model   string         `json:"model"`
	Usage   openaiUsage    `json:"usage"`
}

// truncated reports that the model stopped at the output cap rather than
// finishing. With structured output this yields invalid JSON, so the caller
// needs to know it asked for too much rather than blame the model's formatting.
func (r *openaiResponse) truncated() bool {
	return len(r.Choices) > 0 && r.Choices[0].FinishReason == "length"
}

type openaiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	Details          struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u openaiUsage) toTokenUsage() TokenUsage {
	return TokenUsage{
		InputTokens:     u.PromptTokens,
		OutputTokens:    u.CompletionTokens,
		ReasoningTokens: u.Details.ReasoningTokens,
	}
}

type openaiChoice struct {
	FinishReason string        `json:"finish_reason"`
	Message      openaiMessage `json:"message"`
}
