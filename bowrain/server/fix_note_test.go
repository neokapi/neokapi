package server

import (
	"errors"
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/host/reviewdeck"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
)

// The note that says why a kind of fix candidate is missing holds nothing of
// what a store or an AI provider said.
func TestFixNote(t *testing.T) {
	const secret = "account acme-prod, request req_8f1"
	provider := func(status int) error {
		return fmt.Errorf("ai rewrite: %w", &aiprovider.APIError{Provider: "openai", Status: status, Body: secret})
	}
	for _, tc := range []struct {
		name string
		kind reviewdeck.FixKind
		err  error
		want string
	}{
		{"a content memory that fails", reviewdeck.FixMemory, errors.New("query exact variant: " + secret), "the content memory could not be read; try again"},
		{"no provider", reviewdeck.FixAI, fmt.Errorf("chain: %w", refusal.New("no AI provider is configured for this workspace")), "no AI rewrite: no AI provider is configured for this workspace"},
		{"an answer with nothing in it", reviewdeck.FixAI, reviewdeck.ErrEmptyRewrite, "no AI rewrite: " + reviewdeck.ErrEmptyRewrite.Error()},
		{"refused credentials", reviewdeck.FixAI, provider(401), "no AI rewrite: " + resilience.ReasonAIUnavailable},
		{"a refused request", reviewdeck.FixAI, provider(400), "no AI rewrite: " + resilience.ReasonAIRejected},
		{"a provider that fails", reviewdeck.FixAI, provider(500), "no AI rewrite: " + resilience.ReasonAIError},
		{"a failure of our own", reviewdeck.FixAI, errors.New("read the provider key: " + secret), "no AI rewrite could be made; try again"},
	} {
		got := fixNote(t.Context(), "p1", tc.kind, tc.err)
		assert.Equal(t, tc.want, got, tc.name)
		assert.NotContains(t, got, "acme", tc.name)
	}
}
