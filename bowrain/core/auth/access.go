package auth

import (
	"maps"
	"slices"
)

// WorkspaceAccess is everything that gives permissions in a workspace or takes
// them away: the roles of its people, its teams, and its deny rules. A copy with
// one change shows what the change does before it is stored (Clone).
//
// The languages and the regions of a grant are left out: a role for a part of
// the content gives its permissions there.
type WorkspaceAccess struct {
	WorkspaceID string
	// Members has the workspace role of each member, by user id.
	Members map[string]Role
	// Overrides has the permissions of the workspace roles that the workspace
	// changed.
	Overrides map[Role]Permission
	// Roles has the role templates, by id.
	Roles map[string]*RoleTemplate
	// Teams has the names of the teams, by id, and TeamMembers their people.
	Teams       map[string]string
	TeamMembers map[string]map[string]bool
	// Grants are the project roles of people and of teams.
	Grants []AccessGrant
	Denies []*DenyRule
}

// AccessGrant is a role on a project, for a person or for a team.
type AccessGrant struct {
	ProjectID, RoleID string
	// One of UserID and TeamID is set.
	UserID, TeamID string
}

// Clone returns a copy to change.
func (a *WorkspaceAccess) Clone() *WorkspaceAccess {
	c := *a
	c.Members, c.Overrides, c.Roles = maps.Clone(a.Members), maps.Clone(a.Overrides), maps.Clone(a.Roles)
	c.Teams, c.TeamMembers = maps.Clone(a.Teams), maps.Clone(a.TeamMembers)
	for team, people := range c.TeamMembers {
		c.TeamMembers[team] = maps.Clone(people)
	}
	c.Grants, c.Denies = slices.Clone(a.Grants), slices.Clone(a.Denies)
	return &c
}

// People returns the ids of everybody with a role, in order.
func (a *WorkspaceAccess) People() []string {
	people := map[string]bool{}
	for id := range a.Members {
		people[id] = true
	}
	for _, g := range a.Grants {
		if g.UserID != "" {
			people[g.UserID] = true
		}
		for id := range a.TeamMembers[g.TeamID] {
			people[id] = true
		}
	}
	return slices.Sorted(maps.Keys(people))
}

// GrantsOf returns the project roles that a person has, alone or in a team.
func (a *WorkspaceAccess) GrantsOf(userID string) []AccessGrant {
	var own []AccessGrant
	for _, g := range a.Grants {
		if g.UserID == userID || g.TeamID != "" && a.TeamMembers[g.TeamID][userID] {
			own = append(own, g)
		}
	}
	return own
}

// PermissionsOf returns the permissions of a role template. A role that no longer
// exists gives none.
func (a *WorkspaceAccess) PermissionsOf(roleID string) Permission {
	if role := a.Roles[roleID]; role != nil {
		return role.Permissions
	}
	return 0
}

// DeniedTo returns the permissions that the deny rules take from a person with a
// workspace role, by project. The empty project is the whole workspace.
func (a *WorkspaceAccess) DeniedTo(userID string, role Role) map[string]Permission {
	denied := map[string]Permission{}
	for _, r := range a.Denies {
		switch {
		case r.SubjectType == DenySubjectUser && r.SubjectID == userID,
			r.SubjectType == DenySubjectRole && r.SubjectID == string(role),
			r.SubjectType == DenySubjectGroup && a.TeamMembers[r.SubjectID][userID]:
			denied[r.ProjectID] |= r.DeniedPerms
		}
	}
	return denied
}

// SetProjectRole gives a person a role on a project, in the place of the one they
// have.
func (a *WorkspaceAccess) SetProjectRole(projectID, userID, roleID string) {
	a.Grants = slices.DeleteFunc(a.Grants, func(g AccessGrant) bool { return g.ProjectID == projectID && g.UserID == userID })
	a.Grants = append(a.Grants, AccessGrant{ProjectID: projectID, RoleID: roleID, UserID: userID})
}

// SetTeamMember puts a person into a team or takes them out.
func (a *WorkspaceAccess) SetTeamMember(teamID, userID string, in bool) {
	if a.TeamMembers[teamID] == nil {
		a.TeamMembers[teamID] = map[string]bool{}
	}
	if in {
		a.TeamMembers[teamID][userID] = true
		return
	}
	delete(a.TeamMembers[teamID], userID)
}
