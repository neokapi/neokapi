package resilience

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPublicReason(t *testing.T) {
	for _, tc := range []struct{ name, msg, want string }{
		{
			"an exhausted account says nothing about the account",
			`translate chunk 0-2: translate batch: openai: API error 429: { "error": { "message": "Your organization has reached its configured enforced spend limit. Update your limit at https://platform.openai.com/settings/organization/limits.", "type": "insufficient_quota" } }`,
			ReasonAIUnavailable,
		},
		{"a daily quota", "bedrock: ThrottlingException: Too many tokens per day", ReasonAIUnavailable},
		{"throttling after retries", "translate batch: openai: API error 429: Rate limit reached for requests", ReasonAIBusy},
		{"another provider error", `translate batch: anthropic: API error 500: {"type":"error","error":{"type":"api_error"}}`, ReasonAIError},
		{"the platform's own reason is kept", "workspace AI quota exceeded", "workspace AI quota exceeded"},
		{"a file the format cannot read is kept", "read docs/a.md: unexpected end of front matter", "read docs/a.md: unexpected end of front matter"},
		{"no reason stays empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, PublicReason(tc.msg))
		})
	}
}
