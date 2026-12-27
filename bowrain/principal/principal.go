// Package principal resolves who a request or a stored write acts as, and
// what that principal may do: one type, resolved once, that every
// authorization judgement on the server takes.
//
// A Principal's permissions are the effective ones: the member's role where
// the effect lands (a project membership, or the workspace role with the
// workspace's override), minus the deny rules, minus the editing of the voice and
// the terms that the plan suspends, intersected with an API token's scopes,
// without review for a tool. An unreadable scope resolves to an error, never to the role's full
// permissions.
//
// The kinds of operation, their effects and contextop.PersonDecides stay in
// core/contextop; this package only answers who acts and what they hold.
package principal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// Kind is what sort of principal acts.
type Kind string

const (
	// Person is a member signed in as themselves.
	Person Kind = "person"
	// Tool is a tool token: an automated client acting for the member who
	// issued it.
	Tool Kind = "tool"
	// Claim is a project's claim token, before anyone claimed the project.
	Claim Kind = "claim"
	// System is the server writing on its own account.
	System Kind = "system"
)

// ReviewDeniedToTools are the permissions a tool never holds, whatever its
// scopes and its issuer's membership grant: approving and rejecting
// translations. A tool's work is reviewed by a person.
const ReviewDeniedToTools = platauth.PermReview

// Principal is who acts and what they may do.
type Principal struct {
	Kind Kind `json:"kind"`
	// UserID is the member: the person, or the member who issued the tool's
	// token. Empty for a claim and the system.
	UserID string `json:"user_id,omitempty"`
	// Tool is the tool's name and TokenID the API token that authenticated
	// the request, for any token, not only a tool's.
	Tool    string `json:"tool,omitempty"`
	TokenID string `json:"token_id,omitempty"`
	// WorkspaceID is the workspace the principal was resolved in, and
	// ProjectID the project whose permissions the Project field holds (empty
	// for a workspace resource).
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	// Project is what the principal may do on ProjectID, and Workspace what
	// it may do with an effect on the whole workspace.
	Project   platauth.Permission `json:"project"`
	Workspace platauth.Permission `json:"workspace"`
	// Elsewhere is what the principal holds on other projects of the
	// workspace, by project id, each resolved as Project and Coordinates are,
	// where a caller resolved them for an effect that lands in several
	// projects (InProjects).
	Elsewhere map[string]Standing `json:"elsewhere,omitempty"`
	// Languages are the languages a language-scoped permission reaches on
	// ProjectID (empty: all), and Coordinates the region the principal's
	// grants reach (empty: everywhere).
	Languages   []string                 `json:"languages,omitempty"`
	Coordinates platauth.CoordinateReach `json:"coordinates,omitempty"`
	// Suspended are the permissions that the principal was given and that the
	// workspace's plan suspends: on a plan with one editor, only the owner
	// changes the voice and the terms. Project and Workspace leave them out.
	Suspended platauth.Permission `json:"suspended,omitempty"`
}

// Standing is what a principal holds on one project: what it may do, and the
// region its grants reach there (empty: everywhere).
type Standing struct {
	Permissions platauth.Permission      `json:"permissions"`
	Coordinates platauth.CoordinateReach `json:"coordinates,omitempty"`
}

// ClaimPermissions are what a claim principal holds on the project it claims:
// what bringing the project's content needs, and nothing that governs it. It
// never manages terms, voice profiles, content memory, the project's settings
// or governance, its members, connectors or automation, and never reviews:
// what it would govern stands as a suggestion until a member decides it.
const ClaimPermissions = platauth.PermViewContent | platauth.PermEditSource | platauth.PermTranslate |
	platauth.PermManageFiles | platauth.PermRunFlows | platauth.PermManageAssets

// ClaimOf is the principal of a project's claim token: no member, limited to
// the project it claims, holding ClaimPermissions there and nothing on the
// workspace or any other project.
func ClaimOf(projectID string) Principal {
	return Principal{Kind: Claim, ProjectID: projectID, Project: ClaimPermissions}
}

// SystemOf is the server acting on its own account in a project: the
// principal of the closed set of system writes (platstore.SystemOpKind). It
// holds no permission; admission gives it authority only over a batch it
// checked against that set.
func SystemOf(projectID string) Principal {
	return Principal{Kind: System, ProjectID: projectID}
}

// IsTool reports whether the principal is a tool.
func (p Principal) IsTool() bool { return p.Kind == Tool }

// At is what the principal may do with an effect that lands in projectID.
// An empty projectID is the workspace. A project other than the one the
// principal was resolved for gets what Elsewhere holds for it. Without that,
// it gets the narrower of Project and Workspace: a membership elsewhere is not
// visible from here, so the principal is judged as its workspace role, never
// as more.
func (p Principal) At(projectID string) platauth.Permission {
	switch projectID {
	case "":
		return p.Workspace
	case p.ProjectID:
		return p.Project
	}
	if there, ok := p.Elsewhere[projectID]; ok {
		return there.Permissions
	}
	return p.Project & p.Workspace
}

// ReachIn is the region the principal's grants reach in projectID (empty:
// everywhere): what Elsewhere holds for the project, and otherwise the region
// the principal was resolved with.
func (p Principal) ReachIn(projectID string) platauth.CoordinateReach {
	if there, ok := p.Elsewhere[projectID]; ok && projectID != p.ProjectID {
		return there.Coordinates
	}
	return p.Coordinates
}

// Limited reports whether the principal's grants reach less than everything in
// a project it was resolved for.
func (p Principal) Limited() bool {
	if !p.Coordinates.Unconstrained() {
		return true
	}
	for _, there := range p.Elsewhere {
		if !there.Coordinates.Unconstrained() {
			return true
		}
	}
	return false
}

// ResolvedIn reports whether what the principal holds in projectID was read, so
// that At and ReachIn answer for that project and not for the principal's own.
func (p Principal) ResolvedIn(projectID string) bool {
	_, there := p.Elsewhere[projectID]
	return there || projectID == p.ProjectID
}

// InProjects is the principal with what it holds on each of projects besides
// its own, as at resolves it there, so an effect that lands in several of them
// is judged where it lands. It holds nothing where it has no standing. An
// error is a read that failed (Unresolved).
func (p Principal) InProjects(projects []string, at func(projectID string) (Principal, error)) (Principal, error) {
	elsewhere := maps.Clone(p.Elsewhere)
	if elsewhere == nil {
		elsewhere = make(map[string]Standing, len(projects))
	}
	for _, id := range projects {
		if id == p.ProjectID {
			continue
		}
		there, err := at(id)
		switch {
		case Unresolved(err):
			return p, err
		case err != nil:
			elsewhere[id] = Standing{}
		default:
			elsewhere[id] = Standing{Permissions: there.Project, Coordinates: there.Coordinates}
		}
	}
	p.Elsewhere = elsewhere
	return p, nil
}

// Without is the principal holding none of perm, on its project, in the
// workspace or on any other project. The regions it reaches stay as they are.
func (p Principal) Without(perm platauth.Permission) Principal {
	p.Project &^= perm
	p.Workspace &^= perm
	p.Suspended &^= perm
	p.Elsewhere = p.elsewhere(func(there Standing) Standing {
		there.Permissions &^= perm
		return there
	})
	return p
}

// elsewhere is what the principal holds on other projects, each as change
// makes it.
func (p Principal) elsewhere(change func(Standing) Standing) map[string]Standing {
	if p.Elsewhere == nil {
		return nil
	}
	out := make(map[string]Standing, len(p.Elsewhere))
	for id, there := range p.Elsewhere {
		out[id] = change(there)
	}
	return out
}

// Need is what a call asks its caller to hold. A zero Need asks for
// membership only.
type Need struct {
	// Permission is judged where the call's effect lands: on the project the
	// principal was resolved for, or on the workspace for a workspace
	// resource.
	Permission platauth.Permission
	// Workspace asks for Permission on the workspace as well. A connector
	// belongs to the workspace and acts on one project, so using it takes the
	// permission on both.
	Workspace bool
}

// Holds reports whether the principal has what need asks for.
func (p Principal) Holds(need Need) bool {
	return p.Project.Has(need.Permission) && (!need.Workspace || p.Workspace.Has(need.Permission))
}

// ReachesLanguage reports whether the principal's language-scoped permissions
// reach locale. No languages means every language.
func (p Principal) ReachesLanguage(locale string) bool {
	return len(p.Languages) == 0 || slices.Contains(p.Languages, locale)
}

// Landing is what the principal may do with an effect that lands in every
// one of projectIDs: the intersection over all of them. No project is the
// project the principal was resolved for.
func (p Principal) Landing(projectIDs []string) platauth.Permission {
	if len(projectIDs) == 0 {
		return p.Project
	}
	out := platauth.PermAll
	for _, id := range projectIDs {
		out &= p.At(id)
	}
	return out
}

// Pusher is the stamp a context object the principal stores carries. The
// system's is the server's mark (platstore.ServerPusher), which a store
// accepts only on the closed set of system writes.
func (p Principal) Pusher() platstore.Pusher {
	switch p.Kind {
	case Claim:
		return platstore.Pusher{Claim: p.ProjectID}
	case System:
		return platstore.ServerPusher()
	}
	return platstore.Pusher{UserID: p.UserID, Tool: p.Tool, TokenID: p.TokenID}
}

// Actor is the actor contextop.PersonDecides judges the principal as.
func (p Principal) Actor() optypes.Actor {
	switch p.Kind {
	case Tool:
		return optypes.Actor{Kind: optypes.ActorTool, Name: p.Tool, OnBehalfOf: p.UserID}
	case Claim, System:
		return optypes.Actor{Kind: optypes.ActorTool, Name: string(p.Kind)}
	}
	return optypes.Actor{Kind: optypes.ActorPerson, Name: p.UserID}
}

// Narrow intersects the principal with a ceiling: permissions, languages
// (empty: no narrowing) and a region (unconstrained: no narrowing). An
// agent session's grant and a token's scopes narrow this way.
func (p Principal) Narrow(perms platauth.Permission, languages []string, reach platauth.CoordinateReach) Principal {
	p.Project &= perms
	p.Workspace &= perms
	p.Suspended &= perms
	p.Elsewhere = p.elsewhere(func(there Standing) Standing {
		return Standing{Permissions: there.Permissions & perms, Coordinates: narrowReach(there.Coordinates, reach)}
	})
	p.Languages = narrowLanguages(p.Languages, languages)
	p.Coordinates = narrowReach(p.Coordinates, reach)
	return p
}

// narrowReach is the region have and limit share. An unconstrained limit
// leaves have as it is.
func narrowReach(have, limit platauth.CoordinateReach) platauth.CoordinateReach {
	if limit.Unconstrained() {
		return have
	}
	narrowed, anywhere := have.Intersect(limit)
	if !anywhere {
		return Nowhere
	}
	return narrowed
}

// Nowhere is a reach no content occupies. An empty intersection is carried
// as it, since an empty CoordinateReach means everywhere.
var Nowhere = platauth.CoordinateReach{platauth.CoordinateFilter{unreachableAxis: "1"}}

const unreachableAxis = "\x00unreachable"

// NoLanguage is the only entry of a language list that reaches no language,
// carried because an empty list means every language.
const NoLanguage = unreachableAxis

func narrowLanguages(have, limit []string) []string {
	if len(limit) == 0 {
		return have
	}
	if len(have) == 0 {
		return slices.Clone(limit)
	}
	var out []string
	for _, l := range have {
		if slices.Contains(limit, l) {
			out = append(out, l)
		}
	}
	if out == nil {
		// Two disjoint lists reach no language; an empty list would read as
		// every language.
		out = []string{NoLanguage}
	}
	return out
}

// ErrUnreadableScope reports an API token whose scopes do not parse. The
// request is refused; it never runs with the role's full permissions.
var ErrUnreadableScope = errors.New("the api token's scopes cannot be read")

// ErrNoMember reports a principal with no member behind it in the
// workspace.
var ErrNoMember = errors.New("no member of the workspace")

// ErrNotPermitted reports a member who does not hold what a call needs.
var ErrNotPermitted = errors.New("insufficient permissions")

// Unresolved reports an error of Resolve that says nothing about the caller:
// a store that could not answer. Asking again may succeed, so it is answered
// as unavailable and not as a refusal.
func Unresolved(err error) bool {
	return err != nil && !errors.Is(err, ErrNoMember) && !errors.Is(err, ErrUnreadableScope)
}

// failedRead reports a read that failed, rather than one that found nothing.
func failedRead(err error) bool { return err != nil && !errors.Is(err, sql.ErrNoRows) }

// Store is what the resolver reads: memberships, role templates, overrides,
// deny rules, the workspace's plan and API tokens.
type Store interface {
	ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error)
	ListProjectGrants(ctx context.Context, userID string) (map[string]platauth.ProjectGrant, error)
	GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error)
	GetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) (platauth.Permission, bool, error)
	ResolveDenies(ctx context.Context, workspaceID, projectID, userID string, wsRole platauth.Role) (platauth.Permission, error)
	ListProjectDenies(ctx context.Context, workspaceID, userID string, wsRole platauth.Role) (map[string]platauth.Permission, error)
	GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error)
	GetAPITokenByID(ctx context.Context, id string) (*platauth.APIToken, error)
}

// Resolver builds principals. It is the one resolution of effective
// permissions on the server: the request middleware, the push worker's
// manifest and the review gate all use it.
type Resolver struct {
	Store Store
	// WorkspaceOf returns the workspace a project belongs to, for a request
	// that names a project and no workspace. Nil leaves such a request with
	// no member.
	WorkspaceOf func(ctx context.Context, projectID string) (string, error)
}

// Request is who asks, for what.
type Request struct {
	// UserID is the member. ProjectID is the project the request acts on,
	// empty for a workspace resource. WorkspaceID is the workspace; when
	// empty it is the project's.
	UserID, ProjectID, WorkspaceID string
	// Role and Plan are the member's workspace role and the workspace's plan
	// when the caller already read them; otherwise they are looked up.
	Role platauth.Role
	Plan string
	// Stored asks for the permissions as they are stored, without what the plan
	// suspends. What a person may give or take away is judged by them, and so is
	// who takes a seat.
	Stored bool
	// Tool names the tool of a tool token, TokenID the token. Scopes is the
	// token's scopes as stored; with ScopesRead false and a TokenID, the
	// token is loaded for them.
	Tool, TokenID string
	Scopes        string
	ScopesRead    bool
	// TokenWorkspace is the workspace the token was minted in, when the
	// caller read the token. A token works only in its own workspace: in any
	// other the request resolves to ErrNoMember. With ScopesRead false the
	// token's own record names it.
	TokenWorkspace string
}

// Resolve builds the principal of req. A member with no standing in the
// workspace resolves to a principal with no permissions and ErrNoMember, and so
// does a stored token that was deleted or has expired. An API token whose scopes do not parse is ErrUnreadableScope. Any other error
// is a read that failed (Unresolved): the principal then holds nothing, and
// nothing was learned about what the caller may do.
func (r *Resolver) Resolve(ctx context.Context, req Request) (Principal, error) {
	p := Principal{
		Kind: Person, UserID: req.UserID, Tool: req.Tool, TokenID: req.TokenID,
		WorkspaceID: req.WorkspaceID, ProjectID: req.ProjectID,
	}
	if req.Tool != "" {
		p.Kind = Tool
	}
	if r == nil || r.Store == nil || req.UserID == "" {
		return p, ErrNoMember
	}
	scopes, tokenWS, err := r.scopes(ctx, req)
	if err != nil {
		return p, err
	}
	if p.WorkspaceID == "" && req.ProjectID != "" && r.WorkspaceOf != nil {
		ws, err := r.WorkspaceOf(ctx, req.ProjectID)
		if failedRead(err) {
			return p, fmt.Errorf("read the project's workspace: %w", err)
		}
		if err == nil {
			p.WorkspaceID = ws
		}
	}
	if tokenWS != "" && p.WorkspaceID != tokenWS {
		return p, ErrNoMember
	}
	role := req.Role
	if role == "" && p.WorkspaceID != "" {
		m, err := r.Store.GetMembership(ctx, p.WorkspaceID, req.UserID)
		if failedRead(err) {
			return p, fmt.Errorf("read workspace membership: %w", err)
		}
		if err == nil && m != nil {
			role = m.Role
		}
	}
	plan := req.Plan
	if req.Stored {
		plan = ""
	} else if plan == "" && p.WorkspaceID != "" {
		// The plan may suspend permissions, so a failed read is not "no plan".
		ws, err := r.Store.GetWorkspace(ctx, p.WorkspaceID)
		if failedRead(err) {
			return p, fmt.Errorf("read the workspace's plan: %w", err)
		}
		if err == nil && ws != nil {
			plan = ws.Plan
		}
	}

	// The workspace: the role's permissions, with the workspace's override.
	wsGrant, err := r.RoleGrant(ctx, p.WorkspaceID, role)
	if err != nil {
		return p, err
	}
	wsPerms, wsSuspended, err := r.effective(ctx, p.WorkspaceID, "", req.UserID, role, plan, wsGrant)
	if err != nil {
		return p, err
	}

	// The project: an explicit membership (or group binding) decides, and
	// otherwise the workspace role answers.
	grant := wsGrant
	if req.ProjectID != "" {
		resolved, err := r.Store.ResolveProjectPermissions(ctx, req.ProjectID, req.UserID)
		switch {
		case err == nil && resolved != nil:
			grant = *resolved
		case failedRead(err):
			// The grant may be narrower than the role, so a failed read
			// leaves nothing to judge by.
			return p, fmt.Errorf("resolve project permissions: %w", err)
		}
	}
	perms, suspended := wsPerms, wsSuspended
	if req.ProjectID != "" {
		if perms, suspended, err = r.effective(ctx, p.WorkspaceID, req.ProjectID, req.UserID, role, plan, grant); err != nil {
			return p, err
		}
	}
	p.Workspace, p.Project, p.Suspended = wsPerms, perms, wsSuspended|suspended
	p.Languages, p.Coordinates = grant.Languages, grant.Coordinates

	if scopes != "" {
		if p, err = narrowToScopes(p, scopes, req.ProjectID); err != nil {
			return p, err
		}
	}
	if p.Kind == Tool {
		p = p.Without(ReviewDeniedToTools)
	}
	if role == "" && grant.Permissions == 0 {
		return p, ErrNoMember
	}
	return p, nil
}

// InWorkspace returns Resolve for the projects of req.WorkspaceID, for a
// request that asks about many of them. It reads what the caller holds in all
// of them at once, so the function it returns reads nothing. req.ProjectID is
// ignored. An error is one that Resolve would answer for every project.
func (r *Resolver) InWorkspace(ctx context.Context, req Request) (func(projectID string) (Principal, error), error) {
	if r == nil || r.Store == nil || req.UserID == "" || req.WorkspaceID == "" {
		return nil, ErrNoMember
	}
	scopes, tokenWS, err := r.scopes(ctx, req)
	if err != nil {
		return nil, err
	}
	req.Scopes, req.TokenWorkspace, req.ScopesRead = scopes, tokenWS, true

	read := &readStore{Store: r.Store}
	if read.membership, err = r.Store.GetMembership(ctx, req.WorkspaceID, req.UserID); failedRead(err) {
		return nil, fmt.Errorf("read workspace membership: %w", err)
	}
	if read.workspace, err = r.Store.GetWorkspace(ctx, req.WorkspaceID); failedRead(err) {
		return nil, fmt.Errorf("read the workspace's plan: %w", err)
	}
	role := req.Role
	if role == "" && read.membership != nil {
		role = read.membership.Role
	}
	if role != "" {
		if read.override, read.overridden, err = r.Store.GetWorkspaceRoleOverride(ctx, req.WorkspaceID, role); err != nil {
			return nil, fmt.Errorf("read workspace role override: %w", err)
		}
	}
	if read.grants, err = r.Store.ListProjectGrants(ctx, req.UserID); err != nil {
		return nil, err
	}
	if read.denies, err = r.Store.ListProjectDenies(ctx, req.WorkspaceID, req.UserID, role); err != nil {
		return nil, fmt.Errorf("read deny rules: %w", err)
	}
	one := &Resolver{Store: read}
	return func(projectID string) (Principal, error) {
		req.ProjectID = projectID
		return one.Resolve(ctx, req)
	}, nil
}

// readStore answers one member's reads in one workspace from what InWorkspace
// read.
type readStore struct {
	Store
	membership *platauth.Membership
	workspace  *platauth.Workspace
	override   platauth.Permission
	overridden bool
	grants     map[string]platauth.ProjectGrant
	denies     map[string]platauth.Permission
}

func (s *readStore) GetMembership(context.Context, string, string) (*platauth.Membership, error) {
	return s.membership, nil
}

func (s *readStore) GetWorkspace(context.Context, string) (*platauth.Workspace, error) {
	return s.workspace, nil
}

func (s *readStore) GetWorkspaceRoleOverride(context.Context, string, platauth.Role) (platauth.Permission, bool, error) {
	return s.override, s.overridden, nil
}

func (s *readStore) ResolveProjectPermissions(_ context.Context, projectID, _ string) (*platauth.ResolvedPermission, error) {
	g, ok := s.grants[projectID]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return g.Granted, g.Err
}

func (s *readStore) ResolveDenies(_ context.Context, _, projectID, _ string, _ platauth.Role) (platauth.Permission, error) {
	return s.denies[""] | s.denies[projectID], nil
}

// RoleGrant is a workspace role's permissions, with the workspace's
// override of the role. No role grants nothing.
func (r *Resolver) RoleGrant(ctx context.Context, workspaceID string, role platauth.Role) (platauth.ResolvedPermission, error) {
	if role == "" {
		return platauth.ResolvedPermission{}, nil
	}
	if workspaceID != "" {
		perms, ok, err := r.Store.GetWorkspaceRoleOverride(ctx, workspaceID, role)
		if err != nil {
			return platauth.ResolvedPermission{}, fmt.Errorf("read workspace role override: %w", err)
		}
		if ok {
			return platauth.ResolvedPermission{Permissions: perms}, nil
		}
	}
	return *platauth.DefaultPermissionsForRole(role), nil
}

// effective subtracts the deny rules from a grant, and what the plan suspends,
// which it returns as well. Deny rules that cannot be read are an error.
func (r *Resolver) effective(ctx context.Context, workspaceID, projectID, userID string, role platauth.Role, plan string, grant platauth.ResolvedPermission) (perms, suspended platauth.Permission, err error) {
	perms = grant.Permissions
	if workspaceID != "" {
		denied, err := r.Store.ResolveDenies(ctx, workspaceID, projectID, userID, role)
		if err != nil {
			return 0, 0, fmt.Errorf("read deny rules: %w", err)
		}
		perms &^= denied
	}
	suspended = perms & Suspends(plan, role)
	return perms &^ suspended, suspended, nil
}

// Suspends returns the permissions that a workspace's plan suspends for a
// workspace role. On a plan with one editor, only the owner changes the voice and
// the terms.
func Suspends(plan string, role platauth.Role) platauth.Permission {
	if role == platauth.RoleOwner || !billing.OnlyOwnerEdits(billing.Plan(plan)) {
		return 0
	}
	return platauth.CustodialPermissions
}

// scopes reads the request's token scopes as stored, empty for no token or a
// token whose scopes are empty, and the workspace the token was minted in,
// empty for no token. A token that was deleted or has expired holds nothing, so
// its member is ErrNoMember: what it was limited to is not known any more.
// Scopes that do not parse are ErrUnreadableScope.
func (r *Resolver) scopes(ctx context.Context, req Request) (string, string, error) {
	raw, ws := req.Scopes, req.TokenWorkspace
	if !req.ScopesRead {
		if req.TokenID == "" {
			return "", "", nil
		}
		t, err := r.Store.GetAPITokenByID(ctx, req.TokenID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return "", "", ErrNoMember
		case err != nil:
			return "", "", fmt.Errorf("load api token %s: %w", req.TokenID, err)
		case t.ExpiresAt != nil && !time.Now().Before(*t.ExpiresAt):
			return "", "", ErrNoMember
		}
		raw, ws = t.Scopes, t.WorkspaceID
	}
	if raw == "" {
		return "", ws, nil
	}
	if _, err := platauth.ParseScopes(raw); err != nil {
		return "", ws, fmt.Errorf("%w: %w", ErrUnreadableScope, err)
	}
	return raw, ws, nil
}

// narrowToScopes narrows a principal to its token's scopes. The project is
// narrowed by the scopes that apply to projectID, and the workspace by the
// unbound scopes alone, so a scope bound to one project grants nothing in
// the workspace or on another project (At). A token with no scope that
// reaches projectID is ErrNoMember there, as a caller with no membership is.
func narrowToScopes(p Principal, raw, projectID string) (Principal, error) {
	atWorkspace, err := platauth.ParseScopesAt(raw, "")
	if err != nil {
		return p, fmt.Errorf("%w: %w", ErrUnreadableScope, err)
	}
	atProject := atWorkspace
	if projectID != "" {
		if atProject, err = platauth.ParseScopesAt(raw, projectID); err != nil {
			return p, fmt.Errorf("%w: %w", ErrUnreadableScope, err)
		}
	}
	if projectID != "" && !atProject.IsFullAccess && atProject.Permissions == 0 {
		// No scope reaches the project: the token has no standing there.
		return p.Narrow(0, nil, nil), ErrNoMember
	}
	workspace := p.Workspace
	if !atProject.IsFullAccess {
		p = p.Narrow(atProject.Permissions, atProject.Languages, atProject.Coordinates)
	}
	p.Workspace = workspace
	if !atWorkspace.IsFullAccess {
		p.Workspace &= atWorkspace.Permissions
	}
	return p, nil
}

// OfPusher resolves the principal a stored write's stamp names, on a
// project of a workspace. An empty pusher has no principal.
func (r *Resolver) OfPusher(ctx context.Context, workspaceID, projectID string, by platstore.Pusher) (Principal, error) {
	if by.UserID == "" {
		return Principal{}, ErrNoMember
	}
	return r.Resolve(ctx, Request{UserID: by.UserID, ProjectID: projectID, WorkspaceID: workspaceID, Tool: by.Tool, TokenID: by.TokenID})
}

// PusherPrincipals answers OfPusher on the projects of the workspace with id
// workspaceID, for a writer that judges a stored write by its stamp in each
// project the write lands in (termslog.Log.Principals). What the pusher holds
// in all of them is read at once (InWorkspace).
func (r *Resolver) PusherPrincipals(workspaceID string) func(ctx context.Context, by platstore.Pusher) (func(projectID string) (Principal, error), error) {
	return func(ctx context.Context, by platstore.Pusher) (func(projectID string) (Principal, error), error) {
		return r.InWorkspace(ctx, Request{UserID: by.UserID, WorkspaceID: workspaceID, Tool: by.Tool, TokenID: by.TokenID})
	}
}

type contextKey struct{}

// WithContext returns ctx carrying p: the principal of the request or job ctx
// serves. The review gate judges what p itself stores by p, as resolved
// once, rather than resolving its stamp again.
func WithContext(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, p)
}

// FromContext returns the principal ctx carries.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(contextKey{}).(Principal)
	return p, ok
}

// carried returns the principal ctx carries when by is its stamp.
func carried(ctx context.Context, by platstore.Pusher) (Principal, bool) {
	p, ok := FromContext(ctx)
	if !ok || p.UserID == "" || p.Pusher() != by {
		return Principal{}, false
	}
	return p, true
}

// ProjectPermissions answers what a stored write's pusher may do on a
// project of the workspace, for the review gate: the principal ctx carries
// when the write is its own, and otherwise the principal the stamp resolves
// to.
func (r *Resolver) ProjectPermissions(workspaceID string) func(ctx context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error) {
	return func(ctx context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error) {
		if p, ok := carried(ctx, by); ok {
			return p.At(projectID), nil
		}
		p, err := r.OfPusher(ctx, workspaceID, projectID, by)
		if errors.Is(err, ErrNoMember) {
			return 0, nil
		}
		return p.Project, err
	}
}

// WorkspacePermissions answers what a stored write's pusher may do with an
// effect on the whole workspace, for the review gate.
func (r *Resolver) WorkspacePermissions(workspaceID string) func(ctx context.Context, by platstore.Pusher) (platauth.Permission, error) {
	return func(ctx context.Context, by platstore.Pusher) (platauth.Permission, error) {
		if p, ok := carried(ctx, by); ok {
			return p.Workspace, nil
		}
		p, err := r.OfPusher(ctx, workspaceID, "", by)
		if errors.Is(err, ErrNoMember) {
			return 0, nil
		}
		return p.Workspace, err
	}
}
