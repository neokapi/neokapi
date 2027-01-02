package jobs

import (
	"context"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ProviderSource identifies where a resolved translation provider's key came
// from. It is the hybrid-AI (Epic 004) billing gate: only the platform-held key
// is metered in credits; a workspace-supplied BYO key burns no credits (usage is
// still recorded to ai_usage as an abuse cap by the quota store).
//
// This type and ResolvedProvider are the shared handshake between the provider
// resolve path (agent A) and the billing deduction (agent B): resolveProvider
// classifies the Source, and the billing hook deducts only when
// Source == ProviderSourcePlatform.
type ProviderSource string

const (
	// ProviderSourcePlatform is the shared platform-held key (metered in credits).
	ProviderSourcePlatform ProviderSource = "platform"
	// ProviderSourceBYO is a per-workspace bring-your-own key (never metered).
	ProviderSourceBYO ProviderSource = "byo"
)

// ResolvedProvider is the outcome of resolving a job's translation provider: the
// LLM to translate with and the source that decides billing. The LLM is paced
// by the process's shared rate limiter (AIRateLimiter), not per job.
type ResolvedProvider struct {
	LLM    aiprovider.LLMProvider
	Source ProviderSource
	// Provider is the provider type the LLM was built from. It decides
	// whether the job's calls are metered (Metered).
	Provider aiprovider.ProviderID
	// Model is the model the calls use. The usage of a job is recorded under
	// it, not under the model the job requested, because the platform's own
	// setting wins over that one.
	Model string
}

// Metered reports whether the job's calls count against the workspace's AI
// quota and its credits. A provider that costs nothing (aiprovider.IsMetered)
// is neither counted nor refused.
func (r ResolvedProvider) Metered() bool {
	return aiprovider.IsMetered(r.Provider)
}

// SpendsCredits reports whether the workspace pays for the calls with its
// credits: the calls run on the platform's account and cost something. The
// worker takes credits by it, and the estimate of a run shows them by it.
func (r ResolvedProvider) SpendsCredits() bool {
	return r.Source == ProviderSourcePlatform && r.Metered()
}

// ProviderConfigResolver resolves a saved per-workspace provider config by id,
// scoped to the durable workspace id, returning the decrypted key plus provider
// settings. *store.ProviderConfigStore satisfies it; a fake is used in unit
// tests. Replaces the machine-global keychain CredStore for resolving worker
// translation providers. Scoping is by durable workspace_id only, never by the
// mutable, reusable workspace slug (a slug alone must never authorize secret
// retrieval).
type ProviderConfigResolver interface {
	Resolve(ctx context.Context, workspaceID, id string) (bstore.ProviderConfig, error)
}
