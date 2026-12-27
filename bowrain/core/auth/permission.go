package auth

import (
	"strconv"
	"strings"
)

// Permission represents a single capability that can be granted via a role template.
// Permissions are stored as a bitmask for O(1) checks and compact storage.
type Permission uint64

const (
	PermViewContent      Permission = 1 << iota // View source and target content
	PermEditSource                              // Edit source text
	PermTranslate                               // Add/edit translations (language-scoped)
	PermReview                                  // Approve/reject translations (language-scoped)
	PermManageTerms                             // Edit terminology
	PermManageMemory                            // Edit content memory
	PermRunFlows                                // Execute processing flows
	PermManageFiles                             // Upload/delete files (items)
	PermManageStreams                           // Create/merge/delete streams
	PermManageConnectors                        // Configure connectors
	PermManageAutomation                        // Create/edit automation rules
	PermManageMembers                           // Add/remove project members
	PermManageProject                           // Edit project settings, archive
	PermManageVoice                             // Edit voice profiles
	PermManageAssets                            // Upload/delete media assets
	PermAuditRead                               // Read the audit log
	PermRollbackChanges                         // Roll back / restore content to a prior state

	permCount = iota
)

// PermAll is the union of all defined permissions.
const PermAll Permission = (1 << permCount) - 1

// Has reports whether p includes all bits in required.
func (p Permission) Has(required Permission) bool {
	return p&required == required
}

// LanguageScoped reports whether the permission is language-scoped.
// Language-scoped permissions are restricted by the user's assigned languages.
func (p Permission) LanguageScoped() bool {
	return p == PermTranslate || p == PermReview
}

// CoordinateScoped reports whether the permission narrows by region: the powers
// that decide what governs content at a point, rather than what the content is.
//
// The distinction from LanguageScoped is not cosmetic. Language scopes a
// *permission* — translating into German and into Japanese are different acts.
// Brand, product and channel scope *which content* the same act may be performed
// on. A grant can carry both, and they are checked separately.
func (p Permission) CoordinateScoped() bool {
	return p == PermReview || p == PermManageVoice || p == PermManageTerms
}

// EditorPermissions are the permissions that change the rules for content: the
// voice and the terms. Whoever has one of them is an editor (IsEditor).
//
// PermReview can be limited to a part of the content too, and is left out:
// a reviewer works by the rules and does not change them.
const EditorPermissions = PermManageVoice | PermManageTerms

// IsEditor reports whether somebody with these permissions is an editor: they
// may change the voice or the terms, in all of the content or in a part of it.
// The owner and the admins of a workspace have every permission, so they are
// editors.
//
// Nothing records that somebody is an editor. It follows from the permissions,
// so it always agrees with what the person may do.
func IsEditor(perms Permission) bool {
	return perms&EditorPermissions != 0
}

// IsLimitedEditor reports whether a grant makes somebody an editor of a part of
// the content only, such as one brand.
func IsLimitedEditor(perms Permission, reach CoordinateReach) bool {
	return IsEditor(perms) && !reach.Unconstrained()
}

// IsCustodian is IsLimitedEditor under the name that the seat count of the
// server uses (bowrain/server/custodian_seats.go).
func IsCustodian(perms Permission, reach CoordinateReach) bool {
	return IsLimitedEditor(perms, reach)
}

// permNames maps each single-bit permission to its string name.
var permNames = [permCount]string{
	"view_content",
	"edit_source",
	"translate",
	"review",
	"manage_terms",
	"manage_memory",
	"run_flows",
	"manage_files",
	"manage_streams",
	"manage_connectors",
	"manage_automation",
	"manage_members",
	"manage_project",
	"manage_voice",
	"manage_assets",
	"audit_read",
	"rollback_changes",
}

// permLookup maps permission string names to their bitmask values.
var permLookup = func() map[string]Permission {
	m := make(map[string]Permission, permCount)
	for i := range permCount {
		m[permNames[i]] = 1 << i
	}
	return m
}()

// Strings returns the human-readable names of all set permission bits.
func (p Permission) Strings() []string {
	var out []string
	for i := range permCount {
		if p&(1<<i) != 0 {
			out = append(out, permNames[i])
		}
	}
	return out
}

// String returns a comma-separated list of permission names.
func (p Permission) String() string {
	return strings.Join(p.Strings(), ",")
}

// UnknownPermissionError names what ParsePermissions was given and is no
// permission.
type UnknownPermissionError struct{ Names []string }

func (e *UnknownPermissionError) Error() string {
	quoted := make([]string, len(e.Names))
	for i, n := range e.Names {
		quoted[i] = strconv.Quote(n)
	}
	noun := "permission"
	if len(e.Names) > 1 {
		noun = "permissions"
	}
	return "unknown " + noun + " " + strings.Join(quoted, ", ") + "; the permissions are " + strings.Join(permNames[:], ", ")
}

// ParsePermissions converts permission names to a combined Permission bitmask. A
// name that is no permission is an *UnknownPermissionError: a rule or a role
// without it would be stored as if nobody had asked for it.
func ParsePermissions(names []string) (Permission, error) {
	var p Permission
	var unknown []string
	for _, name := range names {
		bit, ok := permLookup[name]
		if !ok {
			unknown = append(unknown, name)
		}
		p |= bit
	}
	if len(unknown) > 0 {
		return 0, &UnknownPermissionError{Names: unknown}
	}
	return p, nil
}
