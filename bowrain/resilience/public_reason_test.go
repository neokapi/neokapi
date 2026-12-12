package resilience

import (
	"context"
	"errors"
	"fmt"
	"testing"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicReason(t *testing.T) {
	for _, tc := range []struct{ name, msg, want string }{
		{
			"an exhausted account says nothing about the account",
			`translate chunk 0-2: translate batch: openai: API error 429: { "error": { "message": "Your organization has reached its configured enforced spend limit. Update your limit at https://platform.openai.com/settings/organization/limits.", "type": "insufficient_quota" } }`,
			ReasonAIUnavailable,
		},
		{"a daily quota", "bedrock: ThrottlingException: Too many tokens per day", ReasonAIUnavailable},
		{"throttling after retries", "translate batch: openai: API error 429: Rate limit reached for requests", ReasonAIUnavailable},
		{"another provider error", `translate batch: anthropic: API error 500: {"type":"error","error":{"type":"api_error"}}`, ReasonAIUnavailable},
		{
			"a Bedrock validation error is the request's, and its text stays out",
			"translate chunk 0-2: bedrock: converse: operation error Bedrock Runtime: Converse, https response error StatusCode: 400, RequestID: 5c1e, ValidationException: Input is too long for requested model.",
			ReasonAIRejected,
		},
		{"the platform's own reason is kept", "workspace AI quota exceeded", "workspace AI quota exceeded"},
		{"a file the format cannot read is kept", "read docs/a.md: unexpected end of front matter", "read docs/a.md: unexpected end of front matter"},
		{"no reason stays empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, PublicReason(FailureOwn, tc.msg))
		})
	}
}

func TestPublicReason_RecordedClassWins(t *testing.T) {
	// The text alone reads as nothing in particular; the class recorded where
	// the failure happened decides.
	const msg = "translate chunk 0-2: upstream said no"
	assert.Equal(t, msg, PublicReason(FailureOwn, msg))
	assert.Equal(t, ReasonAIUnavailable, PublicReason(FailurePlatformAI, msg))
	assert.Equal(t, ReasonAIRejected, PublicReason(FailureAIRejected, msg))
	assert.Equal(t, ReasonWorkspaceAI, PublicReason(FailureWorkspaceAI, msg))
}

// awsResponseError has the shape of the AWS SDK's HTTP response error, which
// Bedrock returns: the status is on a method, the text is the SDK's own.
type awsResponseError struct {
	status int
	msg    string
}

func (e *awsResponseError) Error() string       { return e.msg }
func (e *awsResponseError) HTTPStatusCode() int { return e.status }

func TestClassifyFailure(t *testing.T) {
	translateStep := func(err error) error {
		return fmt.Errorf("translate chunk 0-2: %w", fmt.Errorf("translate batch: %w", err))
	}
	for _, tc := range []struct {
		name     string
		err      error
		platform bool
		want     FailureClass
	}{
		{"nothing failed", nil, true, FailureOwn},
		{"a file the format cannot read", errors.New("read docs/a.md: unexpected end of front matter"), true, FailureOwn},
		{"the caller walked away", MarkProviderError(context.Canceled), true, FailureOwn},
		{
			"an unknown provider error wrapped by the translate step",
			translateStep(MarkProviderError(errors.New("upstream said no"))),
			true, FailurePlatformAI,
		},
		{
			"an open breaker",
			translateStep(&UnavailableError{Dependency: "ai:openai", Kind: KindAI}),
			true, FailurePlatformAI,
		},
		{
			"a spend limit",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: `{"type":"insufficient_quota"}`})),
			true, FailurePlatformAI,
		},
		{
			"a server error",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 503, Body: "busy"})),
			true, FailurePlatformAI,
		},
		{
			"the platform's credentials refused",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 401, Body: "bad key"})),
			true, FailurePlatformAI,
		},
		{
			"a request the provider refused",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 400, Body: "context length exceeded"})),
			true, FailureAIRejected,
		},
		{
			"a Bedrock validation error, typed",
			translateStep(MarkProviderError(fmt.Errorf("bedrock: converse: %w", &awsResponseError{
				status: 400,
				msg:    "operation error Bedrock Runtime: Converse, https response error StatusCode: 400, RequestID: 5c1e, ValidationException: Input is too long",
			}))),
			true, FailureAIRejected,
		},
		{
			"a Bedrock daily quota, typed",
			translateStep(fmt.Errorf("bedrock: converse: %w", &awsResponseError{
				status: 429,
				msg:    "operation error Bedrock Runtime: Converse, https response error StatusCode: 429, ThrottlingException: Too many tokens per day",
			})),
			true, FailurePlatformAI,
		},
		{
			"a workspace's own key over its quota",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: `{"type":"insufficient_quota"}`})),
			false, FailureWorkspaceAI,
		},
		{
			"a quota read from text without the guard",
			errors.New("bedrock: ThrottlingException: Too many tokens per day"),
			true, FailurePlatformAI,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyFailure(tc.err, tc.platform))
		})
	}
}

func TestMarkProviderError_KeepsTheTextAndTheChain(t *testing.T) {
	inner := &aiprovider.APIError{Provider: "openai", Status: 503, Body: "busy"}
	marked := MarkProviderError(inner)
	assert.Equal(t, inner.Error(), marked.Error(), "the raw text is unchanged for the row and the log")
	var api *aiprovider.APIError
	require.ErrorAs(t, marked, &api)
	assert.Same(t, marked, MarkProviderError(marked), "marked once")
	assert.NoError(t, MarkProviderError(nil))
}
