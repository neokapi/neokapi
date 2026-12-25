package principal

import (
	"context"
	"fmt"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// MemberStore is Store with the members of a workspace.
type MemberStore interface {
	Store
	ListMembers(ctx context.Context, workspaceID string) ([]*platauth.Membership, error)
}

// Member is a member of a workspace and what they hold there.
type Member struct {
	UserID string
	// At is the member's principal on a project of the workspace, and on the
	// workspace itself for an empty id. It holds nothing where they have no
	// standing. An error is a read that failed.
	At func(projectID string) (Principal, error)
}

// Others lists the members of a workspace besides owner who hold one of the
// permissions oneOf on it or on one of its projects. Those who hold one on the
// workspace come first. What each may do about something is a question for
// Member.At. owns is false, and nobody is listed, when owner does not own the
// workspace.
//
// A role whose permissions cannot be read counts as holding them, so that a
// workspace with unknown permissions is not taken for one where the owner is
// alone.
func Others(ctx context.Context, store MemberStore, workspaceID, owner string, oneOf platauth.Permission) (others []Member, owns bool, err error) {
	if store == nil || workspaceID == "" || owner == "" {
		return nil, false, nil
	}
	members, err := store.ListMembers(ctx, workspaceID)
	if err != nil {
		return nil, false, fmt.Errorf("list the members of the workspace: %w", err)
	}
	owns = slices.ContainsFunc(members, func(m *platauth.Membership) bool {
		return m != nil && m.UserID == owner && m.Role == platauth.RoleOwner
	})
	if !owns {
		return nil, false, nil
	}
	resolver := &Resolver{Store: store}
	holds := map[platauth.Role]bool{}
	var elsewhere []Member
	for _, m := range members {
		if m == nil || m.UserID == owner {
			continue
		}
		if _, read := holds[m.Role]; !read {
			grant, err := resolver.RoleGrant(ctx, workspaceID, m.Role)
			holds[m.Role] = err != nil || grant.Permissions&oneOf != 0
		}
		member := Member{UserID: m.UserID, At: resolver.memberAt(ctx, workspaceID, m.UserID)}
		if holds[m.Role] {
			others = append(others, member)
			continue
		}
		grants, err := store.ListProjectGrants(ctx, m.UserID)
		if err != nil {
			return nil, false, fmt.Errorf("list the projects of a member: %w", err)
		}
		for _, g := range grants {
			if g.WorkspaceID == workspaceID && (g.Err != nil || (g.Granted != nil && g.Granted.Permissions&oneOf != 0)) {
				elsewhere = append(elsewhere, member)
				break
			}
		}
	}
	return append(others, elsewhere...), true, nil
}

// memberAt reads what a member holds in a workspace once, when it is first
// asked.
func (r *Resolver) memberAt(ctx context.Context, workspaceID, userID string) func(string) (Principal, error) {
	var held func(string) (Principal, error)
	return func(projectID string) (Principal, error) {
		if held == nil {
			at, err := r.InWorkspace(ctx, Request{UserID: userID, WorkspaceID: workspaceID})
			switch {
			case Unresolved(err):
				return Principal{}, err
			case err != nil:
				at = func(string) (Principal, error) { return Principal{}, ErrNoMember }
			}
			held = at
		}
		p, err := held(projectID)
		if Unresolved(err) {
			return Principal{}, err
		}
		if err != nil {
			return Principal{}, nil //nolint:nilerr // no standing in the project
		}
		return p, nil
	}
}
