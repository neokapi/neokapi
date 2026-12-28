package aiprovider

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const defaultAzureAPIVersion = "2024-10-21"

// TokenProvider is a function that returns a Bearer token for Azure OpenAI authentication.
// When set on AzureOpenAIProvider, Bearer token auth is used instead of API key auth.
// This enables managed identity authentication without depending on the Azure SDK.
type TokenProvider func(ctx context.Context) (string, error)

// DefaultAzureOpenAIModel is the deployment a fresh provider uses when the caller
// names none.
const DefaultAzureOpenAIModel = "gpt-4o"

// AzureOpenAIProvider implements LLMProvider for Azure OpenAI Service.
// Azure OpenAI uses the same request/response format as OpenAI but with
// different URL structure and authentication.
type AzureOpenAIProvider struct {
	openaiChat
}

// NewAzureOpenAIProvider creates a new Azure OpenAI provider.
// config.BaseURL should be the Azure endpoint (e.g. https://myresource.openai.azure.com).
// config.Model is used as the deployment name.
func NewAzureOpenAIProvider(cfg Config) *AzureOpenAIProvider {
	cfg.Model = cmp.Or(cfg.Model, DefaultAzureOpenAIModel)
	return newAzureOpenAI(cfg, func(_ context.Context, h http.Header) error {
		h.Set("api-key", cfg.APIKey)
		return nil
	})
}

// NewAzureOpenAITokenProvider creates an Azure OpenAI provider that uses
// a TokenProvider for authentication instead of an API key. This is the
// preferred method for Azure deployments using managed identities.
func NewAzureOpenAITokenProvider(endpoint, deployment string, tp TokenProvider) *AzureOpenAIProvider {
	return newAzureOpenAI(Config{BaseURL: endpoint, Model: deployment}, func(ctx context.Context, h http.Header) error {
		token, err := tp(ctx)
		if err != nil {
			return fmt.Errorf("get token: %w", err)
		}
		h.Set("Authorization", "Bearer "+token)
		return nil
	})
}

// newAzureOpenAI creates the provider for one deployment. signIn adds the
// authentication to the headers of a request.
//
// It sends no reasoning effort: the parameter is not in defaultAzureAPIVersion.
func newAzureOpenAI(cfg Config, signIn func(context.Context, http.Header) error) *AzureOpenAIProvider {
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 4096
	}
	url := fmt.Sprintf("%s/openai/deployments/%s/chat/completions?api-version=%s",
		strings.TrimRight(cfg.BaseURL, "/"), cfg.Model, defaultAzureAPIVersion)
	return &AzureOpenAIProvider{openaiChat{
		id:     AzureOpenAI,
		config: cfg,
		client: newChatClient(),
		newRequest: func(ctx context.Context, body io.Reader) (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
			if err != nil {
				return nil, fmt.Errorf("create request: %w", err)
			}
			return req, signIn(ctx, req.Header)
		},
	}}
}
