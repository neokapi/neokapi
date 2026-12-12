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
	// FailurePlatformAI is the platform's AI service refusing calls for a
	// reason that is the platform's: its account quota or spend limit is used
	// up, it rate limited past the retries, it answered with a server error,
	// or it refused the platform's credentials or model. No item caused it,
	// and every other call meets it too, so the run pauses and an operator is
	// told rather than the customer.
	FailurePlatformAI FailureClass = "platform_ai"
	// FailureAIRejected is an AI service refusing this one request, such as
	// a validation error on content it cannot take. It is the item's failure.
	FailureAIRejected FailureClass = "ai_rejected"
	// FailureWorkspaceAI is the workspace's own AI provider failing, for a
	// workspace that brought its own key. Its account is the customer's.
	FailureWorkspaceAI FailureClass = "workspace_ai"
)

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
// A failure from a provider call is known by its types: the aiguard mark, a
// breaker refusal, or a provider's typed error. Its HTTP status decides
// between the provider and the item: 400, 413 and 422 refuse the request
// itself; anything else, an unknown status included, is the service's. A
// failure with none of those types is the platform's own unless its text
// reads as an account limit (ClassifyProviderLimit), which covers errors a
// provider path returns without the guard.
func ClassifyFailure(err error, platform bool) FailureClass {
	if err == nil {
		return FailureOwn
	}
	service := FailureWorkspaceAI
	if platform {
		service = FailurePlatformAI
	}
	if errors.Is(err, context.Canceled) {
		return FailureOwn
	}
	if !fromProvider(err) {
		if ClassifyProviderLimit(err.Error()) != NoProviderLimit {
			return service
		}
		return FailureOwn
	}
	if ClassifyProviderLimit(err.Error()) != NoProviderLimit {
		return service
	}
	if requestRefused(statusOf(err)) {
		return FailureAIRejected
	}
	return service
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

func statusOf(err error) int {
	var hs httpStatuser
	if errors.As(err, &hs) && hs.HTTPStatus() != 0 {
		return hs.HTTPStatus()
	}
	var aws awsStatuser
	if errors.As(err, &aws) && aws.HTTPStatusCode() != 0 {
		return aws.HTTPStatusCode()
	}
	return textStatus(err.Error())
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

// ClassifyFailureText classifies a failure from its text alone. It is the
// fallback for a failure recorded without a class: a row written before the
// class was stored, or a queue whose rows do not carry one. It reads the text
// as the platform's account, the only one the platform holds by default.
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
	case requestRefused(status):
		return FailureAIRejected
	default:
		return FailurePlatformAI
	}
}
