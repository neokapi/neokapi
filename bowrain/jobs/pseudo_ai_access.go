package jobs

import (
	"fmt"
	"strings"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// PseudoAIWorkspacesEnv names the environment variable that lists, by
// workspace id, the workspaces allowed a provider config of type pseudo-ai.
// The server reads it to accept or refuse a saved config, and the workers read
// it again before they build the provider, so a config saved while a workspace
// was listed stops working once it is not.
const PseudoAIWorkspacesEnv = "BOWRAIN_PSEUDO_AI_WORKSPACES"

// PseudoAIAccess is the set of workspace ids allowed the pseudo-ai provider.
// The zero value allows none. The list names workspace ids rather than slugs
// because a slug can be renamed and reused, and access must not follow it.
type PseudoAIAccess struct {
	ids map[string]bool
}

// ParsePseudoAIAccess reads a list of workspace ids separated by commas or
// whitespace.
func ParsePseudoAIAccess(s string) PseudoAIAccess {
	a := PseudoAIAccess{ids: map[string]bool{}}
	for _, id := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		a.ids[id] = true
	}
	return a
}

// Allows reports whether a workspace may use the pseudo-ai provider.
func (a PseudoAIAccess) Allows(workspaceID string) bool {
	return workspaceID != "" && a.ids[workspaceID]
}

// Len is the number of workspaces allowed.
func (a PseudoAIAccess) Len() int { return len(a.ids) }

// CheckProvider refuses a provider type the workspace may not use. Only
// pseudo-ai is restricted; every other type passes.
func (a PseudoAIAccess) CheckProvider(providerType, workspaceID string) error {
	if aiprovider.ProviderID(providerType) != aiprovider.PseudoAI || a.Allows(workspaceID) {
		return nil
	}
	return fmt.Errorf("the pseudo-ai provider is not enabled for this workspace; the operator lists the workspaces that may use it in %s",
		PseudoAIWorkspacesEnv)
}
