package aiprovider

import (
	"net/http"
	"time"

	"github.com/neokapi/neokapi/core/httputil"
)

// chatRequestTimeout bounds one model request, retries included. Reasoning
// models answer a batch of 50 blocks in well over a minute, so the 30-second
// default of [httputil.NewResilientClient] times them out. The caller's
// context still applies.
const chatRequestTimeout = 5 * time.Minute

// newChatClient returns the retrying HTTP client a provider sends model
// requests through. A caller that paces the calls (Config.PacedByCaller) gets
// a client that leaves 429 responses to it.
func newChatClient(cfg Config) *http.Client {
	client := httputil.NewResilientClient()
	if cfg.PacedByCaller {
		client = httputil.NewResilientClientLeavingRateLimits()
	}
	client.Timeout = chatRequestTimeout
	return client
}
