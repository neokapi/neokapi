// Package auth provides user authentication, workspace management,
// and authorization primitives for the neokapi platform.
package auth

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxPersonName bounds the name a person sets, in characters.
const MaxPersonName = 80

// CleanPersonName trims a name a person typed and checks it, returning the
// name or why it is refused. Control and format characters (bidi overrides,
// zero-width joiners) are refused, so a name cannot reorder or hide text
// around it.
func CleanPersonName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if utf8.RuneCountInString(name) > MaxPersonName {
		return "", errors.New("name is longer than 80 characters")
	}
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return "", errors.New("name contains a control or format character")
	}
	return name, nil
}

// ShownName is the name to show for a person: the name they set, else their
// handle (the slug of their personal workspace), else the part of their email
// before the @. A full email address is never shown as a name, and neither is
// a user id.
func ShownName(u *User, handle string) string {
	if u == nil {
		return ""
	}
	if name := strings.TrimSpace(u.Name); name != "" {
		return name
	}
	if handle != "" {
		return handle
	}
	local, _, _ := strings.Cut(u.Email, "@")
	return local
}

// User represents an authenticated user.
//
// OnboardedAt is set when the user has completed onboarding (chosen a handle
// and had their personal workspace created). Until then, the user has a
// session but no workspace; the web app routes them through /welcome.
type User struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Name is the name the person set. It is empty, and left out of the
	// JSON, until they set one; ShownName answers what to show meanwhile.
	Name        string     `json:"name,omitempty"`
	AvatarURL   string     `json:"avatar_url"`
	OIDCSub     string     `json:"oidc_sub,omitempty"`
	OnboardedAt *time.Time `json:"onboarded_at,omitempty"`
	// Locale is the user's preferred UI/communication locale (BCP-47 primary
	// subtag, e.g. "en", "nb"). Captured from Accept-Language at first
	// sign-in; empty means unknown and callers fall back to English.
	// Transactional emails are rendered in this locale when a localized
	// template set exists.
	Locale    string    `json:"locale,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// EmailChangeRequest is a pending email-change request.
// The plaintext token is sent to the new email address; the hash is stored.
type EmailChangeRequest struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	NewEmail  string    `json:"new_email"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// SlugReservation records that a workspace slug is held during a rename grace
// period and cannot be reused for another workspace until ReservedUntil.
type SlugReservation struct {
	Slug          string    `json:"slug"`
	WorkspaceID   string    `json:"workspace_id"`
	ReservedUntil time.Time `json:"reserved_until"`
	CreatedAt     time.Time `json:"created_at"`
}

// WorkspaceType distinguishes personal from team workspaces.
type WorkspaceType string

const (
	WorkspaceTypePersonal WorkspaceType = "personal"
	WorkspaceTypeTeam     WorkspaceType = "team"
)

// DashboardVisibility controls public access to the Pulse dashboard.
type DashboardVisibility string

const (
	DashboardPrivate  DashboardVisibility = "private"  // workspace members only
	DashboardUnlisted DashboardVisibility = "unlisted" // accessible via direct URL, not indexed
	DashboardPublic   DashboardVisibility = "public"   // listed, indexed, discoverable
)

// ValidDashboardVisibility is the set of valid DashboardVisibility values.
var ValidDashboardVisibility = map[DashboardVisibility]bool{
	DashboardPrivate:  true,
	DashboardUnlisted: true,
	DashboardPublic:   true,
}

// WorkspaceVisibility is the visibility a workspace's dashboard has in
// force: its own setting for a team workspace, and private for a personal
// one or a workspace with none set. The Pulse dashboard and content delivery
// both read it, so a workspace is public to one exactly when it is to the
// other.
func WorkspaceVisibility(ws *Workspace) DashboardVisibility {
	if ws == nil || ws.Type != WorkspaceTypeTeam || ws.DashboardVisibility == "" {
		return DashboardPrivate
	}
	return ws.DashboardVisibility
}

// PulseTermSources controls which terminology sources are exposed on the Pulse dashboard.
type PulseTermSources struct {
	Terminology     bool `json:"terminology"`      // standard terminology
	VoiceVocabulary bool `json:"brand_vocabulary"` // product names, taglines, do/don't
}

// Workspace is the top-level organizational unit containing projects, members, and resources.
type Workspace struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Slug                string              `json:"slug"`
	Description         string              `json:"description"`
	LogoURL             string              `json:"logo_url"`
	Type                WorkspaceType       `json:"type"`
	Languages           []string            `json:"languages,omitempty"`
	Plan                string              `json:"plan"`
	StripeCustomerID    string              `json:"stripe_customer_id,omitempty"`
	DashboardVisibility DashboardVisibility `json:"dashboard_visibility"`
	PulseAccessKey      string              `json:"pulse_access_key,omitempty"` // opaque key for unlisted dashboard access
	PulseTermSources    PulseTermSources    `json:"pulse_term_sources"`
	VoiceProfileID      string              `json:"voice_profile_id,omitempty"` // default voice profile for workspace
	PreferredModel      string              `json:"preferred_model,omitempty"`  // per-workspace platform AI model (customer model choice; empty = platform default)
	Role                Role                `json:"role,omitempty"`             // current user's role (populated by list/get with user context)
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

// Role defines a member's permission level within a workspace.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

// ValidRoles is the set of valid Role values.
var ValidRoles = map[Role]bool{
	RoleOwner:  true,
	RoleAdmin:  true,
	RoleMember: true,
	RoleViewer: true,
}

// Membership ties a user to a workspace with a specific role.
type Membership struct {
	UserID      string    `json:"user_id"`
	WorkspaceID string    `json:"workspace_id"`
	Role        Role      `json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

// UnclaimedProject represents an anonymous project awaiting user claim.
type UnclaimedProject struct {
	ProjectID             string    `json:"project_id"`
	ClaimToken            string    `json:"-"` // hashed token stored in DB
	Name                  string    `json:"name"`
	DefaultSourceLanguage string    `json:"default_source_language"`
	TargetLanguages       string    `json:"target_languages"` // comma-separated
	CreatedAt             time.Time `json:"created_at"`
	ExpiresAt             time.Time `json:"expires_at"`
}

// APIToken represents a long-lived, revocable API token for CI/CD and programmatic access.
//
// A token always belongs to a member (UserID), who is accountable for what it
// does and whose membership decides what it may do. A personal token acts as
// that member. A tool token (ToolName set) acts as the named tool: the server
// records the tool as the actor and the member as the one who issued it. See
// AuthorIdentity.
type APIToken struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	// ToolName, when set, makes this a tool token: the token of an automated
	// pass such as a CI workflow or a kapi-action step. Empty means a personal
	// token.
	ToolName string `json:"tool_name,omitempty"`
	// IssuedBy is the member who minted a tool token, which is UserID. Empty
	// for a personal token.
	IssuedBy string `json:"issued_by,omitempty"`
	// IssuerName is the issuing member's display name, filled in for a listing.
	IssuerName  string     `json:"issuer_name,omitempty"`
	TokenPrefix string     `json:"token_prefix"` // first 8 chars for display
	Scopes      string     `json:"scopes"`       // JSON array, default '["*"]'
	LastUsedAt  *time.Time `json:"last_used_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// IsTool reports whether the token is a tool token.
func (t *APIToken) IsTool() bool { return t != nil && t.ToolName != "" }

// AgentIdentityPrefix marks an agent acting for a person, as the framework
// writes a decider into state (core/state: "agent/<client>").
const AgentIdentityPrefix = "agent/"

// ToolIdentityPrefix marks a tool acting under a member's tool token.
//
// Both prefixes contain "/", which no user ID ever does, so a machine identity
// can never collide with the identity of a human reviewer. A change-set a tool
// proposed therefore has an author nobody can be, and is reviewable by every
// person in the workspace, including the member who issued the token.
const ToolIdentityPrefix = "tool/"

// IsMachineIdentity reports whether an actor string names an agent or a tool
// rather than a user.
func IsMachineIdentity(actor string) bool {
	return strings.HasPrefix(actor, AgentIdentityPrefix) || strings.HasPrefix(actor, ToolIdentityPrefix)
}

// ToolOfIdentity returns the tool name of a "tool/<name>" identity.
func ToolOfIdentity(actor string) (string, bool) {
	return strings.CutPrefix(actor, ToolIdentityPrefix)
}

// AuthorIdentity is the identity that work authored under this token is
// recorded against: "tool/<name>" for a tool token, the owning user otherwise.
//
// Authorization still resolves from UserID's workspace membership, narrowed by
// the token's scopes, and a tool token is refused every review action. Only
// the authorship record moves.
func (t *APIToken) AuthorIdentity() string {
	if t == nil {
		return ""
	}
	if t.ToolName == "" {
		return t.UserID
	}
	return ToolIdentityPrefix + t.ToolName
}

// ErrInvalidToolName rejects a tool name that could not be part of a stable,
// unambiguous identity string.
var ErrInvalidToolName = errors.New(
	"tool name must be 1-64 characters of lowercase letters, digits, '-' or '_', " +
		"starting and ending with a letter or digit")

// toolNamePattern is narrow because the name becomes half of an identity that
// gates review: it holds no "/" (which would let it pose as another identity
// namespace), does not vary by case, and reads in an audit trail without
// quoting.
var toolNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,62}[a-z0-9])?$`)

// ValidateToolName checks a proposed tool name. An empty name is valid and
// means a personal token.
func ValidateToolName(name string) error {
	if name == "" {
		return nil
	}
	if !toolNamePattern.MatchString(name) {
		return ErrInvalidToolName
	}
	if slices.Contains(ReservedToolNames, name) {
		return ErrReservedToolName
	}
	return nil
}

// The tool names the server's own work is filed under: the context scan's
// term candidates, the target terms it proposes, and the word rules a voice
// profile's repeated corrections propose. The review deck reads that work as
// directed by no member unless the log names one, so no token may carry one.
const (
	ScanToolName        = "context-scan"
	ProposalToolName    = "term-proposal"
	CorrectionsToolName = "voice-corrections"
)

// ReservedToolNames are the tool names no token may carry.
var ReservedToolNames = []string{ScanToolName, ProposalToolName, CorrectionsToolName}

// ErrReservedToolName rejects a tool name the server's own jobs use.
var ErrReservedToolName = errors.New("tool name is reserved for the server's own jobs")

// RoleTemplate defines a named permission bundle within a workspace.
// Workspace admins can create, rename, and customize role templates.
type RoleTemplate struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	Name        string     `json:"name"`
	DisplayName string     `json:"display_name"`
	Description string     `json:"description"`
	Permissions Permission `json:"permissions"`
	IsBuiltin   bool       `json:"is_builtin"`
	Position    int        `json:"position"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// ProjectMembership ties a user to a project with a role template, an optional
// language scope, and an optional region of the project's context space.
type ProjectMembership struct {
	ProjectID   string   `json:"project_id"`
	UserID      string   `json:"user_id"`
	RoleID      string   `json:"role_id"`
	WorkspaceID string   `json:"workspace_id"`
	Languages   []string `json:"languages"`
	// Coordinates is the region this membership governs: a partial point, empty
	// meaning the whole space. Combined with a coordinate-scoped permission it is
	// what makes the holder a custodian of that region rather than of everything.
	Coordinates CoordinateFilter `json:"coordinates,omitempty"`
	// BilledToWorkspaceID names the workspace that pays for this membership when
	// it is a custodian seat. It is always WorkspaceID today and is not exposed:
	// a member governs content in the workspace they belong to, so the two cannot
	// differ yet.
	//
	// The case that separates them is an agency custodian governing a client's
	// point, billed to the agency. It is the one part of workspace-crossing
	// custody that is expensive to retrofit, since it reaches the seat count
	// every plan is priced on. Everything else about that case is
	// deliberately undesigned.
	BilledToWorkspaceID string    `json:"-"`
	CreatedAt           time.Time `json:"created_at"`
}

// ResolvedPermission is the effective permissions for a user in a project context.
type ResolvedPermission struct {
	Permissions Permission `json:"permissions"`
	Languages   []string   `json:"languages"` // empty = all languages
	// Coordinates is the union of the regions the user's grants cover on this
	// project, empty meaning the whole space. Two narrow memberships add up
	// rather than cancelling out.
	Coordinates CoordinateReach `json:"coordinates,omitempty"`
}

// Group is a named set of users within a workspace that can be bound to project
// roles in bulk (teams).
type Group struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	MemberCount int       `json:"member_count,omitempty"`
}

// GroupRoleBinding binds a group to a role template on a project, optionally
// scoped to specific languages and to a region of the context space.
type GroupRoleBinding struct {
	ID          string   `json:"id"`
	GroupID     string   `json:"group_id"`
	WorkspaceID string   `json:"workspace_id"`
	ProjectID   string   `json:"project_id"`
	RoleID      string   `json:"role_id"`
	Languages   []string `json:"languages"`
	// Coordinates scopes the binding the way ProjectMembership.Coordinates scopes
	// a direct membership. It is carried here too because permission resolution
	// unions both sources: without it, a group binding would hand out
	// unconstrained custody through a door the direct grant had closed.
	Coordinates CoordinateFilter `json:"coordinates,omitempty"`
	CreatedAt   time.Time        `json:"created_at"`
}

// DenySubjectType identifies what a deny rule applies to.
type DenySubjectType string

const (
	DenySubjectUser  DenySubjectType = "user"
	DenySubjectRole  DenySubjectType = "role"  // workspace role (owner/admin/member/viewer)
	DenySubjectGroup DenySubjectType = "group" // group ID
)

// DenyRule is a negative permission that always overrides grants. A rule with an
// empty ProjectID applies workspace-wide.
type DenyRule struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	SubjectType DenySubjectType `json:"subject_type"`
	SubjectID   string          `json:"subject_id"`
	ProjectID   string          `json:"project_id"` // empty = workspace-wide
	DeniedPerms Permission      `json:"denied_perms"`
	Reason      string          `json:"reason"`
	CreatedAt   time.Time       `json:"created_at"`
}

// SoDMode is the separation-of-duties enforcement level for a workspace.
type SoDMode string

const (
	SoDOff   SoDMode = "off"   // no separation enforced
	SoDWarn  SoDMode = "warn"  // record a warning but allow
	SoDBlock SoDMode = "block" // reject the action
)

// ValidSoDModes is the set of valid SoDMode values.
var ValidSoDModes = map[SoDMode]bool{SoDOff: true, SoDWarn: true, SoDBlock: true}

// DefaultPermissionsForRole returns the fallback project permissions when no explicit
// project membership exists, based on the user's workspace role.
func DefaultPermissionsForRole(wsRole Role) *ResolvedPermission {
	switch wsRole {
	case RoleOwner, RoleAdmin:
		return &ResolvedPermission{Permissions: PermAll}
	case RoleMember:
		return &ResolvedPermission{Permissions: PermViewContent | PermTranslate | PermManageFiles | PermRunFlows}
	default:
		return &ResolvedPermission{Permissions: PermViewContent}
	}
}

// Invite represents a workspace invitation.
type Invite struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Code        string    `json:"code"`
	Email       string    `json:"email,omitempty"`
	Role        Role      `json:"role"`
	MaxUses     int       `json:"max_uses"`
	UseCount    int       `json:"use_count"`
	CreatedBy   string    `json:"created_by"`
	ExpiresAt   time.Time `json:"expires_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// AgentMode defines @bravo's interaction mode.
type AgentMode string

const (
	AgentModeAsk      AgentMode = "ask"      // read-only, advisory
	AgentModeCoworker AgentMode = "coworker" // full tool access
	AgentModeVoice    AgentMode = "voice"    // voice scoped
)

// ValidAgentModes is the set of valid AgentMode values.
var ValidAgentModes = map[AgentMode]bool{
	AgentModeAsk:      true,
	AgentModeCoworker: true,
	AgentModeVoice:    true,
}

// ModePermissionCeiling returns the maximum permissions allowed for a given agent mode.
func ModePermissionCeiling(mode AgentMode) Permission {
	switch mode {
	case AgentModeAsk:
		return PermViewContent
	case AgentModeCoworker:
		return PermAll
	case AgentModeVoice:
		return PermViewContent | PermManageVoice | PermReview
	default:
		return PermViewContent // safe default
	}
}

// SessionGrant represents a just-in-time, ephemeral permission scope for
// an @bravo conversation or MCP tool session.
type SessionGrant struct {
	SessionID   string     `json:"session_id"`  // conversation ID or MCP session ID
	UserID      string     `json:"user_id"`     // who granted
	Permissions Permission `json:"permissions"` // bitmask subset of user's permissions
	Languages   []string   `json:"languages"`   // language constraint (empty = all)
	ProjectIDs  []string   `json:"project_ids"` // project constraint (empty = all)
	Mode        AgentMode  `json:"mode"`        // current interaction mode
	ExpiresAt   time.Time  `json:"expires_at"`  // auto-expire
}
