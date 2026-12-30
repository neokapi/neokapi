package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

var (
	// ErrRefreshTokenInvalid is returned by RotateRefreshToken when the presented
	// refresh token is unknown or has expired.
	ErrRefreshTokenInvalid = errors.New("refresh token invalid or expired")

	// ErrRefreshTokenReuse is returned by RotateRefreshToken when a refresh token
	// that was already rotated (consumed) is presented again outside
	// RefreshReuseGrace, or past RefreshReuseSiblingCap: the signature of a
	// stolen, replayed token. The token's entire family has been revoked and the
	// caller must clear the session and force re-authentication.
	ErrRefreshTokenReuse = errors.New("refresh token reuse detected")

	// ErrInviteNotFound is an invitation that is not one of the workspace's.
	ErrInviteNotFound = errors.New("invite not found")

	// ErrLastOwner is returned by UpdateRole and RemoveMember when the change
	// would leave the workspace with no owner.
	ErrLastOwner = errors.New("the workspace must keep an owner")

	// ErrOwnerOnly is returned by UpdateRole and RemoveMember when a caller who
	// is not an owner would make an owner or change or remove one.
	ErrOwnerOnly = errors.New("only an owner can make or change an owner")

	// ErrAlreadyOwner is returned by HandOver when the member is an owner.
	ErrAlreadyOwner = errors.New("the member is already an owner")

	// ErrRoleBeyond is returned by UpdateRole and RemoveMember when the member
	// has a role the caller may not change.
	ErrRoleBeyond = errors.New("the member's role is not one the caller may change")

	// ErrRoleNotCustom is returned when a role to delete is built in or is not
	// in the workspace.
	ErrRoleNotCustom error = refusal.New("role template not found or is builtin")

	// ErrRoleGone is returned when a membership or a binding names a role the
	// workspace does not have.
	ErrRoleGone = errors.New("the workspace has no such role")
)

// HandOver is a change of the owner of a workspace: the member To becomes the
// owner, and From gets other roles at the same time.
type HandOver struct {
	From, To string
	// Role is the workspace role that From gets.
	Role platauth.Role
	// ProjectRoles are the roles that From loses in every project of the
	// workspace, by id. ProjectRole is the one they get there.
	ProjectRoles []string
	ProjectRole  string
}

// StandingJudge decides whether a change that takes something from somebody may
// be made, from what they hold afterwards. A store calls it inside the
// transaction that makes the change, once it is made there, with permission
// reads on that transaction. The error it returns undoes the change and is the
// store's answer. A nil one judges nothing.
type StandingJudge func(ctx context.Context, after AuthStore) error

// RoleInUseError reports a role that memberships or bindings still name.
type RoleInUseError struct {
	// Members and Bindings count them by project.
	Members, Bindings map[string]int
}

func (e *RoleInUseError) Error() string {
	return fmt.Sprintf("the role is in use on %d projects", len(e.Projects()))
}

// Projects are the projects the role is in use on, in order.
func (e *RoleInUseError) Projects() []string {
	ids := maps.Clone(e.Members)
	maps.Copy(ids, e.Bindings)
	return slices.Sorted(maps.Keys(ids))
}

// AuthStore persists users, workspaces, and membership data.
type AuthStore interface {
	// Users
	CreateUser(ctx context.Context, u *platauth.User) error
	GetUser(ctx context.Context, id string) (*platauth.User, error)
	GetUserByEmail(ctx context.Context, email string) (*platauth.User, error)
	GetUserByOIDCSub(ctx context.Context, sub string) (*platauth.User, error)
	// GetUserBySignIn returns the account that the sign-in sub of the provider
	// issuer belonged to last. The error wraps sql.ErrNoRows when there is none.
	GetUserBySignIn(ctx context.Context, issuer, sub string) (*platauth.User, error)
	UpdateUser(ctx context.Context, u *platauth.User) error
	// MarkUserOnboarded stamps onboarded_at and reports whether this call is
	// the one that set it. The write is conditional on the column still being
	// NULL, so concurrent callers cannot both be told they won: once-per-account
	// side effects hang off the true.
	MarkUserOnboarded(ctx context.Context, userID string, at time.Time) (bool, error)
	ListUsers(ctx context.Context, limit, offset int) ([]*platauth.User, error)
	SearchUsers(ctx context.Context, query string, limit int) ([]*platauth.User, error)

	// Workspaces
	CreateWorkspace(ctx context.Context, w *platauth.Workspace) error
	GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error)
	GetWorkspaceBySlug(ctx context.Context, slug string) (*platauth.Workspace, error)
	ListWorkspaces(ctx context.Context, userID string) ([]*platauth.Workspace, error)
	// ListAllWorkspaces returns every workspace of the instance, newest first,
	// for the control plane.
	ListAllWorkspaces(ctx context.Context, limit, offset int) ([]*platauth.Workspace, error)
	// UpdateWorkspace saves everything of a workspace but its address.
	UpdateWorkspace(ctx context.Context, w *platauth.Workspace) error
	// ChangeAddress gives a workspace another address and reserves the one it
	// had for it until until. It answers ErrAddressTaken when another
	// workspace has the address or has it reserved.
	ChangeAddress(ctx context.Context, workspaceID, slug string, until time.Time) error
	// DeleteWorkspace closes a workspace for everybody and writes the
	// WorkspaceDeletion that the rest is deleted from. by is the person who
	// asked for it.
	DeleteWorkspace(ctx context.Context, id, by string) error
	// WorkspaceDeleted reports whether the workspace with the id was deleted.
	WorkspaceDeleted(ctx context.Context, id string) (bool, error)

	// Deletion of an account (AccountDeletion)
	//
	// AccountWorkspaces returns the workspaces of a person, with what happens to
	// each one when they delete their account.
	AccountWorkspaces(ctx context.Context, userID string) ([]AccountWorkspace, error)
	// EmptyAccount takes a person out of their workspaces and deletes the ones that
	// go with the account, which have to be those in shown. It returns
	// ErrWorkspacesChanged when they are not, or when one blocks the deletion.
	EmptyAccount(ctx context.Context, userID string, shown []string) error
	// CloseAccount deletes the account. Call it when the sign-in is gone.
	CloseAccount(ctx context.Context, userID string) error
	// AccountDeleted reports whether the account with the id was deleted.
	AccountDeleted(ctx context.Context, userID string) (bool, error)
	// DeletedAccounts returns which of the ids are of deleted accounts.
	DeletedAccounts(ctx context.Context, userIDs []string) (map[string]bool, error)

	// Membership
	AddMember(ctx context.Context, workspaceID, userID string, role platauth.Role) error
	// RemoveMember and UpdateRole take may, the roles whose holders the caller
	// may change: a member who has another one is left alone (ErrOwnerOnly,
	// ErrRoleBeyond). Only an owner has owner among them. RemoveMember also
	// removes the member's roles in the workspace's projects.
	RemoveMember(ctx context.Context, workspaceID, userID string, may []platauth.Role) error
	UpdateRole(ctx context.Context, workspaceID, userID string, role platauth.Role, may []platauth.Role) error
	// HandOver makes a member the owner in place of another one. Every change of
	// it is made, or none. It returns ErrOwnerOnly when h.From is no owner any
	// more, ErrAlreadyOwner when h.To is one, and sql.ErrNoRows when h.To is no
	// member.
	HandOver(ctx context.Context, workspaceID string, h HandOver) error
	ListMembers(ctx context.Context, workspaceID string) ([]*platauth.Membership, error)
	GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error)

	// Unclaimed projects
	CreateUnclaimedProject(ctx context.Context, projectID, claimTokenHash, name, sourceLoc, targetLocs string, expiresAt time.Time) error
	GetUnclaimedByToken(ctx context.Context, claimTokenHash string) (*platauth.UnclaimedProject, error)
	DeleteUnclaimed(ctx context.Context, projectID string) error
	// DeleteExpiredUnclaimed deletes the claim record only if it has expired.
	DeleteExpiredUnclaimed(ctx context.Context, projectID string) error

	// Invitations
	CreateInvite(ctx context.Context, inv *platauth.Invite) error
	GetInviteByCode(ctx context.Context, code string) (*platauth.Invite, error)
	ListInvites(ctx context.Context, workspaceID string) ([]*platauth.Invite, error)
	IncrementInviteUseCount(ctx context.Context, inviteID string) error
	DeleteInvite(ctx context.Context, workspaceID, inviteID string) error

	// API tokens
	CreateAPIToken(ctx context.Context, token *platauth.APIToken, tokenHash string) error
	GetAPITokenByHash(ctx context.Context, tokenHash string) (*platauth.APIToken, error)
	// GetAPITokenByID returns the token with id, for a JWT exchanged for it.
	GetAPITokenByID(ctx context.Context, id string) (*platauth.APIToken, error)
	ListAPITokens(ctx context.Context, workspaceID string) ([]*platauth.APIToken, error)
	DeleteAPIToken(ctx context.Context, id string) error
	UpdateAPITokenLastUsed(ctx context.Context, id string) error

	// Refresh tokens

	// StoreRefreshToken starts a sign-in of the user with its first refresh
	// token and returns the sign-in's id, which its rotated tokens keep.
	StoreRefreshToken(ctx context.Context, userID, tokenHash string, expiresAt time.Time) (sessionID string, err error)
	// SessionStands reports whether the sign-in still holds a refresh token
	// that can be redeemed. It holds none once the person signs out, or once
	// the replay of one of its tokens revoked them all.
	SessionStands(ctx context.Context, sessionID string) (bool, error)
	ValidateRefreshTokenByHash(ctx context.Context, tokenHash string) (userID string, err error)
	// RotateRefreshToken atomically consumes the presented refresh token and
	// mints its successor (newTokenHash) in the same family. It returns the
	// owning user's ID and the id of the sign-in on success. A token consumed
	// less than RefreshReuseGrace ago gets a sibling successor instead, up to
	// RefreshReuseSiblingCap. Any other presentation of a consumed token (a
	// replayed, likely-stolen token) revokes the entire family and returns
	// ErrRefreshTokenReuse; if the token is unknown or expired it returns
	// ErrRefreshTokenInvalid. Prefer this over ValidateRefreshTokenByHash +
	// StoreRefreshToken for the rotation path.
	RotateRefreshToken(ctx context.Context, presentedHash, newTokenHash string, newExpiresAt time.Time) (userID, sessionID string, err error)
	RevokeRefreshToken(ctx context.Context, tokenID string) error
	RevokeUserRefreshTokens(ctx context.Context, userID string) error

	// Role templates
	CreateRoleTemplate(ctx context.Context, rt *platauth.RoleTemplate) error
	GetRoleTemplate(ctx context.Context, workspaceID, roleID string) (*platauth.RoleTemplate, error)
	ListRoleTemplates(ctx context.Context, workspaceID string) ([]*platauth.RoleTemplate, error)
	// UpdateRoleTemplate changes a role template and returns it. change gets the
	// template as it is, locked in the transaction that writes it, with the
	// projects where a membership or a group's binding names it, and edits it in
	// place. An error of change is returned with nothing changed.
	UpdateRoleTemplate(ctx context.Context, workspaceID, roleID string, change func(rt *platauth.RoleTemplate, projects []string) error) (*platauth.RoleTemplate, error)
	// DeleteRoleTemplate deletes a custom role that nothing uses. A role that a
	// project membership or a group's binding names is a *RoleInUseError. The
	// ones on a project in gone do not count: a deleted project leaves them
	// behind, and only the caller can tell that it was deleted.
	DeleteRoleTemplate(ctx context.Context, workspaceID, roleID string, gone []string) error
	SeedDefaultRoleTemplates(ctx context.Context, workspaceID string) error

	// Project membership

	// AddProjectMember, UpdateProjectMember and AddGroupRoleBinding are
	// ErrRoleGone for a role the workspace does not have.
	AddProjectMember(ctx context.Context, pm *platauth.ProjectMembership) error
	GetProjectMembership(ctx context.Context, projectID, userID string) (*platauth.ProjectMembership, error)
	ListProjectMembers(ctx context.Context, projectID string) ([]*platauth.ProjectMembership, error)
	// UpdateProjectMember and RemoveProjectMember change a membership that
	// exists. may judges what the membership grants when the change is made,
	// inside its transaction, and its error is returned with nothing changed.
	// A nil may judges nothing. A membership whose role is gone grants nothing
	// and is not judged. after judges what the person holds once the membership
	// is gone.
	UpdateProjectMember(ctx context.Context, pm *platauth.ProjectMembership, may platauth.GrantJudge) error
	RemoveProjectMember(ctx context.Context, projectID, userID string, may platauth.GrantJudge, after StandingJudge) error
	ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error)
	// ListProjectGrants is ResolveProjectPermissions for every project that
	// grants the user something, in one read.
	ListProjectGrants(ctx context.Context, userID string) (map[string]platauth.ProjectGrant, error)
	// WorkspaceAccess reads everything that gives or takes permissions in a
	// workspace, to count its editors.
	WorkspaceAccess(ctx context.Context, workspaceID string) (*platauth.WorkspaceAccess, error)

	// Groups (teams)
	CreateGroup(ctx context.Context, g *platauth.Group) error
	GetGroup(ctx context.Context, workspaceID, groupID string) (*platauth.Group, error)
	ListGroups(ctx context.Context, workspaceID string) ([]*platauth.Group, error)
	// DeleteGroup, RemoveGroupMember and RemoveGroupRoleBinding take a judge of
	// what the group's members hold once the change is made.
	DeleteGroup(ctx context.Context, workspaceID, groupID string, after StandingJudge) error
	// AddGroupMember binds the person to the group's deny rules. When it has
	// any, their workspace role is among may, as for CreateDenyRule.
	AddGroupMember(ctx context.Context, groupID, userID string, may []platauth.Role) error
	RemoveGroupMember(ctx context.Context, groupID, userID string, after StandingJudge) error
	ListGroupMembers(ctx context.Context, groupID string) ([]string, error)
	AddGroupRoleBinding(ctx context.Context, b *platauth.GroupRoleBinding) error
	ListGroupRoleBindings(ctx context.Context, groupID string) ([]*platauth.GroupRoleBinding, error)
	RemoveGroupRoleBinding(ctx context.Context, workspaceID, bindingID string, after StandingJudge) error

	// Deny rules (negative permissions)
	// CreateDenyRule binds only people whose workspace role is among may. It is
	// ErrOwnerOnly when the rule binds an owner and that role is not, and
	// ErrRoleBeyond for another role. A nil may judges nothing.
	CreateDenyRule(ctx context.Context, r *platauth.DenyRule, may []platauth.Role) error
	ListDenyRules(ctx context.Context, workspaceID string) ([]*platauth.DenyRule, error)
	// DeleteDenyRule has after judge what the people the rule bound hold once
	// it is gone.
	DeleteDenyRule(ctx context.Context, workspaceID, ruleID string, after StandingJudge) error
	// ResolveDenies returns the union of permissions denied to a user for a
	// project, considering user-, role-, and group-subject rules.
	ResolveDenies(ctx context.Context, workspaceID, projectID, userID string, wsRole platauth.Role) (platauth.Permission, error)
	// ListProjectDenies returns what a workspace's rules deny a user, by
	// project, in one read. The empty key holds the workspace-wide rules.
	ListProjectDenies(ctx context.Context, workspaceID, userID string, wsRole platauth.Role) (map[string]platauth.Permission, error)

	// Workspace role overrides (tune the workspace-role permission fallback)
	GetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) (platauth.Permission, bool, error)
	SetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role, perms platauth.Permission) error
	// ClearWorkspaceRoleOverride gives the role its built-in permissions again.
	ClearWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) error
	ListWorkspaceRoleOverrides(ctx context.Context, workspaceID string) (map[platauth.Role]platauth.Permission, error)

	// Separation-of-duties policy
	GetSoDMode(ctx context.Context, workspaceID string) (platauth.SoDMode, error)
	SetSoDMode(ctx context.Context, workspaceID string, mode platauth.SoDMode) error

	// Workspace slug reservations (rename grace period).
	// ReserveSlug records that `slug` was previously held by `workspaceID` and
	// must not be reused until `until`. IsSlugReserved returns the workspace
	// that previously held the slug, if any reservation is still active.
	ReserveSlug(ctx context.Context, workspaceID, slug string, until time.Time) error
	IsSlugReserved(ctx context.Context, slug string) (workspaceID string, reservedUntil time.Time, ok bool, err error)
	// ListTakenSlugs returns the subset of `candidates` currently unavailable
	// because they're active workspace slugs, ids of workspaces or live rename
	// reservations. Used by suggestion logic to test many candidates in one
	// round trip.
	ListTakenSlugs(ctx context.Context, candidates []string) (map[string]bool, error)
	ListSlugReservations(ctx context.Context) ([]*platauth.SlugReservation, error)
	ReleaseSlugReservation(ctx context.Context, slug string) error
	PurgeExpiredSlugReservations(ctx context.Context) (int, error)

	// Email change requests.
	CreateEmailChangeRequest(ctx context.Context, req *platauth.EmailChangeRequest, tokenHash string) error
	GetEmailChangeRequestByToken(ctx context.Context, tokenHash string) (*platauth.EmailChangeRequest, error)
	// PendingEmailChange returns the latest request of a user that is still valid.
	// The error wraps sql.ErrNoRows when there is none.
	PendingEmailChange(ctx context.Context, userID string) (*platauth.EmailChangeRequest, error)
	DeleteEmailChangeRequestsForUser(ctx context.Context, userID string) error
	PurgeExpiredEmailChangeRequests(ctx context.Context) (int, error)

	// Lifecycle
	Close() error
}
