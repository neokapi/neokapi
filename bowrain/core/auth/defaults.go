package auth

import (
	"cmp"
	"slices"
)

// DefaultRoleTemplates defines the built-in role templates seeded when a workspace is created.
// Workspace admins can rename, customize permissions, or add custom templates.
// Built-in templates cannot be deleted but their permissions can be modified.
var DefaultRoleTemplates = []RoleTemplate{
	{
		Name:        "project-admin",
		DisplayName: "Project Admin",
		Description: "Full control over the project",
		Permissions: PermAll,
		IsBuiltin:   true,
		Position:    0,
	},
	{
		Name:        "developer",
		DisplayName: "Developer",
		Description: "Manage files, run flows, and contribute translations",
		Permissions: PermViewContent | PermEditSource | PermTranslate |
			PermManageFiles | PermRunFlows | PermManageStreams |
			PermManageConnectors | PermManageAutomation,
		IsBuiltin: true,
		Position:  1,
	},
	{
		Name:        "editor",
		DisplayName: "Editor",
		Description: "Change the terms and the voice, translate and review",
		Permissions: PermViewContent | PermTranslate | PermReview |
			PermManageTerms | PermManageVoice,
		IsBuiltin: true,
		// The position of Developer. Roles with the same position are listed by
		// name, so Editor follows Developer. A workspace from before this role
		// has a role at each position from 0 to 4 and keeps those numbers.
		Position: 1,
	},
	{
		Name:        "translator",
		DisplayName: "Translator",
		Description: "Translate content (language-scoped)",
		Permissions: PermViewContent | PermTranslate,
		IsBuiltin:   true,
		Position:    2,
	},
	{
		Name:        "reviewer",
		DisplayName: "Reviewer",
		Description: "Review and approve translations (language-scoped)",
		Permissions: PermViewContent | PermTranslate | PermReview,
		IsBuiltin:   true,
		Position:    3,
	},
	{
		Name:        "observer",
		DisplayName: "Observer",
		Description: "Read-only access to project content",
		Permissions: PermViewContent,
		IsBuiltin:   true,
		Position:    4,
	},
}

// SortRoleTemplates puts the roles of a workspace into the order in which every
// screen lists them: the built-in roles, then the roles the workspace made, each
// by position and then by name.
//
// Position 0 is the place of Project Admin. Another built-in role with it was
// saved without a position, so it is listed at its default one.
func SortRoleTemplates(roles []*RoleTemplate) {
	defaults := map[string]int{}
	for _, d := range DefaultRoleTemplates {
		defaults[d.Name] = d.Position
	}
	place := func(r *RoleTemplate) int {
		if r.IsBuiltin && r.Position == 0 {
			return defaults[r.Name]
		}
		return r.Position
	}
	group := func(r *RoleTemplate) int {
		if r.IsBuiltin {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(roles, func(a, b *RoleTemplate) int {
		return cmp.Or(
			cmp.Compare(group(a), group(b)),
			cmp.Compare(place(a), place(b)),
			cmp.Compare(a.Name, b.Name),
		)
	})
}
