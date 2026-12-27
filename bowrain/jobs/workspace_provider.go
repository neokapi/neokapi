package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// WorkspaceProviderStore finds and resolves the AI provider configs a
// workspace has saved for its own key. *store.ProviderConfigStore satisfies it.
type WorkspaceProviderStore interface {
	ProviderConfigResolver
	// Latest returns the workspace's most recently updated config, without its
	// key, or store.ErrProviderConfigNotFound when it has saved none.
	Latest(ctx context.Context, workspaceID string) (bstore.ProviderConfig, error)
}

// BYOModel is the model work on a saved provider config uses: the config's own
// model when set, otherwise the provider's catalogued default model. An unknown
// provider type yields "", which leaves the provider to pick its default.
func BYOModel(cfg bstore.ProviderConfig) string {
	if cfg.Model != "" {
		return cfg.Model
	}
	if info, ok := aiprovider.ProviderInfoFor(aiprovider.ProviderID(cfg.Type)); ok {
		return info.DefaultModel
	}
	return ""
}

// workspaceProvider is the provider a workspace saved for its own key, ready
// for a job that reads or proposes terms.
type workspaceProvider struct {
	ResolvedProvider
	// Model is the model the job's calls use (BYOModel).
	Model string
}

// ownWorkspaceProvider builds the provider a workspace saved for its own key.
// Of several it takes the most recently updated one, as drafting does. ok is
// false when the workspace saved none, or when no store is wired, and the job
// runs on the platform.
//
// A saved provider that cannot be read or built is an error and never a reason
// to run on the platform, which would spend credits. A failed read is
// *ProviderUnreadError, which a worker tries again. A provider this server
// cannot use is an *ownProviderError.
//
// Each provider is paced under a rate limit key of its own (BYORateKey).
func ownWorkspaceProvider(ctx context.Context, store WorkspaceProviderStore, pseudo PseudoAIAccess, workspaceID string) (workspaceProvider, bool, error) {
	if store == nil || workspaceID == "" {
		return workspaceProvider{}, false, nil
	}
	latest, err := store.Latest(ctx, workspaceID)
	if errors.Is(err, bstore.ErrProviderConfigNotFound) {
		return workspaceProvider{}, false, nil
	}
	if err != nil {
		return workspaceProvider{}, false, providerUnread(ctx, workspaceID, err)
	}
	// A config removed after Latest returned it is read again on the next
	// attempt, which finds the one in use then.
	cfg, err := store.Resolve(ctx, workspaceID, latest.ID)
	if err != nil {
		return workspaceProvider{}, false, providerUnread(ctx, workspaceID, fmt.Errorf("resolve provider config %q: %w", latest.ID, err))
	}
	if err := pseudo.CheckProvider(cfg.Type, workspaceID); err != nil {
		return workspaceProvider{}, false, &ownProviderError{err: fmt.Errorf("%w: %w", resilience.ErrWorkspaceAIUnfit, err)}
	}
	model := BYOModel(cfg)
	prov, err := newLimitedProvider(aiprovider.ProviderID(cfg.Type), aiprovider.Config{
		APIKey:  cfg.APIKey,
		Model:   model,
		BaseURL: cfg.BaseURL,
	}, BYORateKey(cfg.ID))
	if err != nil {
		return workspaceProvider{}, false, &ownProviderError{err: fmt.Errorf("%w: build provider %q: %w", resilience.ErrWorkspaceAIUnfit, cfg.Type, err)}
	}
	return workspaceProvider{
		LLM:      prov,
		Source:   ProviderSourceBYO,
		Provider: aiprovider.ProviderID(cfg.Type),
		Model:    model,
	}, true, nil
}

// ProviderUnreadError reports that the AI provider a workspace saved could not
// be read. Its text leaves out what the store returned; Unwrap returns that.
type ProviderUnreadError struct{ Err error }

func (e *ProviderUnreadError) Error() string {
	return "the AI provider configured for this workspace could not be read"
}

func (e *ProviderUnreadError) Unwrap() error { return e.Err }

// providerUnread logs what the store returned, and returns the error a job
// ends with.
func providerUnread(ctx context.Context, workspaceID string, err error) error {
	slog.WarnContext(ctx, "the workspace's AI provider could not be read", "workspace_id", workspaceID, "error", err)
	return &ProviderUnreadError{Err: err}
}

// ownProviderError is a failure of work that ran on the AI provider the
// workspace configured. Whose the failure is depends on that: the same status
// from the platform's provider is the platform's outage.
type ownProviderError struct{ err error }

func (e *ownProviderError) Error() string { return e.err.Error() }
func (e *ownProviderError) Unwrap() error { return e.err }

// ownProviderFailure marks err, which ended a job that reads or proposes terms
// on the workspace's own provider. A request the provider does not accept and
// an answer that is no JSON are the provider's too
// (resilience.ErrWorkspaceAIUnfit): these jobs send every provider the same
// request, for a structured answer.
func ownProviderFailure(err error) error {
	if err == nil {
		return nil
	}
	if own, ok := errors.AsType[*ownProviderError](err); ok {
		return own
	}
	if providerUnfit(err) {
		err = fmt.Errorf("%w: %w", resilience.ErrWorkspaceAIUnfit, err)
	}
	return &ownProviderError{err: err}
}

// providerUnfit reports whether err is a provider that cannot do the work, as
// opposed to an account or a service that fails.
func providerUnfit(err error) bool {
	if resilience.IsProviderQuota(err) {
		return false
	}
	switch resilience.ProviderStatus(err) {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusNotImplemented:
		return true
	}
	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return true
	}
	_, ok := errors.AsType[*json.UnmarshalTypeError](err)
	return ok
}

// ownProviderClass returns the class of a failure of the workspace's own
// provider. ok is false for every other failure.
func ownProviderClass(err error) (class resilience.FailureClass, ok bool) {
	own, ok := errors.AsType[*ownProviderError](err)
	if !ok {
		return resilience.FailureOwn, false
	}
	return resilience.ClassifyFailure(own.err, false), true
}
