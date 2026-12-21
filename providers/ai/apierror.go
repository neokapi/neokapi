package aiprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// APIError is a call an AI provider's HTTP API answered with a status other
// than 200. It keeps the provider's own response body, which can name the
// account, its limits and its billing pages: a caller that shows a failure to
// someone other than the account's owner reads Status, never Body.
type APIError struct {
	// Provider names the provider that answered, as its error prefix does.
	Provider string
	// Status is the HTTP status the provider answered with.
	Status int
	// Body is the provider's response body, unchanged.
	Body string
	// Wait is how long the provider asked the caller to wait before the
	// next call, read from the response's headers (see
	// retryAfterFromHeader). Zero when the provider named no wait.
	Wait time.Duration
}

// newAPIError is the error for a response with a status other than 200.
func newAPIError(provider string, resp *http.Response, body []byte) *APIError {
	return &APIError{
		Provider: provider,
		Status:   resp.StatusCode,
		Body:     string(body),
		Wait:     retryAfterFromHeader(resp.Header, time.Now()),
	}
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: API error %d: %s", e.Provider, e.Status, e.Body)
}

// HTTPStatus is the status the provider answered with.
func (e *APIError) HTTPStatus() int { return e.Status }

// QuotaExhausted reports whether the provider refused the call because the
// account's quota is used up: a 429 whose JSON error object has the type or
// code insufficient_quota, as OpenAI and the providers that copy its error
// shape send for an account with no remaining balance or spend limit. It reads
// the provider's structured fields, never the message text.
func (e *APIError) QuotaExhausted() bool {
	if e.Status != http.StatusTooManyRequests {
		return false
	}
	var body struct {
		Error struct {
			Type string `json:"type"`
			Code any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(e.Body), &body) != nil {
		return false
	}
	code, _ := body.Error.Code.(string)
	return body.Error.Type == insufficientQuota || code == insufficientQuota
}

// insufficientQuota is the error type OpenAI gives a call refused for a used-up
// quota.
const insufficientQuota = "insufficient_quota"

// HTTPStatus is the upstream HTTP status, or 0 when the failure carries none.
func (e *OllamaError) HTTPStatus() int { return e.Status }

// HTTPStatus is the upstream API status, or 0 when the failure carries none.
func (e *ClaudeCodeError) HTTPStatus() int { return e.Status }

// RetryAfter is the wait the provider asked for, or zero. A rate limiter
// reads it through an interface, from whichever provider error it holds.
func (e *APIError) RetryAfter() time.Duration { return e.Wait }

// RetryAfter is the wait the server asked for, or zero.
func (e *OllamaError) RetryAfter() time.Duration { return e.Wait }

// retryAfterFromHeader reads the wait a response asks for. retry-after-ms,
// which OpenAI and Azure OpenAI send, is read first because it is the more
// precise. Retry-After is read as seconds or as an HTTP date (RFC 9110,
// section 10.2.3), measured from now. A missing, unreadable, negative or past
// value is zero.
func retryAfterFromHeader(h http.Header, now time.Time) time.Duration {
	if v := strings.TrimSpace(h.Get("retry-after-ms")); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil && ms > 0 {
			return time.Duration(ms * float64(time.Millisecond))
		}
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs * float64(time.Second))
	}
	if at, err := http.ParseTime(v); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}
