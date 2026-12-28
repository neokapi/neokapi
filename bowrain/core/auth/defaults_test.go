package auth

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSortRoleTemplates(t *testing.T) {
	names := func(roles []*RoleTemplate) []string {
		var out []string
		for _, r := range roles {
			out = append(out, r.Name)
		}
		return out
	}
	builtin := []string{"project-admin", "developer", "editor", "translator", "reviewer", "observer"}

	roles := []*RoleTemplate{
		{Name: "terms-keeper", Position: 0},
		{Name: "agency", Position: 0},
		{Name: "auditor", Position: 5},
	}
	for _, r := range slices.Backward(DefaultRoleTemplates) {
		roles = append(roles, &r)
	}
	SortRoleTemplates(roles)
	assert.Equal(t, append(append([]string{}, builtin...), "agency", "terms-keeper", "auditor"), names(roles))

	for _, r := range roles {
		if r.Name == "reviewer" || r.Name == "translator" {
			r.Position = 0
		}
	}
	SortRoleTemplates(roles)
	assert.Equal(t, builtin, names(roles)[:len(builtin)], "a built-in role saved without a position keeps its place")

	for _, r := range roles {
		if r.Name == "observer" {
			r.Position = 1
		}
	}
	SortRoleTemplates(roles)
	assert.Equal(t, []string{"project-admin", "developer", "editor", "observer", "translator", "reviewer"}, names(roles)[:len(builtin)],
		"a position that somebody chose counts")
}
