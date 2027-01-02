package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/id"
)

// AuthService provides authentication and workspace business logic.
type AuthService struct {
	store     auth.AuthStore
	jwtSecret string

	// tracker captures workspace/member/project lifecycle analytics events.
	// Optional; nil disables capture (see Services.SetEventTracker).
	tracker EventTracker

	// admit checks a person before they join a workspace (SetAdmission).
	admit Admission

	// emailChanged gets an account whose email address has changed (OnEmailChange).
	emailChanged func(ctx context.Context, user *platauth.User, former string)
}

// Admission checks that a person may join a workspace. What it checked holds until done,
// which the caller calls after the person has joined. done is nil with an error.
type Admission func(ctx context.Context, workspaceID string) (done func(), err error)

// SetAdmission sets the check that AcceptInvite makes before a person joins.
func (s *AuthService) SetAdmission(admit Admission) { s.admit = admit }

// OnEmailChange sets what runs when an account takes over the address of a sign-in.
// former is the address that it had until then.
func (s *AuthService) OnEmailChange(run func(ctx context.Context, user *platauth.User, former string)) {
	s.emailChanged = run
}

// NotAdmittedError is an error of the Admission check for an invitation.
type NotAdmittedError struct {
	WorkspaceID string
	Err         error
}

func (e *NotAdmittedError) Error() string { return "join the workspace: " + e.Err.Error() }

func (e *NotAdmittedError) Unwrap() error { return e.Err }

// NewAuthService creates a new AuthService.
func NewAuthService(store auth.AuthStore, jwtSecret string) *AuthService {
	return &AuthService{store: store, jwtSecret: jwtSecret}
}

// AcceptedInvite is what a redeemed invite joined: the workspace, and the role
// the accepting user now holds in it. Slug and name are best-effort: a
// workspace read that fails after the membership is written leaves them empty
// rather than undoing a completed join.
type AcceptedInvite struct {
	// InviteID is the invitation's own id, which names it in the audit log.
	InviteID      string
	WorkspaceID   string
	WorkspaceSlug string
	WorkspaceName string
	Role          platauth.Role
}

// SignIn is what the identity provider returned about a person.
type SignIn struct {
	Email     string
	Name      string
	AvatarURL string
	// Issuer is the identity provider, and Subject the person's id there.
	Issuer  string
	Subject string
	// Locale is the preferred locale of the sign-in request (a BCP-47 primary
	// subtag, e.g. from Accept-Language). Empty means unknown.
	Locale string
}

// GetOrCreateUser returns the account of a sign-in, and creates it at the first one.
//
// An account is found by its email address. When no account has the address, it is the
// one that the same sign-in at the same provider belonged to last, whose address then
// changed there. That account takes over the new address.
//
// On first creation, the user record is created but no personal workspace is
// provisioned. The web app routes new users through /welcome, where they pick a
// handle, after which CompleteOnboarding creates the workspace. The locale is stored
// on first creation and for users that have none yet.
func (s *AuthService) GetOrCreateUser(ctx context.Context, in SignIn) (*platauth.User, error) {
	if in.Email == "" {
		return nil, errors.New("email is required")
	}
	u, moved, err := s.find(ctx, in)
	if err == nil && moved {
		former := u.Email
		u.Email = in.Email
		if err := s.store.UpdateUser(ctx, u); err != nil {
			return nil, fmt.Errorf("take over the new email address: %w", err)
		}
		if s.emailChanged != nil {
			s.emailChanged(ctx, u, former)
		}
	}
	if err == nil {
		changed := false
		if in.Subject != "" && (u.OIDCSub != in.Subject || u.OIDCIssuer != in.Issuer) {
			u.OIDCIssuer, u.OIDCSub = in.Issuer, in.Subject
			changed = true
		}
		if in.Locale != "" && u.Locale == "" {
			u.Locale = in.Locale
			changed = true
		}
		if changed {
			if err := s.store.UpdateUser(ctx, u); err != nil {
				slog.WarnContext(ctx, "the sign-in of a user was not stored", "user_id", u.ID, "error", err)
			}
		}
		return u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("find the user of a sign-in: %w", err)
	}
	u = &platauth.User{
		Email:      in.Email,
		Name:       in.Name,
		AvatarURL:  in.AvatarURL,
		OIDCIssuer: in.Issuer,
		OIDCSub:    in.Subject,
		Locale:     in.Locale,
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

// find returns the account of a sign-in, or sql.ErrNoRows. moved is set when the account
// has another address, and was found by the person's id at the provider.
func (s *AuthService) find(ctx context.Context, in SignIn) (u *platauth.User, moved bool, err error) {
	u, err = s.store.GetUserByEmail(ctx, in.Email)
	if errors.Is(err, sql.ErrNoRows) {
		u, err = s.store.GetUserBySignIn(ctx, in.Issuer, in.Subject)
		moved = err == nil
	}
	return u, moved, err
}

// AccountOf returns the account that GetOrCreateUser gives to a sign-in, or nil when it
// would create one. linked reports whether the last sign-in to that account had the same
// id at the same provider. It changes nothing.
func (s *AuthService) AccountOf(ctx context.Context, in SignIn) (u *platauth.User, linked bool, err error) {
	u, _, err = s.find(ctx, in)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("find the user of a sign-in: %w", err)
	}
	sameProvider := u.OIDCIssuer == "" || u.OIDCIssuer == in.Issuer
	return u, in.Subject != "" && u.OIDCSub == in.Subject && sameProvider, nil
}

// NeedsOnboarding reports whether the user has yet to choose a handle and get
// their personal workspace.
//
// An account whose personal workspace predates the onboarding flow has
// OnboardedAt nil, and is marked as onboarded here. A membership of somebody
// else's personal workspace is no onboarding.
func (s *AuthService) NeedsOnboarding(ctx context.Context, userID string) (bool, error) {
	u, err := s.store.GetUser(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("get user: %w", err)
	}
	personal, err := s.findPersonalWorkspace(ctx, userID)
	if err != nil {
		return false, err
	}
	if personal == nil {
		return true, nil
	}
	if u.OnboardedAt == nil {
		_, _ = s.store.MarkUserOnboarded(ctx, userID, time.Now().UTC())
	}
	return false, nil
}

// SuggestSlug derives a candidate handle from an email address. The result
// may collide with an existing workspace or reserved slug; callers should
// resolve to a unique value via FindAvailableSlug or surface validation
// errors to the user.
func SuggestSlug(email string) string {
	return platauth.SuggestSlug(email)
}

// findAvailableSlugMaxAttempts caps how many `base`, `base-2`, … `base-N`
// candidates we evaluate before giving up. The whole batch is checked in one
// query, so the cap is about UX (avoid suggesting "asgeirf-87"), not cost.
const findAvailableSlugMaxAttempts = 100

// FindAvailableSlug returns the first slug derived from `base` that is not
// taken and not reserved, by appending -2, -3, etc. as needed.
//
// All candidates are tested in a single round trip via ListTakenSlugs, so
// this stays at one DB query no matter how crowded the chosen base is.
func (s *AuthService) FindAvailableSlug(ctx context.Context, base string) (string, error) {
	if base == "" {
		return "", errors.New("base slug is required")
	}
	candidates := make([]string, 0, findAvailableSlugMaxAttempts)
	candidates = append(candidates, base)
	for i := 2; i <= findAvailableSlugMaxAttempts; i++ {
		candidates = append(candidates, fmt.Sprintf("%s-%d", base, i))
	}
	taken, err := s.store.ListTakenSlugs(ctx, candidates)
	if err != nil {
		return "", err
	}
	for _, c := range candidates {
		if !taken[c] && platauth.ValidateWorkspaceSlug(c) == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("could not find unique slug for %s", base)
}

// IsSlugAvailable reports whether the given slug is well-formed and not in
// use (either as an active workspace slug or as a reserved-on-rename slug).
// The returned reason is a short tag for the client when available is false:
// "invalid" (the format), "not_allowed" (a word of Bowrain's own addresses),
// "taken" (a workspace has it) or "reserved" (another workspace had it).
func (s *AuthService) IsSlugAvailable(ctx context.Context, slug string) (bool, string, error) {
	if platauth.ValidateSlug(slug) != nil {
		return false, "invalid", nil
	}
	if platauth.IsReservedWorkspaceSlug(slug) {
		return false, "not_allowed", nil
	}
	if inUse, err := s.slugInUse(ctx, slug); err != nil {
		return false, "", err
	} else if inUse {
		return false, "taken", nil
	}
	if _, _, reserved, err := s.store.IsSlugReserved(ctx, slug); err != nil {
		return false, "", fmt.Errorf("check reserved: %w", err)
	} else if reserved {
		return false, "reserved", nil
	}
	return true, "", nil
}

// Onboarding is the result of CompleteOnboarding.
type Onboarding struct {
	// Workspace is the personal workspace of the account.
	Workspace *platauth.Workspace
	// Created is true when this call created the workspace.
	Created bool
	// First is true when this call marked the account as onboarded.
	First bool
}

// CompleteOnboarding marks the user as onboarded and creates their personal
// workspace with the chosen slug. If the user is already onboarded with a
// personal workspace, it is returned without modification (idempotent).
//
// The second return reports whether this call is the one that turned the
// account into a workspace: it provisioned the personal workspace and won the
// conditional onboarded_at write. It is false on the idempotent path and false
// for an account that predates the marker, so a first-run side effect gated on
// it fires exactly once per account, ever.
func (s *AuthService) CompleteOnboarding(ctx context.Context, userID, slug, displayName string) (Onboarding, error) {
	if userID == "" {
		return Onboarding{}, errors.New("user ID is required")
	}
	if slug == "" {
		return Onboarding{}, refusal.New("slug is required")
	}
	displayName, err := platauth.CleanPersonName(displayName)
	if err != nil {
		return Onboarding{}, refusal.From(err)
	}
	u, err := s.store.GetUser(ctx, userID)
	if err != nil {
		return Onboarding{}, fmt.Errorf("get user: %w", err)
	}
	// Idempotent: if user already has a personal workspace, return it.
	existing, err := s.findPersonalWorkspace(ctx, userID)
	if err != nil {
		return Onboarding{}, err
	}
	if existing != nil {
		_, _ = s.store.MarkUserOnboarded(ctx, userID, time.Now().UTC())
		return Onboarding{Workspace: existing}, nil
	}
	if err := s.checkNewSlug(ctx, slug); err != nil {
		return Onboarding{}, err
	}
	// The display name the person typed is their own name, as well as the
	// first name of their workspace.
	if displayName != "" && u.Name == "" {
		u.Name = displayName
		if err := s.store.UpdateUser(ctx, u); err != nil {
			return Onboarding{}, fmt.Errorf("set name: %w", err)
		}
	}
	if displayName == "" {
		displayName = u.Name
	}
	if displayName == "" {
		displayName = slug
	}
	w := &platauth.Workspace{
		Name: displayName,
		Slug: slug,
		Type: platauth.WorkspaceTypePersonal,
	}
	if err := s.createWorkspaceWithOwner(ctx, w, userID); err != nil {
		return Onboarding{}, err
	}
	// Stamped after the workspace exists: a marker set ahead of a failed
	// creation would leave the account looking onboarded with nothing to open.
	first, err := s.store.MarkUserOnboarded(ctx, userID, time.Now().UTC())
	if err != nil {
		return Onboarding{Workspace: w, Created: true}, fmt.Errorf("mark onboarded: %w", err)
	}
	return Onboarding{Workspace: w, Created: true, First: first}, nil
}

// ChangeAddress gives a workspace another address (slug) and keeps the one it
// had reserved for it. A slug it cannot have is a refusal
// (auth.AddressTaken when it is another's).
func (s *AuthService) ChangeAddress(ctx context.Context, workspaceID, slug string) error {
	if err := platauth.ValidateWorkspaceSlug(slug); err != nil {
		return refusal.From(err)
	}
	return s.store.ChangeAddress(ctx, workspaceID, slug, time.Now().UTC().Add(auth.SlugReservationWindow))
}

// checkNewSlug returns a refusal when no new workspace can have slug.
func (s *AuthService) checkNewSlug(ctx context.Context, slug string) error {
	if err := platauth.ValidateWorkspaceSlug(slug); err != nil {
		return refusal.From(err)
	}
	taken, err := s.isSlugTaken(ctx, slug)
	if err != nil {
		return err
	}
	if taken {
		return auth.AddressTaken(slug)
	}
	return nil
}

// slugInUse reports whether slug is the address or the id of a workspace.
func (s *AuthService) slugInUse(ctx context.Context, slug string) (bool, error) {
	for _, read := range []func(context.Context, string) (*platauth.Workspace, error){
		s.store.GetWorkspaceBySlug, s.store.GetWorkspace,
	} {
		if _, err := read(ctx, slug); err == nil {
			return true, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("look the slug up: %w", err)
		}
	}
	return false, nil
}

// isSlugTaken reports whether `slug` is in use as an active workspace slug or
// as an id, held by an active rename reservation, or named by stored rows.
func (s *AuthService) isSlugTaken(ctx context.Context, slug string) (bool, error) {
	if inUse, err := s.slugInUse(ctx, slug); err != nil || inUse {
		return inUse, err
	}
	_, _, reserved, err := s.store.IsSlugReserved(ctx, slug)
	if err != nil {
		return false, fmt.Errorf("check reserved: %w", err)
	}
	return reserved, nil
}

// findPersonalWorkspace returns the user's personal workspace if any.
func (s *AuthService) findPersonalWorkspace(ctx context.Context, userID string) (*platauth.Workspace, error) {
	workspaces, err := s.store.ListWorkspaces(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	return platauth.PersonalWorkspace(workspaces), nil
}

// GenerateToken creates a JWT for the given user.
func (s *AuthService) GenerateToken(user *platauth.User, expiry time.Duration) (string, error) {
	return platauth.GenerateToken(user, s.jwtSecret, expiry)
}

// GenerateSessionToken creates a JWT of the sign-in sessionID for user.
func (s *AuthService) GenerateSessionToken(user *platauth.User, sessionID string, expiry time.Duration) (string, error) {
	return platauth.GenerateSessionToken(user, sessionID, s.jwtSecret, expiry)
}

// GenerateExchangedToken creates a JWT that acts as the API token t for user.
func (s *AuthService) GenerateExchangedToken(user *platauth.User, t *platauth.APIToken, expiry time.Duration) (string, error) {
	return platauth.GenerateExchangedToken(user, t, s.jwtSecret, expiry)
}

// CreateWorkspaceWithOwner creates a workspace and adds the user as owner. A
// slug that no new workspace can have is a refusal.
func (s *AuthService) CreateWorkspaceWithOwner(ctx context.Context, w *platauth.Workspace, ownerID string) error {
	if w == nil {
		return errors.New("workspace is required")
	}
	if w.Slug != "" {
		if err := s.checkNewSlug(ctx, w.Slug); err != nil {
			return err
		}
	}
	return s.createWorkspaceWithOwner(ctx, w, ownerID)
}

// createWorkspaceWithOwner is CreateWorkspaceWithOwner for a slug that was
// checked.
func (s *AuthService) createWorkspaceWithOwner(ctx context.Context, w *platauth.Workspace, ownerID string) error {
	if w.Name == "" {
		return errors.New("workspace name is required")
	}
	if w.Slug == "" {
		return errors.New("workspace slug is required")
	}
	if ownerID == "" {
		return errors.New("owner ID is required")
	}
	if err := s.store.CreateWorkspace(ctx, w); err != nil {
		return fmt.Errorf("create workspace: %w", err)
	}
	if err := s.store.AddMember(ctx, w.ID, ownerID, platauth.RoleOwner); err != nil {
		return fmt.Errorf("add owner: %w", err)
	}
	// Seed default role templates for the new workspace.
	seedErr := s.store.SeedDefaultRoleTemplates(ctx, w.ID)

	props := analytics.Props(w.ID, "")
	props["workspace_type"] = string(w.Type)
	track(ctx, s.tracker, ownerID, analytics.EventWorkspaceCreated, props)

	if seedErr != nil {
		// Log but don't fail: workspace and owner were created successfully.
		return nil
	}
	return nil
}

// Store returns the underlying AuthStore.
func (s *AuthService) Store() auth.AuthStore {
	return s.store
}

// CreateAnonymousProject creates an unclaimed project with a claim token.
// Returns the plaintext claim token (caller must persist it). The project
// keeps projectID when the caller sends one (a recipe's own `id:`), and is
// minted one otherwise.
func (s *AuthService) CreateAnonymousProject(ctx context.Context, projectID, name, sourceLoc string, targetLocs []string) (_, claimToken string, err error) {
	if name == "" {
		return "", "", errors.New("project name is required")
	}
	if sourceLoc == "" {
		return "", "", errors.New("source locale is required")
	}
	if projectID == "" {
		projectID = id.New()
	}

	// Generate claim token: clm_ + 32 random hex bytes.
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", "", fmt.Errorf("generate claim token: %w", err)
	}
	claimToken = "clm_" + hex.EncodeToString(tokenBytes)

	// Hash the token for storage.
	hash := sha256.Sum256([]byte(claimToken))
	tokenHash := hex.EncodeToString(hash[:])

	targets := strings.Join(targetLocs, ",")
	expiresAt := time.Now().Add(7 * 24 * time.Hour) // 7 days

	if err := s.store.CreateUnclaimedProject(ctx, projectID, tokenHash, name, sourceLoc, targets, expiresAt); err != nil {
		return "", "", fmt.Errorf("create unclaimed project: %w", err)
	}

	return projectID, claimToken, nil
}

// What refuses a claim. Any other error of ReadClaim says that it could not be
// read, and the claim may be tried again.
var (
	// ErrClaimUnknown is a token that waits for no claim: it was spent, or its
	// project was deleted, or nobody issued it.
	ErrClaimUnknown = errors.New("invalid claim token")
	ErrClaimExpired = errors.New("claim token expired")
	// ErrNoPersonalWorkspace is a person with no workspace to claim into.
	ErrNoPersonalWorkspace = errors.New("no personal workspace found")
)

// Claim is a project that waits to be claimed, and the workspace it goes into.
type Claim struct {
	ProjectID string
	Workspace *platauth.Workspace
}

// ReadClaim reads what claimToken claims for userID, whose personal workspace
// the project goes into. It changes nothing. The caller moves the project and
// then spends the token (SpendClaim), so a claim that fails in between can be
// made again.
func (s *AuthService) ReadClaim(ctx context.Context, userID, claimToken string) (*Claim, error) {
	hash := sha256.Sum256([]byte(claimToken))
	unclaimed, err := s.store.GetUnclaimedByToken(ctx, hex.EncodeToString(hash[:]))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrClaimUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("read the claim token: %w", err)
	}
	if time.Now().After(unclaimed.ExpiresAt) {
		return nil, ErrClaimExpired
	}

	personal, err := s.findPersonalWorkspace(ctx, userID)
	if err != nil {
		return nil, err
	}
	if personal == nil {
		return nil, ErrNoPersonalWorkspace
	}
	return &Claim{ProjectID: unclaimed.ProjectID, Workspace: personal}, nil
}

// SpendClaim ends the token of a claim whose project is in its workspace. The
// token claims nothing from then on.
func (s *AuthService) SpendClaim(ctx context.Context, userID string, claim *Claim) error {
	if err := s.store.DeleteUnclaimed(ctx, claim.ProjectID); err != nil {
		return fmt.Errorf("spend the claim token: %w", err)
	}
	track(ctx, s.tracker, userID, analytics.EventProjectClaimed,
		analytics.Props(claim.Workspace.ID, claim.ProjectID))
	return nil
}

// CreateInvite creates a workspace invitation.
func (s *AuthService) CreateInvite(ctx context.Context, workspaceID, createdBy string, role platauth.Role, email string, maxUses int, ttl time.Duration) (*platauth.Invite, error) {
	if workspaceID == "" {
		return nil, errors.New("workspace ID is required")
	}
	if createdBy == "" {
		return nil, errors.New("creator ID is required")
	}
	codeBytes := make([]byte, 16)
	if _, err := rand.Read(codeBytes); err != nil {
		return nil, fmt.Errorf("generate invite code: %w", err)
	}

	inv := &platauth.Invite{
		WorkspaceID: workspaceID,
		Code:        hex.EncodeToString(codeBytes),
		Email:       email,
		Role:        role,
		MaxUses:     maxUses,
		CreatedBy:   createdBy,
		ExpiresAt:   time.Now().Add(ttl),
	}
	if err := s.store.CreateInvite(ctx, inv); err != nil {
		return nil, err
	}

	props := analytics.Props(workspaceID, "")
	props["role"] = string(role)
	track(ctx, s.tracker, createdBy, analytics.EventMemberInvited, props)

	return inv, nil
}

// APITokenSpec describes a token to mint. It is a struct rather than a
// parameter list because UserID, WorkspaceID, Name, ToolName and ScopesJSON
// are five adjacent strings, and adjacent strings get transposed.
type APITokenSpec struct {
	// UserID is the person the token belongs to and whose membership decides
	// what it may do: the issuer of a tool token. Required.
	UserID      string
	WorkspaceID string
	Name        string
	// ToolName, when set, makes this a tool token: the server records work done
	// under it as the tool's, issued by UserID. Empty leaves the token a
	// personal one.
	ToolName string
	// ScopesJSON is a JSON array of scope strings (`["*"]`,
	// `["translate:fr,de"]`). Empty defaults to full access at the store.
	ScopesJSON string
	ExpiresAt  *time.Time
}

// CreateAPIToken generates a new API token from a spec. Returns the APIToken
// (with ID populated) and the plaintext token (shown once).
func (s *AuthService) CreateAPIToken(ctx context.Context, spec APITokenSpec) (*platauth.APIToken, string, error) {
	if spec.UserID == "" {
		return nil, "", errors.New("user ID is required")
	}
	if spec.WorkspaceID == "" {
		return nil, "", errors.New("workspace ID is required")
	}
	if spec.Name == "" {
		return nil, "", errors.New("token name is required")
	}
	if err := platauth.ValidateToolName(spec.ToolName); err != nil {
		return nil, "", err
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, "", fmt.Errorf("generate api token: %w", err)
	}
	plaintext := "bwt_" + hex.EncodeToString(tokenBytes)

	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	token := &platauth.APIToken{
		UserID:      spec.UserID,
		WorkspaceID: spec.WorkspaceID,
		Name:        spec.Name,
		ToolName:    spec.ToolName,
		TokenPrefix: plaintext[:8], // "bwt_" + first 4 hex chars
		Scopes:      spec.ScopesJSON,
		ExpiresAt:   spec.ExpiresAt,
	}

	if err := s.store.CreateAPIToken(ctx, token, tokenHash); err != nil {
		return nil, "", err
	}
	if token.IsTool() {
		token.IssuedBy = token.UserID
	}

	return token, plaintext, nil
}

// ValidateAPIToken validates a plaintext API token and returns the associated token record.
func (s *AuthService) ValidateAPIToken(ctx context.Context, plaintext string) (*platauth.APIToken, error) {
	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	token, err := s.store.GetAPITokenByHash(ctx, tokenHash)
	if err != nil {
		return nil, errors.New("invalid api token")
	}

	if token.ExpiresAt != nil && time.Now().After(*token.ExpiresAt) {
		return nil, errors.New("api token expired")
	}

	// Fire-and-forget last-used update: detached from the request's
	// cancellation (the write should complete even if the caller disconnects)
	// but keeps the request's trace/values.
	//
	// Nothing above this goroutine can recover for it, so it recovers for
	// itself: a panicking store would otherwise take the process down over a
	// bookkeeping write whose failure does not affect the validated token.
	lastUsedCtx := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("recovered panic in API token last-used update", "panic", r)
			}
		}()
		if err := s.store.UpdateAPITokenLastUsed(lastUsedCtx, token.ID); err != nil {
			slog.Debug("update API token last-used", "token_id", token.ID, "error", err)
		}
	}()

	return token, nil
}

// AcceptInvite adds a user to the workspace if the invite is valid.
//
// An invite carries a role, up to owner, that the accepting user receives.
// Whether Email is set decides between two shapes:
//
//   - An address-bound invite (Email set) is for one person. The accepting
//     user's account email must match it, so a forwarded or previewed link
//     admits nobody else.
//   - A link invite (Email empty) is a shared join URL. Its only gates are
//     expiry and MaxUses.
//
// Only admins and owners create invites (HandleCreateInvite).
//
// The returned AcceptedInvite names the invitation and the workspace joined,
// so the caller can confirm the join without a second request.
func (s *AuthService) AcceptInvite(ctx context.Context, code, userID string) (*AcceptedInvite, error) {
	inv, err := s.store.GetInviteByCode(ctx, code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refusal.New("invalid invite code")
	}
	if err != nil {
		return nil, fmt.Errorf("read the invite: %w", err)
	}

	if time.Now().After(inv.ExpiresAt) {
		return nil, refusal.New("invite expired")
	}

	if inv.MaxUses > 0 && inv.UseCount >= inv.MaxUses {
		return nil, refusal.New("invite has been fully used")
	}

	// Address-bound invite: the redeeming identity must be the invited one.
	if invEmail := strings.TrimSpace(inv.Email); invEmail != "" {
		u, err := s.store.GetUser(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("read the invited user: %w", err)
		}
		if !strings.EqualFold(strings.TrimSpace(u.Email), invEmail) {
			// Deliberately does not echo the invited address: the caller has
			// only proved they hold the code, which is not grounds to learn who
			// it was sent to.
			return nil, refusal.New("invite is for a different account")
		}
	}

	// If the user is already a member, treat as success (idempotent). The role
	// reported is the one they actually hold, which an earlier join or a later
	// change may have moved away from the invite's.
	existing, err := s.store.GetMembership(ctx, inv.WorkspaceID, userID)
	if err == nil {
		return s.acceptedInvite(ctx, inv, existing.Role)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the membership: %w", err)
	}

	if s.admit != nil {
		joined, err := s.admit(ctx, inv.WorkspaceID)
		if err != nil {
			return nil, &NotAdmittedError{WorkspaceID: inv.WorkspaceID, Err: err}
		}
		defer joined()
	}

	if err := s.store.AddMember(ctx, inv.WorkspaceID, userID, inv.Role); err != nil {
		return nil, fmt.Errorf("add member: %w", err)
	}

	if err := s.store.IncrementInviteUseCount(ctx, inv.ID); err != nil {
		return nil, fmt.Errorf("increment use count: %w", err)
	}

	props := analytics.Props(inv.WorkspaceID, "")
	props["role"] = string(inv.Role)
	track(ctx, s.tracker, userID, analytics.EventMemberJoined, props)

	return s.acceptedInvite(ctx, inv, inv.Role)
}

// acceptedInvite names the workspace behind a completed join. The membership
// is already written when this runs, so a workspace read that fails leaves the
// join standing and reports the ids it does have.
func (s *AuthService) acceptedInvite(
	ctx context.Context,
	inv *platauth.Invite,
	role platauth.Role,
) (*AcceptedInvite, error) {
	accepted := &AcceptedInvite{InviteID: inv.ID, WorkspaceID: inv.WorkspaceID, Role: role}
	if ws, err := s.store.GetWorkspace(ctx, inv.WorkspaceID); err == nil && ws != nil {
		accepted.WorkspaceSlug = ws.Slug
		accepted.WorkspaceName = ws.Name
	}
	return accepted, nil
}
