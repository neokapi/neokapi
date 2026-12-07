package mcp

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// extractParam extracts the value after a prefix from a URI.
// For "brand://profiles/abc123", extractParam(uri, "brand://profiles/") returns "abc123".
func extractParam(uri, prefix string) string {
	if !strings.HasPrefix(uri, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(uri, prefix)
	// Stop at any trailing slash or query string.
	if idx := strings.IndexAny(rest, "/?"); idx >= 0 {
		rest = rest[:idx]
	}
	return rest
}

// resolveProfile is a convenience wrapper around coreprofile.ResolveProfile
// that handles empty locale/channel gracefully. Prompt generators do not carry
// an author persona, so none is applied here.
func resolveProfile(profile *coreprofile.VoiceProfile, locale, channel string) *coreprofile.VoiceProfile {
	return coreprofile.ResolveProfile(profile, model.LocaleID(locale), channel, "")
}
