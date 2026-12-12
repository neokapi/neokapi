package resilience

import "regexp"

// The AI provider is the platform's dependency, not the customer's: its
// account, limits and error bodies are ours. A failure caused by it is told to
// the people waiting on the work in terms of what they can do, and the
// provider's own text stays in the job row and the server log, where an
// operator reads it.

const (
	// ReasonAIUnavailable is told when the provider's account quota is used
	// up. Every call fails until the quota resets or is raised.
	ReasonAIUnavailable = "The AI service is unavailable for now. Start the work again later."
	// ReasonAIBusy is told when the provider kept refusing calls for rate
	// limits after the retries ran out.
	ReasonAIBusy = "The AI service was too busy, even after several tries. Start the work again later."
	// ReasonAIError is told for any other error the provider answered with.
	ReasonAIError = "The AI service returned an error. Start the work again later."
)

// providerAPIError matches the way each provider client reports a refused
// call: "openai: API error 500: …", "anthropic: API error 400: …".
var providerAPIError = regexp.MustCompile(`(?i)\b[a-z][a-z0-9_-]*: api error \d{3}\b`)

// PublicReason is the reason a failure is given to the people waiting on the
// work. A provider failure becomes one of the Reason sentences; any other
// reason is the platform's own and is returned unchanged.
func PublicReason(msg string) string {
	switch ClassifyProviderLimit(msg) {
	case ProviderQuotaExhausted:
		return ReasonAIUnavailable
	case ProviderThrottled:
		return ReasonAIBusy
	}
	if providerAPIError.MatchString(msg) {
		return ReasonAIError
	}
	return msg
}
