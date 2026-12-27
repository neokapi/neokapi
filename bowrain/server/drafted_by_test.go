package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A run's log names the provider and model that draft it: the workspace's own
// config when it has one, the platform's otherwise, and pseudo-ai says that
// nothing runs and nothing is billed.
func TestDraftedByMessage(t *testing.T) {
	proj := &platstore.Project{ID: "proj-1", WorkspaceID: "ws-1"}
	saved := func(cfg *bstore.ProviderConfig) func(context.Context, string) (bstore.ProviderConfig, error) {
		return func(context.Context, string) (bstore.ProviderConfig, error) {
			if cfg == nil {
				return bstore.ProviderConfig{}, bstore.ErrProviderConfigNotFound
			}
			return *cfg, nil
		}
	}
	platform := platformconfig.NewInMemoryService(
		platformconfig.Defaults{AIProvider: "bedrock", AIDefaultModel: "eu.anthropic.claude-sonnet-4-6"}, nil)

	tests := []struct {
		name string
		s    *Server
		want string
	}{
		{
			name: "the workspace's pseudo-ai config",
			s:    &Server{latestProviderConfig: saved(&bstore.ProviderConfig{Type: "pseudo-ai"})},
			want: "Drafting with pseudo-ai: simulated, no language model runs and nothing is billed",
		},
		{
			name: "the workspace's own key",
			s:    &Server{latestProviderConfig: saved(&bstore.ProviderConfig{Type: "openai", Model: "gpt-6.1-terra"})},
			want: "Drafting with openai (gpt-6.1-terra)",
		},
		{
			name: "a provider that could not be read",
			s:    &Server{latestProviderConfig: unreadKey, PlatformConfig: platform},
			want: "The AI provider configured for this workspace could not be read. It is read again before anything is drafted.",
		},
		{
			name: "the platform provider",
			s:    &Server{latestProviderConfig: saved(nil), PlatformConfig: platform},
			want: "Drafting with bedrock (eu.anthropic.claude-sonnet-4-6)",
		},
		{
			name: "no platform settings service: the job's own model",
			s:    &Server{latestProviderConfig: saved(nil)},
			want: "Drafting with platform (" + platformJobModel + ")",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.s.draftedByMessage(t.Context(), proj))
		})
	}
}

// A run names its drafting provider once, however many passes and locales it
// drafts, and a later run with the same id after the terminal state names it
// again.
func TestFirstDraftIsOncePerRun(t *testing.T) {
	o := newConvergenceOrchestrator(&Server{})
	assert.True(t, o.firstDraft("run-1"))
	assert.False(t, o.firstDraft("run-1"))
	assert.True(t, o.firstDraft("run-2"))
	o.takeRunTokens("run-1")
	assert.True(t, o.firstDraft("run-1"))
}
