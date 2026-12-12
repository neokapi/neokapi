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
		{"a server error", `translate batch: anthropic: API error 500: {"type":"error","error":{"type":"api_error"}}`, ReasonAIError},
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
	assert.Equal(t, ReasonAIError, PublicReason(FailureAIError, msg))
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
			true, FailureAIError,
		},
		{
			"an open breaker",
			translateStep(&UnavailableError{Dependency: "ai:openai", Kind: KindAI}),
			true, FailureAIError,
		},
		{
			"a provider timeout",
			translateStep(MarkProviderError(fmt.Errorf("openai: request: %w", context.DeadlineExceeded))),
			true, FailureAIError,
		},
		{
			"a typed provider error with no status",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 0, Body: "rate limit exceeded"})),
			true, FailureAIError,
		},
		{
			"a reply that echoes the tenant's content about rate limits and quota",
			translateStep(MarkProviderError(errors.New(`parse the reply: "Your quota is exhausted. You exceeded your rate limit."`))),
			true, FailureAIError,
		},
		{
			"a 400 caused by the tenant's input, whose body mentions a quota",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 400, Body: "insufficient_quota rate limit: invalid input"})),
			true, FailureAIRejected,
		},
		{
			"a spend limit",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: `{"type":"insufficient_quota"}`})),
			true, FailurePlatformAI,
		},
		{
			"a server error",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 503, Body: "busy"})),
			true, FailureAIError,
		},
		{
			"the platform's credentials forbidden",
			translateStep(MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 403, Body: "forbidden"})),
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
			"text that reads as a quota decides nothing without a provider's type",
			errors.New("bedrock: ThrottlingException: Too many tokens per day"),
			true, FailureOwn,
		},
		{
			"a source string about a rate limit and a quota",
			fmt.Errorf("read strings/en.json: %w", errors.New(`key "limits.quota": "You hit the rate limit; your quota is exceeded"`)),
			true, FailureOwn,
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
