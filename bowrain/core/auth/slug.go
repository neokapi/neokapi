package auth

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// slugPattern matches valid slugs: lowercase alphanumeric + hyphens, 2-64 chars,
// no leading/trailing hyphens, no consecutive hyphens.
var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// apiRouteSlugs are the words an address under /api/v1/ has in the place of a
// workspace. Routes that moved into /info stay in the list, so an older client
// learns that the endpoint is gone and not that a workspace is missing.
var apiRouteSlugs = map[string]bool{
	"auth":       true,
	"admin":      true,
	"health":     true,
	"ready":      true,
	"info":       true,
	"pulse":      true,
	"badges":     true,
	"join":       true,
	"webhooks":   true,
	"workspaces": true,
	"projects":   true,
	"connectors": true,
	"config":     true,
	"formats":    true,
	"tools":      true,
	"locales":    true,
	"fetch":      true,
	"publish":    true,
	"_":          true,
}

// webAddressSlugs are the words an address of the web app has in the place of a
// workspace: its own pages, and the files and services on the same host. A
// workspace of that name could not be opened in the web app.
// TestNoWorkspaceTakesAnAddressOfOurs holds both lists to the routes.
var webAddressSlugs = map[string]bool{
	"account":      true,
	"api":          true,
	"assets":       true,
	"claim":        true,
	"device":       true,
	"github":       true,
	"join":         true,
	"mcp":          true,
	"metrics":      true,
	"ph":           true,
	"pricing":      true,
	"settings":     true,
	"translations": true,
	"welcome":      true,
}

// ReservedProjectSlugs are workspace-level route segments that cannot be used
// as project slugs.
var ReservedProjectSlugs = map[string]bool{
	"members":   true,
	"invites":   true,
	"roles":     true,
	"tokens":    true,
	"billing":   true,
	"audit-log": true,
	"providers": true,
	// Both vocabularies stay reserved: the routes still use the legacy segments
	// (a URL is a contract), and the new names must not become claimable before
	// the routes move.
	"termbase":                 true,
	"terms":                    true,
	"translation-memory":       true,
	"content-memory":           true,
	"connectors":               true,
	"tasks":                    true,
	"jobs":                     true,
	"ai-usage":                 true,
	"graph":                    true,
	"activities":               true,
	"notifications":            true,
	"notification-preferences": true,
	"digest-settings":          true,
	"voice-profiles":           true,
	"context-scans":            true,
	"archived-projects":        true,
	"projects":                 true,
	"streams":                  true,
	"tags":                     true,
	"refs":                     true,
	"blocks":                   true,
	"items":                    true,
	"sync":                     true,
	"actions":                  true,
	"assets":                   true,
	"collections":              true,
	"preview":                  true,
	"word-count":               true,
	"review-queue":             true,
	"voice":                    true,
	"collab":                   true,
	"dashboard":                true,
	"automations":              true,
	"settings":                 true,
}

// ValidateSlug checks that a slug meets format requirements.
func ValidateSlug(slug string) error {
	if len(slug) < 2 {
		return errors.New("slug must be at least 2 characters")
	}
	if len(slug) > 64 {
		return errors.New("slug must be at most 64 characters")
	}
	if strings.Contains(slug, "--") {
		return errors.New("slug must not contain consecutive hyphens")
	}
	if !slugPattern.MatchString(slug) {
		return errors.New("slug must contain only lowercase alphanumeric characters and hyphens, and must not start or end with a hyphen")
	}
	return nil
}

// ValidateWorkspaceSlug validates the slug of a new workspace, or the new slug
// of one that exists (format + reserved name check).
func ValidateWorkspaceSlug(slug string) error {
	if err := ValidateSlug(slug); err != nil {
		return err
	}
	if IsReservedWorkspaceSlug(slug) {
		return fmt.Errorf("%q is reserved. Choose another name for the address of the workspace", slug)
	}
	return nil
}

// IsReservedWorkspaceSlug reports whether slug is a word that an address of
// Bowrain has in the place of a workspace.
func IsReservedWorkspaceSlug(slug string) bool {
	return apiRouteSlugs[slug] || webAddressSlugs[slug]
}

// IsAPIRouteSlug reports whether slug is a word that an API address has in the
// place of a workspace.
func IsAPIRouteSlug(slug string) bool { return apiRouteSlugs[slug] }

// ValidateProjectSlug validates a project slug (format + reserved name check).
func ValidateProjectSlug(slug string) error {
	if err := ValidateSlug(slug); err != nil {
		return err
	}
	if ReservedProjectSlugs[slug] {
		return fmt.Errorf("slug %q is reserved and cannot be used as a project name", slug)
	}
	return nil
}

// SuggestSlug derives a candidate workspace slug from an email address by
// taking the local part, lowercasing it, and replacing common non-slug
// characters with hyphens. The result is not guaranteed to pass
// ValidateWorkspaceSlug (e.g. emails starting with a digit-only prefix may
// fail other rules); callers should validate and fall back as needed.
func SuggestSlug(email string) string {
	local, _, _ := strings.Cut(email, "@")
	slug := strings.ToLower(local)
	slug = strings.NewReplacer(".", "-", "_", "-", "+", "-").Replace(slug)
	// Trim leading/trailing hyphens.
	slug = strings.Trim(slug, "-")
	// Collapse repeated hyphens to a single hyphen.
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	return slug
}
