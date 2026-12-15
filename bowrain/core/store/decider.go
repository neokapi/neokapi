package store

import (
	"strings"

	"github.com/neokapi/neokapi/core/state"
)

// DeciderRole classifies a decision identity: "human" for a person (an empty
// identity or a member's), "ai" for "ai/<model>" (autonomous), "agent" for
// "agent/<client>" (acting for a person) and "tool" for "tool/<name>" (a tool
// under a member's tool token).
func DeciderRole(by string) string {
	switch {
	case strings.HasPrefix(by, state.AIIdentityPrefix):
		return "ai"
	case strings.HasPrefix(by, "agent/"):
		return "agent"
	case strings.HasPrefix(by, "tool/"):
		return "tool"
	default:
		return "human"
	}
}
