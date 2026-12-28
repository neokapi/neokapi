package resilience

import (
	"context"
	"errors"
	"regexp"
	"strconv"
)

// FailureClass says whose a failure is. It is decided once, where the failure
// happens, from the error's types, and stored beside the raw error text, so
// what the people waiting on the work are told, and whether a run pauses for
// it, never depends on parsing the text a provider chose to send back.
type FailureClass string

const (
	// FailureOwn is a failure of the work itself or of the platform's own
	// code: a file the format cannot read, a constraint the store refused.
	// Its message is the platform's own and is shown as it is.
	FailureOwn FailureClass = ""
	// FailurePlatformAI is the platform's AI account refusing calls: the
	// provider answered with a typed account-level status (401 or 403 on the
	// platform's credentials, 402, or 429 for an exhausted quota or rate
	// limit past the retries). No item caused it, so the run pauses and an
	// operator is told rather than the customer. Only this class pauses a
	// run, and only a typed status decides it, never the error's text, which
	// can carry the tenant's content.
	FailurePlatformAI FailureClass = "platform_ai"
	// FailureAIRejected is an AI service refusing this one request, such as
	// a validation error on content it cannot take. It is the item's failure.
	FailureAIRejected FailureClass = "ai_rejected"
	// FailureAIError is any other failure of an AI provider call: a server
	// error, a timeout, an open breaker, a reply that could not be read. It
	// says nothing about the account, so it is the item's failure, told in
	// plain terms without the provider's text.
	FailureAIError FailureClass = "ai_error"
	// FailureWorkspaceAI is the workspace's own AI provider failing, for a
	// workspace that brought its own key. Its account is the customer's.
	FailureWorkspaceAI FailureClass = "workspace_ai"
	// FailureWorkspaceAIUnfit is work that the workspace's own AI provider
	// cannot do (ErrWorkspaceAIUnfit): its model returns no structured
	// answers, or the provider cannot be used on this server. Another key or a
	// later attempt changes nothing; another model or provider does.
	FailureWorkspaceAIUnfit FailureClass = "workspace_ai_unfit"
	// FailureNeedsCredits is a job stopped because its workspace ran out of
	// credits for the platform's AI account (ErrNeedsCredits). What it
	// drafted before stays; the run holds the rest until the workspace has
	// credits again.
	FailureNeedsCredits FailureClass = "needs_credits"
	// FailureUsageLimit is a job refused before it started because its
	// workspace has used its monthly AI usage limit (ErrUsageLimit). The
	// limit is the server's own, so the failure is the workspace's budget,
	// not the work's.
	FailureUsageLimit FailureClass = "usage_limit"
	// FailureReadOnly is a job that did not start, or stopped, because its
	// workspace is read-only (ErrReadOnly): its trial or its subscription ended.
	// What the job wrote before stays.
	FailureReadOnly FailureClass = "workspace_read_only"
)

// ErrNeedsCredits stops platform AI work on a workspace whose credits are
// spent. ClassifyFailure gives it FailureNeedsCredits.
var ErrNeedsCredits = errors.New("the workspace is out of credits")

// ErrUsageLimit refuses AI work on a workspace that has used its monthly AI
// usage limit. ClassifyFailure gives it FailureUsageLimit.
var ErrUsageLimit = errors.New("the workspace has used its AI usage limit")

// ErrReadOnly stops work on a workspace that is read-only. ClassifyFailure gives
// it FailureReadOnly. The billing package's ReadOnlyError matches it.
var ErrReadOnly = errors.New("the workspace is read-only")

// ErrWorkspaceAIUnfit marks a failure as one of FailureWorkspaceAIUnfit. The
// caller marks it: a provider's error does not show what the work needs of the
// provider.
var ErrWorkspaceAIUnfit = errors.New("the workspace's AI provider cannot be used for this work")

// ProviderError marks an error as one an AI provider call returned. The guard
// every Bowrain provider sits behind (resilience/aiguard) wraps each failed
// call in it, so a failure is known to come from the provider whatever text
// the provider sent and however the callers above wrapped it.
type ProviderError struct{ Err error }

func (e *ProviderError) Error() string { return e.Err.Error() }
func (e *ProviderError) Unwrap() error { return e.Err }

// MarkProviderError wraps err as a provider failure. A nil error, a caller
// that walked away and an error already marked pass through unchanged.
func MarkProviderError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	if _, ok := errors.AsType[*ProviderError](err); ok {
		return err
	}
	return &ProviderError{Err: err}
}

// httpStatuser is a provider error that carries the HTTP status the provider
// answered with: aiprovider.APIError, OllamaError and ClaudeCodeError.
type httpStatuser interface{ HTTPStatus() int }

// awsStatuser is the AWS SDK's HTTP response error, which Bedrock returns
// under its smithy operation error.
type awsStatuser interface{ HTTPStatusCode() int }

// ClassifyFailure decides whose a failure is. platform says the work ran on
// the platform's AI account rather than a key the workspace brought.
//
// A provider's refusal for a used-up quota (IsProviderQuota) is the account's
// whatever status carried it: Bedrock answers its quota with a 400.
//
// It reads the error's types and never its text: the text can carry the
// tenant's content (a source string, a file name, a model's echo), and a
// tenant must not be able to word its way into the class that pauses the
// platform. A failure from a provider call is known by the aiguard mark, a
// breaker refusal, or a provider's typed error, and its typed HTTP status
// decides: an account-level status (accountStatus) is the account's, 400, 413
// and 422 refuse the request itself, and anything else, no status included,
// is FailureAIError. A failure with none of those types is the platform's
// own.
func ClassifyFailure(err error, platform bool) FailureClass {
	if errors.Is(err, ErrNeedsCredits) {
		return FailureNeedsCredits
	}
	if errors.Is(err, ErrUsageLimit) {
		return FailureUsageLimit
	}
	if errors.Is(err, ErrReadOnly) {
		return FailureReadOnly
	}
	if errors.Is(err, ErrWorkspaceAIUnfit) {
		return FailureWorkspaceAIUnfit
	}
	if err == nil || errors.Is(err, context.Canceled) || !fromProvider(err) {
		return FailureOwn
	}
	status := ProviderStatus(err)
	account := accountStatus(status) || IsProviderQuota(err)
	switch {
	case account && platform:
		return FailurePlatformAI
	case account:
		return FailureWorkspaceAI
	case requestRefused(status):
		return FailureAIRejected
	default:
		return FailureAIError
	}
}

// IsProviderQuota reports whether err is an AI provider refusing the call
// because the account's quota is used up, read from the provider's typed
// error and never from its text: a provider error whose structured body says
// insufficient_quota (aiprovider.APIError.QuotaExhausted), or the AWS error
// code ServiceQuotaExceededException that Bedrock answers a quota with. A
// rate limit is no quota: it clears in seconds.
func IsProviderQuota(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || !fromProvider(err) {
		return false
	}
	var q quotaReporter
	if errors.As(err, &q) && q.QuotaExhausted() {
		return true
	}
	var coded awsCoded
	return errors.As(err, &coded) && coded.ErrorCode() == bedrockQuotaCode
}

// quotaReporter is a provider error that says whether it refused for a
// used-up quota: aiprovider.APIError.
type quotaReporter interface{ QuotaExhausted() bool }

// awsCoded is the AWS SDK's API error, which names the service's error code.
type awsCoded interface{ ErrorCode() string }

// bedrockQuotaCode is the error code Bedrock answers a call over a service
// quota with.
const bedrockQuotaCode = "ServiceQuotaExceededException"

// accountStatus reports whether a provider's status speaks for the account
// rather than for one request or one moment: refused credentials (401, 403),
// payment required (402), or a quota or rate limit (429). A 429 reaches a
// terminal failure only after the worker's retries.
func accountStatus(status int) bool {
	switch status {
	case 401, 402, 403, 429:
		return true
	}
	return false
}

func fromProvider(err error) bool {
	if IsUnavailable(err) {
		return true
	}
	if _, ok := errors.AsType[*ProviderError](err); ok {
		return true
	}
	var hs httpStatuser
	if errors.As(err, &hs) {
		return true
	}
	var aws awsStatuser
	return errors.As(err, &aws)
}

// ProviderStatus is the HTTP status a provider's typed error carries, or 0.
func ProviderStatus(err error) int {
	var hs httpStatuser
	if errors.As(err, &hs) && hs.HTTPStatus() != 0 {
		return hs.HTTPStatus()
	}
	var aws awsStatuser
	if errors.As(err, &aws) && aws.HTTPStatusCode() != 0 {
		return aws.HTTPStatusCode()
	}
	return 0
}

// requestRefused reports whether a status refuses the request itself rather
// than saying anything about the service or the account.
func requestRefused(status int) bool {
	switch status {
	case 400, 413, 422:
		return true
	}
	return false
}

// providerStatusText matches the status in the two ways provider failures are
// spelled when only the text survives: the provider clients' "openai: API
// error 500" and the AWS SDK's "https response error StatusCode: 400".
var providerStatusText = regexp.MustCompile(`(?i)(?:\b[a-z][a-z0-9_-]*: api error|https response error statuscode:)\s*(\d{3})\b`)

func textStatus(msg string) int {
	m := providerStatusText.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// ClassifyFailureText classifies a failure from its text alone, for wording
// only: PublicReason uses it to keep a provider's text away from a failure
// recorded without a class (a row written before the class was stored, or a
// queue whose rows carry none). It never decides a pause or an outage: text
// can carry the tenant's content.
func ClassifyFailureText(msg string) FailureClass {
	if msg == "" {
		return FailureOwn
	}
	if ClassifyProviderLimit(msg) != NoProviderLimit {
		return FailurePlatformAI
	}
	status := textStatus(msg)
	switch {
	case status == 0:
		return FailureOwn
	case accountStatus(status):
		return FailurePlatformAI
	case requestRefused(status):
		return FailureAIRejected
	default:
		return FailureAIError
	}
}
