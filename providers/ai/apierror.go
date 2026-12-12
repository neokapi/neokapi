package aiprovider

import "fmt"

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
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: API error %d: %s", e.Provider, e.Status, e.Body)
}

// HTTPStatus is the status the provider answered with.
func (e *APIError) HTTPStatus() int { return e.Status }

// HTTPStatus is the upstream HTTP status, or 0 when the failure carries none.
func (e *OllamaError) HTTPStatus() int { return e.Status }

// HTTPStatus is the upstream API status, or 0 when the failure carries none.
func (e *ClaudeCodeError) HTTPStatus() int { return e.Status }
