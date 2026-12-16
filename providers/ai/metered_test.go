package aiprovider

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsMetered_FreeProvidersAreNotMetered(t *testing.T) {
	for _, id := range []ProviderID{PseudoAI, Demo, Ollama} {
		assert.False(t, IsMetered(id), "%s costs nothing per call", id)
	}
}

func TestIsMetered_HostedProvidersAreMetered(t *testing.T) {
	for _, id := range []ProviderID{Anthropic, OpenAI, Gemini, AzureOpenAI, ClaudeCode, "azure_openai"} {
		assert.True(t, IsMetered(id), "%s bills its calls", id)
	}
}

func TestIsMetered_AnUnknownProviderIsMetered(t *testing.T) {
	assert.True(t, IsMetered(""))
	assert.True(t, IsMetered("no-such-provider"))
}
