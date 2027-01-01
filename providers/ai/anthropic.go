package aiprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// DefaultAnthropicModel is the model a fresh provider uses when the caller names
// none. The registry advertises this same constant, so what `kapi models` shows a
// user and the model they get stay the same.
const DefaultAnthropicModel = "claude-sonnet-5-5"

// AnthropicProvider implements LLMProvider for Anthropic Claude API.
type AnthropicProvider struct {
	config Config
	client *http.Client
}

// NewAnthropicProvider creates a new Anthropic provider.
func NewAnthropicProvider(cfg Config) *AnthropicProvider {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com"
	}
	if cfg.Model == "" {
		cfg.Model = DefaultAnthropicModel
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 4096
	}
	return &AnthropicProvider{
		config: cfg,
		client: newChatClient(),
	}
}

func (p *AnthropicProvider) Name() ProviderID { return Anthropic }

func (p *AnthropicProvider) InputModalities() []Modality { return []Modality{ModalityImage} }

func (p *AnthropicProvider) Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error) {
	return StructuredTranslate(ctx, p.Name(), p.ChatStructured, req, 0.85)
}

// Limits reports what the configured model can emit. Unknown models fall back to
// a conservative ceiling, so an unrecognized model yields smaller batches rather
// than truncated replies.
func (p *AnthropicProvider) Limits() Limits {
	if l, ok := LimitsForModel(p.config.Model); ok {
		return l
	}
	return Limits{MaxOutputTokens: ConservativeMaxOutputTokens}
}

// buildRequest assembles the wire request. System-role messages are lifted into
// the top-level system parameter: the Messages API accepts only user and
// assistant roles and rejects a "system" role inside messages[].
//
// max_tokens is the *caller's* budget for this request, clamped to the model's
// ceiling. A batch asks for what it could need, so a large batch is not cut
// off at a fixed limit.
func (p *AnthropicProvider) buildRequest(ctx context.Context, messages []Message) (anthropicRequest, error) {
	system, convo := SplitSystem(messages)
	apiMessages, err := toAnthropicMessages(convo)
	if err != nil {
		return anthropicRequest{}, err
	}
	return anthropicRequest{
		Model:       p.config.Model,
		MaxTokens:   p.maxTokens(ctx),
		Temperature: p.config.Temperature,
		System:      system,
		Messages:    apiMessages,
	}, nil
}

// maxTokens resolves this request's output budget: what the caller asked for the
// reply, with room for the thinking that the current models do before it, clamped
// to what the model can actually emit. max_tokens covers both, so a budget sized
// for the reply alone would be spent before the reply starts.
func (p *AnthropicProvider) maxTokens(ctx context.Context) int {
	ceiling := p.Limits().EffectiveMaxOutputTokens()
	want := maxOutputTokensFrom(ctx, p.config.MaxTokens)
	if want <= 0 || want > ceiling {
		return ceiling
	}
	return withReasoningHeadroom(want, ceiling)
}

// post sends a request to /v1/messages and decodes the response.
func (p *AnthropicProvider) post(ctx context.Context, body anthropicRequest) (*anthropicResponse, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("anthropic: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.config.BaseURL+"/v1/messages", bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("anthropic: create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", p.config.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	httpResp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("anthropic: request: %w", err)
	}
	defer httpResp.Body.Close()

	respBody, err := readCappedBody(httpResp.Body)
	if err != nil {
		return nil, fmt.Errorf("anthropic: read response: %w", err)
	}

	if httpResp.StatusCode != http.StatusOK {
		return nil, newAPIError("anthropic", httpResp, respBody)
	}

	var apiResp anthropicResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return nil, fmt.Errorf("anthropic: unmarshal response: %w", err)
	}
	return &apiResp, nil
}

func (p *AnthropicProvider) Chat(ctx context.Context, messages []Message) (*ChatResponse, error) {
	body, err := p.buildRequest(ctx, messages)
	if err != nil {
		return nil, err
	}

	apiResp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	if err := apiResp.stopError(); err != nil {
		return apiResp.spent(), err
	}

	var content strings.Builder
	for _, block := range apiResp.Content {
		if block.Type == "text" {
			content.WriteString(block.Text)
		}
	}

	return &ChatResponse{
		Content:   content.String(),
		Model:     apiResp.Model,
		Usage:     apiResp.Usage.toTokenUsage(),
		Truncated: apiResp.truncated(),
	}, nil
}

// ChatStructured asks for a reply that follows a JSON schema, as a JSON output
// format. The current Claude models reject a request that forces a tool call
// (tool_choice "tool" or "any"), and every model the API serves takes the format.
func (p *AnthropicProvider) ChatStructured(ctx context.Context, messages []Message, schema JSONSchema) (*ChatResponse, error) {
	body, err := p.buildRequest(ctx, messages)
	if err != nil {
		return nil, err
	}
	format, err := anthropicSchema(schema)
	if err != nil {
		return nil, err
	}
	body.OutputConfig = &anthropicOutputConfig{
		Format: anthropicOutputFormat{Type: "json_schema", Schema: format},
	}

	apiResp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	if err := apiResp.stopError(); err != nil {
		return apiResp.spent(), err
	}

	// The JSON is in the last text block.
	var content string
	for _, block := range apiResp.Content {
		if block.Type == "text" {
			content = block.Text
		}
	}
	if content == "" {
		// A model that spent the whole budget before the reply returns no text.
		// The caller can shrink a batch, but it cannot fix a malformed response,
		// so the two are different errors.
		if apiResp.truncated() {
			return apiResp.spent(), fmt.Errorf("anthropic: %w (max_tokens=%d)", ErrOutputTruncated, body.MaxTokens)
		}
		return apiResp.spent(), errors.New("anthropic: no text in structured response")
	}

	return &ChatResponse{
		Content:   content,
		Model:     apiResp.Model,
		Usage:     apiResp.Usage.toTokenUsage(),
		Truncated: apiResp.truncated(),
	}, nil
}

func (p *AnthropicProvider) Close() error { return nil }

// Anthropic API types
type anthropicMessage struct {
	Role    string              `json:"role"`
	Content []anthropicReqBlock `json:"content"`
}

type anthropicReqBlock struct {
	Type   string                `json:"type"`             // "text" | "image"
	Text   string                `json:"text,omitempty"`   // type == "text"
	Source *anthropicImageSource `json:"source,omitempty"` // type == "image"
}

type anthropicImageSource struct {
	Type      string `json:"type"`       // "base64"
	MediaType string `json:"media_type"` // e.g. "image/png"
	Data      string `json:"data"`       // base64-encoded bytes
}

func toAnthropicMessages(messages []Message) ([]anthropicMessage, error) {
	out := make([]anthropicMessage, len(messages))
	for i, m := range messages {
		blocks := make([]anthropicReqBlock, 0, len(m.Parts))
		for _, part := range m.Parts {
			switch part.Kind {
			case ContentText:
				blocks = append(blocks, anthropicReqBlock{Type: "text", Text: part.Text})
			case ContentImage:
				b64, mime, err := resolveMediaBase64(part.Media)
				if err != nil {
					return nil, fmt.Errorf("anthropic: %w", err)
				}
				blocks = append(blocks, anthropicReqBlock{
					Type:   "image",
					Source: &anthropicImageSource{Type: "base64", MediaType: mime, Data: b64},
				})
			default:
				return nil, fmt.Errorf("anthropic: unsupported content kind %q (provider accepts text, image)", part.Kind)
			}
		}
		out[i] = anthropicMessage{Role: m.Role, Content: blocks}
	}
	return out, nil
}

type anthropicRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	// Temperature is omitted when the caller did not set one, which leaves the
	// API's own default in place.
	Temperature  *float64               `json:"temperature,omitempty"`
	System       string                 `json:"system,omitempty"`
	Messages     []anthropicMessage     `json:"messages"`
	OutputConfig *anthropicOutputConfig `json:"output_config,omitempty"`
}

type anthropicOutputConfig struct {
	Format anthropicOutputFormat `json:"format"`
}

type anthropicOutputFormat struct {
	Type   string         `json:"type"` // "json_schema"
	Schema map[string]any `json:"schema"`
}

type anthropicResponse struct {
	Content    []anthropicContentBlock `json:"content"`
	Model      string                  `json:"model"`
	StopReason string                  `json:"stop_reason"`
	Usage      anthropicUsage          `json:"usage"`
}

// truncated reports that the model ran into the output cap mid-reply.
func (r *anthropicResponse) truncated() bool { return r.StopReason == "max_tokens" }

// spent is the response of a call that failed after the model had answered: what
// it used, and no content.
func (r *anthropicResponse) spent() *ChatResponse {
	return &ChatResponse{Model: r.Model, Usage: r.Usage.toTokenUsage(), Truncated: r.truncated()}
}

// stopError reports a reply that is a success by its status and has no usable
// content: a declined request, or output that never matched the schema.
func (r *anthropicResponse) stopError() error {
	switch r.StopReason {
	case "refusal":
		return errors.New("anthropic: the model declined the request (stop_reason: refusal)")
	case "schema_enforcement_failed":
		return errors.New("anthropic: the reply did not match the schema (stop_reason: schema_enforcement_failed)")
	}
	return nil
}

type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

func (u anthropicUsage) toTokenUsage() TokenUsage {
	return TokenUsage{
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		CacheCreationTokens: u.CacheCreationInputTokens,
		CacheReadTokens:     u.CacheReadInputTokens,
	}
}

// anthropicContentBlock is one block of a reply. Blocks of other types, such as
// "thinking", have no text here and are skipped.
type anthropicContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"` // type == "text"
}
