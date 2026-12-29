package aiprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
)

// openaiChat sends chat completions in OpenAI's format. The OpenAI and the Azure
// OpenAI provider share it and differ in what their constructors set.
type openaiChat struct {
	id     ProviderID
	config Config
	client *http.Client
	// newRequest creates the HTTP request of a body, with the address and the
	// sign-in of the endpoint.
	newRequest func(ctx context.Context, body io.Reader) (*http.Request, error)
	// effort is the reasoning effort of each request, empty to leave it to the
	// model's default.
	effort string

	// tokensParam and the omit fields record what the endpoint has rejected,
	// so only the first request after a rejection pays for the retry.
	tokensParam         atomic.Int32
	omitTemperature     atomic.Bool
	omitReasoningEffort atomic.Bool
}

// Values of openaiChat.tokensParam. Zero leaves the choice to the endpoint.
const (
	tokensParamCompletion int32 = 1 + iota
	tokensParamLegacy
)

func (p *openaiChat) Name() ProviderID { return p.id }

func (p *openaiChat) InputModalities() []Modality { return []Modality{ModalityImage} }

func (p *openaiChat) Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error) {
	return StructuredTranslate(ctx, p.Name(), p.ChatStructured, req, 0.85)
}

func (p *openaiChat) Chat(ctx context.Context, messages []Message) (*ChatResponse, error) {
	apiMessages, err := toOpenAIMessages(messages)
	if err != nil {
		return nil, err
	}
	return p.complete(ctx, openaiRequest{
		Model:       p.config.Model,
		Temperature: p.config.Temperature,
		Messages:    apiMessages,
	})
}

func (p *openaiChat) ChatStructured(ctx context.Context, messages []Message, schema JSONSchema) (*ChatResponse, error) {
	apiMessages, err := toOpenAIMessages(messages)
	if err != nil {
		return nil, err
	}
	return p.complete(ctx, openaiRequest{
		Model:       p.config.Model,
		Temperature: p.config.Temperature,
		Messages:    apiMessages,
		ResponseFormat: &openaiResponseFormat{
			Type: "json_schema",
			JSONSchema: &openaiJSONSchemaRef{
				Name:        schema.Name,
				Description: schema.Description,
				Schema:      schema.Schema,
				Strict:      schema.Strict,
			},
		},
	})
}

// complete sends one chat completion. OpenAI's current models take the output
// budget as max_completion_tokens and accept only the default temperature, while
// Azure deployments and OpenAI-compatible servers behind a custom BaseURL often
// accept only max_tokens. The provider starts from the form its endpoint is most
// likely to accept. When the endpoint rejects a parameter by name, the provider
// retries once without it and keeps that form for later requests.
func (p *openaiChat) complete(ctx context.Context, body openaiRequest) (*ChatResponse, error) {
	for attempt := 0; ; attempt++ {
		req := body
		if n := p.maxTokens(ctx); n > 0 {
			if p.completionTokens() {
				n = withReasoningHeadroom(n, p.completionCeiling())
				req.MaxCompletionTokens = &n
			} else {
				req.MaxTokens = &n
			}
		}
		if p.omitTemperature.Load() {
			req.Temperature = nil
		}
		if !p.omitReasoningEffort.Load() {
			req.ReasoningEffort = p.effort
		}
		req.PromptCacheOptions = p.promptCacheOptions(ctx)
		resp, apiErr, err := p.post(ctx, req)
		if err != nil {
			return nil, err
		}
		if apiErr != nil {
			if apiErr.Status == http.StatusBadRequest {
				if p.rejectsPromptCacheOptions(apiErr, req) {
					attempt-- // the next request has no options, so this happens once
					continue
				}
				if attempt == 0 && p.adapt([]byte(apiErr.Body), req) {
					continue
				}
			}
			return nil, apiErr
		}
		return resp, nil
	}
}

// reasoningHeadroomTokens is what a reasoning model may spend thinking before
// it writes a reply, on top of the reply itself.
const reasoningHeadroomTokens = 16384

// withReasoningHeadroom turns the reply budget a caller asked for into a
// max_completion_tokens cap. On OpenAI's reasoning models that cap covers the
// hidden reasoning as well as the visible reply, so a budget sized for the
// reply alone is spent thinking and the reply is cut off: a one-line
// extraction stopped at 4,096 tokens. The cap only bounds a runaway reply; the
// tokens used are what is billed.
func withReasoningHeadroom(reply, ceiling int) int {
	return min(ceiling, max(reply*4, reply+reasoningHeadroomTokens))
}

// completionCeiling is the most that max_completion_tokens asks for. An endpoint
// that rejected max_tokens runs a reasoning model, and those can emit more than
// a blocking request asks for. So one whose name is not in the catalog, as with a
// deployment that has a name of its own, gets that ceiling. The conservative one
// would cover the reasoning too, and cut off the reply.
func (p *openaiChat) completionCeiling() int {
	if _, ok := LimitsForModel(p.config.Model); !ok && p.tokensParam.Load() == tokensParamCompletion {
		return NonStreamingMaxOutputTokens
	}
	return p.Limits().EffectiveMaxOutputTokens()
}

// completionTokens reports whether requests carry max_completion_tokens rather
// than max_tokens: the default for OpenAI's own endpoint, and for any endpoint
// that has rejected max_tokens.
func (p *openaiChat) completionTokens() bool {
	switch p.tokensParam.Load() {
	case tokensParamCompletion:
		return true
	case tokensParamLegacy:
		return false
	}
	return p.config.BaseURL == openaiBaseURL
}

// adapt reads a 400 response and, when it names a parameter this request sent
// that the model does not take, switches the provider away from it. It reports
// whether anything changed, so the caller retries only then.
func (p *openaiChat) adapt(respBody []byte, sent openaiRequest) bool {
	param, _ := rejection(respBody)
	switch param {
	case "max_tokens":
		if sent.MaxTokens != nil {
			p.tokensParam.Store(tokensParamCompletion)
			return true
		}
	case "max_completion_tokens":
		if sent.MaxCompletionTokens != nil {
			p.tokensParam.Store(tokensParamLegacy)
			return true
		}
	case "temperature":
		if sent.Temperature != nil {
			p.omitTemperature.Store(true)
			return true
		}
	case "reasoning_effort":
		if sent.ReasoningEffort != "" {
			p.omitReasoningEffort.Store(true)
			return true
		}
	}
	return false
}

// post sends the request and decodes a 200 response. A non-200 status comes
// back as an *APIError and no error, so the caller can decide whether to adapt.
func (p *openaiChat) post(ctx context.Context, body openaiRequest) (*ChatResponse, *APIError, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: marshal request: %w", p.id, err)
	}

	httpReq, err := p.newRequest(ctx, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", p.id, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	httpResp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: request: %w", p.id, err)
	}
	defer httpResp.Body.Close()

	respBody, err := readCappedBody(httpResp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: read response: %w", p.id, err)
	}
	if httpResp.StatusCode != http.StatusOK {
		return nil, newAPIError(string(p.id), httpResp, respBody), nil
	}

	var apiResp openaiResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return nil, nil, fmt.Errorf("%s: unmarshal response: %w", p.id, err)
	}
	if len(apiResp.Choices) == 0 {
		return nil, nil, fmt.Errorf("%s: no choices in response", p.id)
	}
	return &ChatResponse{
		Content:   apiResp.Choices[0].Message.Content,
		Model:     apiResp.Model,
		Usage:     apiResp.Usage.toTokenUsage(),
		Truncated: apiResp.truncated(),
	}, nil, nil
}

// Limits reports what the configured model can emit.
func (p *openaiChat) Limits() Limits {
	if l, ok := LimitsForModel(p.config.Model); ok {
		return l
	}
	return Limits{MaxOutputTokens: ConservativeMaxOutputTokens}
}

// maxTokens resolves this request's output budget, clamped to the model ceiling.
func (p *openaiChat) maxTokens(ctx context.Context) int {
	ceiling := p.Limits().EffectiveMaxOutputTokens()
	want := maxOutputTokensFrom(ctx, p.config.MaxTokens)
	if want <= 0 || want > ceiling {
		return ceiling
	}
	return want
}

func (p *openaiChat) Close() error { return nil }
