package resilience

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// awsCodedError has the shape of the AWS SDK's API error under its HTTP
// response error: Bedrock's ServiceQuotaExceededException answers 400 and
// names its code on a method.
type awsCodedError struct {
	awsResponseError
	code string
}

func (e *awsCodedError) ErrorCode() string { return e.code }

// The quota flag is read from the provider's typed error, never its text, and
// a quota is the account's whatever status carried it.
func TestIsProviderQuota(t *testing.T) {
	const openAIQuota = `{"error":{"message":"You exceeded your current quota.","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`
	bedrock := func(status int, code string) error {
		return fmt.Errorf("bedrock: converse: %w", &awsCodedError{
			status: status,
			msg:    "operation error Bedrock Runtime: Converse, " + code,
			code:   code,
		})
	}
	for _, tc := range []struct {
		name      string
		err       error
		quota     bool
		platform  FailureClass
		workspace FailureClass
	}{
		{"OpenAI's quota body on a 429",
			MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: openAIQuota}),
			true, FailurePlatformAI, FailureWorkspaceAI},
		{"the type alone",
			MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: `{"error":{"type":"insufficient_quota","code":"organization_spend_limit_exceeded"}}`}),
			true, FailurePlatformAI, FailureWorkspaceAI},
		{"a rate limit is no quota",
			MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: `{"error":{"type":"requests","code":"rate_limit_exceeded"}}`}),
			false, FailurePlatformAI, FailureWorkspaceAI},
		{"the quota type on another status is the request's",
			MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 400, Body: openAIQuota}),
			false, FailureAIRejected, FailureAIRejected},
		{"the words in a body that is no JSON error",
			MarkProviderError(&aiprovider.APIError{Provider: "openai", Status: 429, Body: "insufficient_quota"}),
			false, FailurePlatformAI, FailureWorkspaceAI},
		{"Bedrock's service quota, answered with a 400",
			bedrock(400, "ServiceQuotaExceededException"), true, FailurePlatformAI, FailureWorkspaceAI},
		{"Bedrock's throttle", bedrock(429, "ThrottlingException"), false, FailurePlatformAI, FailureWorkspaceAI},
		{"Bedrock's validation error", bedrock(400, "ValidationException"), false, FailureAIRejected, FailureAIRejected},
		{"a reply whose text names a quota",
			MarkProviderError(errors.New(`parse the reply: "insufficient_quota ServiceQuotaExceededException"`)),
			false, FailureAIError, FailureAIError},
		{"the caller walked away", MarkProviderError(context.Canceled), false, FailureOwn, FailureOwn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fmt.Errorf("translate chunk 0-2: %w", tc.err)
			assert.Equal(t, tc.quota, IsProviderQuota(err))
			assert.Equal(t, tc.platform, ClassifyFailure(err, true))
			assert.Equal(t, tc.workspace, ClassifyFailure(err, false))
		})
	}
}

// A provider the workspace configured that cannot do the work keeps its class
// through a wrap, and gives a reason with what to change.
func TestWorkspaceAIUnfitClass(t *testing.T) {
	err := fmt.Errorf("extract terms: %w", fmt.Errorf("%w: %w", ErrWorkspaceAIUnfit,
		&aiprovider.APIError{Provider: "openai", Status: 400, Body: "response_format is not supported"}))
	assert.Equal(t, FailureWorkspaceAIUnfit, ClassifyFailure(err, false))
	assert.Equal(t, ReasonWorkspaceAIUnfit, PublicReason(FailureWorkspaceAIUnfit, err.Error()))
}

// The workspace's own usage limit is its budget, told in its own words.
func TestUsageLimitClass(t *testing.T) {
	err := fmt.Errorf("workspace acme: %w", ErrUsageLimit)
	assert.Equal(t, FailureUsageLimit, ClassifyFailure(err, true))
	assert.Equal(t, FailureUsageLimit, ClassifyFailure(err, false))
	assert.False(t, IsProviderQuota(err))
	assert.Equal(t, ReasonUsageLimit, PublicReason(FailureUsageLimit, "workspace AI quota exceeded"))
}
