package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestAuthStore(t *testing.T) *auth.PostgresAuthStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	s, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	return s
}

// TestAcceptInviteEmailBinding pins the rule that decides what a held invite
// code is worth: an invite carrying an address admits only that address, while
// an invite with no address stays the deliberate bearer-style link invite.
func TestAcceptInviteEmailBinding(t *testing.T) {
	tests := []struct {
		name string
		// inviteEmail is the address stamped on the invite ("" = link invite).
		inviteEmail string
		// accepterEmail is the account email of the user redeeming the code.
		accepterEmail string
		wantJoined    bool
	}{
		{
			name:          "bound invite admits the invited address",
			inviteEmail:   "invited@example.com",
			accepterEmail: "invited@example.com",
			wantJoined:    true,
		},
		{
			name:          "bound invite admits the invited address case-insensitively",
			inviteEmail:   "Invited@Example.com",
			accepterEmail: "invited@example.com",
			wantJoined:    true,
		},
		{
			name:          "bound invite refuses a different address",
			inviteEmail:   "invited@example.com",
			accepterEmail: "someone-else@example.com",
			wantJoined:    false,
		},
		{
			name:          "bound invite refuses a lookalike address",
			inviteEmail:   "invited@example.com",
			accepterEmail: "invited@example.com.attacker.test",
			wantJoined:    false,
		},
		{
			name:          "link invite admits any authenticated user",
			inviteEmail:   "",
			accepterEmail: "anyone@example.com",
			wantJoined:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newTestAuthStore(t)
			svc := NewAuthService(store, "test-secret")
			ctx := t.Context()

			owner, err := svc.GetOrCreateUser(ctx, SignIn{Email: "owner@example.com", Name: "Owner", Issuer: "https://id.test", Subject: "sub-owner", Locale: "en"})
			require.NoError(t, err)

			ws := &platauth.Workspace{Name: "Acme", Slug: "acme"}
			require.NoError(t, store.CreateWorkspace(ctx, ws))
			require.NoError(t, store.AddMember(ctx, ws.ID, owner.ID, platauth.RoleOwner))

			accepter, err := svc.GetOrCreateUser(ctx, SignIn{Email: tt.accepterEmail, Name: "Accepter", Issuer: "https://id.test", Subject: "sub-accepter", Locale: "en"})
			require.NoError(t, err)

			// The escalation that matters: the invite hands out ownership.
			inv, err := svc.CreateInvite(ctx, ws.ID, owner.ID, platauth.RoleOwner, tt.inviteEmail, 1, time.Hour)
			require.NoError(t, err)

			accepted, err := svc.AcceptInvite(ctx, inv.Code, accepter.ID)

			membership, memErr := store.GetMembership(ctx, ws.ID, accepter.ID)
			if tt.wantJoined {
				require.NoError(t, err)
				require.NoError(t, memErr, "accepter should have joined the workspace")
				assert.Equal(t, platauth.RoleOwner, membership.Role)
				// The acceptance names what was joined: the client confirms the
				// join and switches workspace from this alone.
				require.NotNil(t, accepted)
				assert.Equal(t, inv.ID, accepted.InviteID)
				assert.Equal(t, ws.ID, accepted.WorkspaceID)
				assert.Equal(t, "acme", accepted.WorkspaceSlug)
				assert.Equal(t, "Acme", accepted.WorkspaceName)
				assert.Equal(t, platauth.RoleOwner, accepted.Role)
				return
			}

			require.Error(t, err)
			require.Error(t, memErr, "accepter must not have joined the workspace")
			// The refusal keeps the invited address private: the caller has
			// only proved they hold the code.
			assert.NotContains(t, err.Error(), tt.inviteEmail)

			// A refused acceptance must not burn a use, or a bound invite could
			// be exhausted by anyone holding the link.
			after, err := store.GetInviteByCode(ctx, inv.Code)
			require.NoError(t, err)
			assert.Zero(t, after.UseCount)
		})
	}
}

// TestAcceptInviteReportsTheRoleActuallyHeld covers the idempotent path when
// the member's role has moved on from the invite's: the confirmation must say
// what they are, not what the invite once offered.
func TestAcceptInviteReportsTheRoleActuallyHeld(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	ctx := t.Context()

	owner, err := svc.GetOrCreateUser(ctx, SignIn{Email: "owner@example.com", Name: "Owner", Issuer: "https://id.test", Subject: "sub-owner", Locale: "en"})
	require.NoError(t, err)

	ws := &platauth.Workspace{Name: "Acme", Slug: "acme"}
	require.NoError(t, store.CreateWorkspace(ctx, ws))
	require.NoError(t, store.AddMember(ctx, ws.ID, owner.ID, platauth.RoleOwner))

	invited, err := svc.GetOrCreateUser(ctx, SignIn{Email: "invited@example.com", Name: "Invited", Issuer: "https://id.test", Subject: "sub-invited", Locale: "en"})
	require.NoError(t, err)
	require.NoError(t, store.AddMember(ctx, ws.ID, invited.ID, platauth.RoleAdmin))

	inv, err := svc.CreateInvite(ctx, ws.ID, owner.ID, platauth.RoleMember, "invited@example.com", 1, time.Hour)
	require.NoError(t, err)

	accepted, err := svc.AcceptInvite(ctx, inv.Code, invited.ID)
	require.NoError(t, err)
	assert.Equal(t, platauth.RoleAdmin, accepted.Role)
}

// TestAcceptInviteIsIdempotentForTheInvitedUser guards the pre-existing
// "already a member" shortcut against the new identity gate: the invited user
// redeeming twice still succeeds without a second membership write.
func TestAcceptInviteIsIdempotentForTheInvitedUser(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	ctx := t.Context()

	owner, err := svc.GetOrCreateUser(ctx, SignIn{Email: "owner@example.com", Name: "Owner", Issuer: "https://id.test", Subject: "sub-owner", Locale: "en"})
	require.NoError(t, err)

	ws := &platauth.Workspace{Name: "Acme", Slug: "acme"}
	require.NoError(t, store.CreateWorkspace(ctx, ws))
	require.NoError(t, store.AddMember(ctx, ws.ID, owner.ID, platauth.RoleOwner))

	invited, err := svc.GetOrCreateUser(ctx, SignIn{Email: "invited@example.com", Name: "Invited", Issuer: "https://id.test", Subject: "sub-invited", Locale: "en"})
	require.NoError(t, err)

	inv, err := svc.CreateInvite(ctx, ws.ID, owner.ID, platauth.RoleMember, "invited@example.com", 2, time.Hour)
	require.NoError(t, err)

	first, err := svc.AcceptInvite(ctx, inv.Code, invited.ID)
	require.NoError(t, err)
	second, err := svc.AcceptInvite(ctx, inv.Code, invited.ID)
	require.NoError(t, err)

	// The repeat still describes the workspace, so a re-opened invite link
	// confirms the membership rather than reporting an empty one.
	require.NotNil(t, second)
	assert.Equal(t, first.WorkspaceID, second.WorkspaceID)
	assert.Equal(t, "Acme", second.WorkspaceName)
	assert.Equal(t, platauth.RoleMember, second.Role)

	after, err := store.GetInviteByCode(ctx, inv.Code)
	require.NoError(t, err)
	assert.Equal(t, 1, after.UseCount, "the second acceptance is a no-op, not a second use")
}

// TestAcceptInviteRejectsUnknownUser covers the case where the caller's user
// record cannot be loaded: a bound invite must fail closed rather than fall
// through to the bearer path.
func TestAcceptInviteRejectsUnknownUser(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	ctx := t.Context()

	owner, err := svc.GetOrCreateUser(ctx, SignIn{Email: "owner@example.com", Name: "Owner", Issuer: "https://id.test", Subject: "sub-owner", Locale: "en"})
	require.NoError(t, err)

	ws := &platauth.Workspace{Name: "Acme", Slug: "acme"}
	require.NoError(t, store.CreateWorkspace(ctx, ws))

	inv, err := svc.CreateInvite(ctx, ws.ID, owner.ID, platauth.RoleOwner, "invited@example.com", 1, time.Hour)
	require.NoError(t, err)

	_, err = svc.AcceptInvite(ctx, inv.Code, "no-such-user")
	require.Error(t, err)
}

// TestCompleteOnboardingReportsTheFirstTime pins the signal a once-per-account
// side effect hangs off: true exactly when this call turned an account into a
// workspace. A repeat, or an account that already had one, is false, and the
// marker is stamped either way.
func TestCompleteOnboardingReportsTheFirstTime(t *testing.T) {
	t.Run("first onboarding wins", func(t *testing.T) {
		store := newTestAuthStore(t)
		svc := NewAuthService(store, "test-secret")
		ctx := t.Context()

		u, err := svc.GetOrCreateUser(ctx, SignIn{Email: "dana@example.com", Name: "Dana", Issuer: "https://id.test", Subject: "sub-dana", Locale: "en"})
		require.NoError(t, err)

		done, err := svc.CompleteOnboarding(ctx, u.ID, "dana", "Dana")
		require.NoError(t, err)
		assert.True(t, done.First, "the call that provisioned the workspace is the first")
		assert.True(t, done.Created)
		assert.Equal(t, platauth.WorkspaceTypePersonal, done.Workspace.Type)

		again, err := svc.CompleteOnboarding(ctx, u.ID, "dana", "Dana")
		require.NoError(t, err)
		assert.False(t, again.First, "onboarding is idempotent, and so is what hangs off it")
		assert.False(t, again.Created)
		assert.Equal(t, done.Workspace.ID, again.Workspace.ID)
	})

	t.Run("an account that predates the marker is not first", func(t *testing.T) {
		store := newTestAuthStore(t)
		svc := NewAuthService(store, "test-secret")
		ctx := t.Context()

		u, err := svc.GetOrCreateUser(ctx, SignIn{Email: "otto@example.com", Name: "Otto", Issuer: "https://id.test", Subject: "sub-otto", Locale: "en"})
		require.NoError(t, err)
		// A personal workspace written straight to the store, as the accounts
		// created before onboarding existed have: onboarded_at still NULL.
		ws := &platauth.Workspace{Name: "Otto", Slug: "otto", Type: platauth.WorkspaceTypePersonal}
		require.NoError(t, store.CreateWorkspace(ctx, ws))
		require.NoError(t, store.AddMember(ctx, ws.ID, u.ID, platauth.RoleOwner))
		require.Nil(t, u.OnboardedAt)

		got, err := svc.CompleteOnboarding(ctx, u.ID, "otto-2", "Otto")
		require.NoError(t, err)
		assert.False(t, got.First, "the workspace was already there; the account is not new")
		assert.False(t, got.Created)
		assert.Equal(t, ws.ID, got.Workspace.ID)

		after, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		assert.NotNil(t, after.OnboardedAt, "the marker is stamped regardless, so /welcome stops asking")
	})
}

// panickingTokenStore validates a token fine and then panics on the
// fire-and-forget bookkeeping write that follows it. Only the two methods
// ValidateAPIToken reaches are implemented; the embedded nil interface turns
// any other call into a visible failure rather than a silent one.
type panickingTokenStore struct {
	auth.AuthStore
	token  *platauth.APIToken
	called chan struct{}
}

func (s *panickingTokenStore) GetAPITokenByHash(context.Context, string) (*platauth.APIToken, error) {
	return s.token, nil
}

func (s *panickingTokenStore) UpdateAPITokenLastUsed(context.Context, string) error {
	close(s.called)
	panic("api token store is unreachable")
}

// The last-used write runs on a goroutine nothing above it can recover for, so
// a panicking store would take the whole server down over bookkeeping that has
// no bearing on the token it just validated.
func TestValidateAPITokenSurvivesPanickingLastUsedWrite(t *testing.T) {
	called := make(chan struct{})
	svc := &AuthService{store: &panickingTokenStore{
		token:  &platauth.APIToken{ID: "tok-1"},
		called: called,
	}}

	got, err := svc.ValidateAPIToken(t.Context(), "some-plaintext-token")
	require.NoError(t, err)
	assert.Equal(t, "tok-1", got.ID)

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("last-used update never ran")
	}

	// Let the deferred recover run. Without it the process is already gone and
	// this test never reports a result at all.
	time.Sleep(100 * time.Millisecond)
}

// TestPersonalWorkspaceOfACoOwner covers a person whom the owner of another
// personal workspace made an owner beside them. That workspace is theirs to
// govern, and their own stays the one they made, whatever the names are.
func TestPersonalWorkspaceOfACoOwner(t *testing.T) {
	ctx := t.Context()
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "secret")
	kari, err := svc.GetOrCreateUser(ctx, SignIn{Email: "kari@example.com", Name: "Kari", Issuer: "https://id.test", Subject: "sub-kari", Locale: "en"})
	require.NoError(t, err)
	ola, err := svc.GetOrCreateUser(ctx, SignIn{Email: "ola@example.com", Name: "Ola", Issuer: "https://id.test", Subject: "sub-ola", Locale: "en"})
	require.NoError(t, err)
	first, err := svc.CompleteOnboarding(ctx, kari.ID, "kari", "A first name")
	require.NoError(t, err)
	own, err := svc.CompleteOnboarding(ctx, ola.ID, "ola", "Ola")
	require.NoError(t, err)
	require.NoError(t, store.AddMember(ctx, first.Workspace.ID, ola.ID, platauth.RoleOwner))

	again, err := svc.CompleteOnboarding(ctx, ola.ID, "ola", "Ola")
	require.NoError(t, err)
	assert.Equal(t, own.Workspace.Slug, again.Workspace.Slug)
}

// TestPersonalWorkspaceOfACoOwnerWithNoneOfTheirOwn covers a person whose only
// personal workspace is one that somebody else made. They are offered their own,
// and a project they claim waits for it. When the person who made the workspace
// has left it, it is the remaining owner's.
func TestPersonalWorkspaceOfACoOwnerWithNoneOfTheirOwn(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	store, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	svc := NewAuthService(store, "secret")
	person := func(id string) string {
		u, err := svc.GetOrCreateUser(ctx, SignIn{Email: id + "@example.com", Name: id, Issuer: "https://id.test", Subject: "sub-" + id, Locale: "en"})
		require.NoError(t, err)
		return u.ID
	}
	kari, ola, per := person("kari"), person("ola"), person("per")
	made, err := svc.CompleteOnboarding(ctx, kari, "kari", "Kari")
	require.NoError(t, err)
	karis := made.Workspace
	// People invite others some time after they made a workspace. Ola's own
	// workspace is told from Kari's by that time.
	_, err = db.ExecContext(ctx, `UPDATE workspaces SET created_at = created_at - interval '1 hour' WHERE id = $1`, karis.ID)
	require.NoError(t, err)
	require.NoError(t, store.AddMember(ctx, karis.ID, ola, platauth.RoleOwner))
	require.NoError(t, store.AddMember(ctx, karis.ID, per, platauth.RoleOwner))
	hash := sha256.Sum256([]byte("claim"))
	require.NoError(t, store.CreateUnclaimedProject(ctx, "p", hex.EncodeToString(hash[:]), "P", "en", "nb", time.Now().Add(time.Hour)))

	needs, err := svc.NeedsOnboarding(ctx, ola)
	require.NoError(t, err)
	assert.True(t, needs)
	_, err = svc.ReadClaim(ctx, ola, "claim")
	require.ErrorIs(t, err, ErrNoPersonalWorkspace)

	made, err = svc.CompleteOnboarding(ctx, ola, "ola", "Ola")
	require.NoError(t, err)
	assert.True(t, made.First)
	olas := made.Workspace
	assert.Equal(t, "ola", olas.Slug)
	claim, err := svc.ReadClaim(ctx, ola, "claim")
	require.NoError(t, err)
	assert.Equal(t, olas.ID, claim.Workspace.ID)

	require.NoError(t, store.RemoveMember(ctx, karis.ID, kari, platauth.WorkspaceRoles))
	claim, err = svc.ReadClaim(ctx, ola, "claim")
	require.NoError(t, err)
	assert.Equal(t, olas.ID, claim.Workspace.ID, "their own stays the one they made")
	_, err = svc.ReadClaim(ctx, per, "claim")
	require.ErrorIs(t, err, ErrNoPersonalWorkspace, "Ola owned it before Per")

	require.NoError(t, store.RemoveMember(ctx, karis.ID, ola, platauth.WorkspaceRoles))
	needs, err = svc.NeedsOnboarding(ctx, per)
	require.NoError(t, err)
	assert.False(t, needs)
	again, err := svc.CompleteOnboarding(ctx, per, "per", "Per")
	require.NoError(t, err)
	assert.False(t, again.First)
	assert.False(t, again.Created)
	assert.Equal(t, karis.ID, again.Workspace.ID)
	claim, err = svc.ReadClaim(ctx, per, "claim")
	require.NoError(t, err)
	assert.Equal(t, karis.ID, claim.Workspace.ID)
}

// A new workspace cannot have a word that an address of Bowrain has in its
// place, a slug in use, or one a renamed workspace had. Nothing is created, and
// the person learns why.
func TestCreateWorkspaceWithOwnerRefusesASlugItCannotServe(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	ctx := t.Context()
	u, err := svc.GetOrCreateUser(ctx, SignIn{Email: "dana@example.com", Name: "Dana", Issuer: "https://id.test", Subject: "sub-dana", Locale: "en"})
	require.NoError(t, err)
	acme := &platauth.Workspace{Name: "Acme", Slug: "acme"}
	require.NoError(t, svc.CreateWorkspaceWithOwner(ctx, acme, u.ID))
	require.NoError(t, store.ReserveSlug(ctx, acme.ID, "acme-old", time.Now().Add(time.Hour)))
	require.NoError(t, store.CreateWorkspace(ctx, &platauth.Workspace{ID: "k3v9x2mq", Name: "Globex", Slug: "globex"}))

	for slug, want := range map[string]string{
		"settings":  "reserved",
		"auth":      "reserved",
		"k3v9x2mq":  "not available",
		"Two Words": "lowercase",
		"acme":      "not available",
		"acme-old":  "not available",
	} {
		t.Run(slug, func(t *testing.T) {
			err := svc.CreateWorkspaceWithOwner(ctx, &platauth.Workspace{Name: "New", Slug: slug}, u.ID)
			r, ok := refusal.Of(err)
			require.True(t, ok, "a refusal, not %v", err)
			assert.Contains(t, r.Error(), want)
		})
	}
	own, err := store.ListWorkspaces(ctx, u.ID)
	require.NoError(t, err)
	assert.Len(t, own, 1, "a refused workspace is not created")
}

// A suggested address is one the person can have.
func TestSlugSuggestionIsNeverReserved(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	require.NoError(t, store.CreateWorkspace(t.Context(), &platauth.Workspace{ID: "k3v9x2mq", Name: "Globex", Slug: "globex"}))
	for base, want := range map[string]string{"settings": "settings-2", "info": "info-2", "dana": "dana", "k3v9x2mq": "k3v9x2mq-2"} {
		got, err := svc.FindAvailableSlug(t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestIsSlugAvailableSaysWhyNot(t *testing.T) {
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	ctx := t.Context()
	acme := &platauth.Workspace{ID: "k3v9x2mq", Name: "Acme", Slug: "acme"}
	require.NoError(t, store.CreateWorkspace(ctx, acme))
	require.NoError(t, store.ReserveSlug(ctx, acme.ID, "acme-old", time.Now().Add(time.Hour)))

	for slug, want := range map[string]string{
		"free": "", "k3v9x2mq": "taken", "Two Words": "invalid", "welcome": "not_allowed", "acme": "taken", "acme-old": "reserved",
	} {
		ok, reason, err := svc.IsSlugAvailable(ctx, slug)
		require.NoError(t, err)
		assert.Equal(t, want == "", ok, slug)
		assert.Equal(t, want, reason, slug)
	}
}

var errNoAnswer = errors.New("no connection")

// noAnswer is a store that cannot look for an account by its address or by its sign-in.
type noAnswer struct {
	auth.AuthStore
	byEmail, bySignIn bool
}

func (n noAnswer) GetUserByEmail(ctx context.Context, email string) (*platauth.User, error) {
	if n.byEmail {
		return nil, errNoAnswer
	}
	return n.AuthStore.GetUserByEmail(ctx, email)
}

func (n noAnswer) GetUserBySignIn(ctx context.Context, issuer, subject string) (*platauth.User, error) {
	if n.bySignIn {
		return nil, errNoAnswer
	}
	return n.AuthStore.GetUserBySignIn(ctx, issuer, subject)
}

// An account is found by its address first, and by the sign-in it had last second.
func TestGetOrCreateUser(t *testing.T) {
	const issuer, elsewhere = "https://id.test", "https://other.test"
	store := newTestAuthStore(t)
	svc := NewAuthService(store, "test-secret")
	var told []string
	svc.OnEmailChange(func(_ context.Context, u *platauth.User, former string) { told = append(told, former+" "+u.Email) })
	ctx := t.Context()
	signIn := func(t *testing.T, email, issuer, subject string) *platauth.User {
		t.Helper()
		u, err := svc.GetOrCreateUser(ctx, SignIn{Email: email, Issuer: issuer, Subject: subject})
		require.NoError(t, err)
		stored, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		assert.Equal(t, email, stored.Email)
		assert.Equal(t, issuer, stored.OIDCIssuer)
		assert.Equal(t, subject, stored.OIDCSub)
		return stored
	}
	ada := signIn(t, "ada@fernwell.test", issuer, "sub-ada")

	t.Run("a changed address stays with its account", func(t *testing.T) {
		assert.Equal(t, ada.ID, signIn(t, "ada@new.test", issuer, "sub-ada").ID)
	})
	t.Run("the same id at another provider is another person", func(t *testing.T) {
		assert.NotEqual(t, ada.ID, signIn(t, "nils@fernwell.test", elsewhere, "sub-ada").ID)
	})
	t.Run("the address counts before the sign-in", func(t *testing.T) {
		mia := signIn(t, "mia@fernwell.test", issuer, "sub-mia")
		// Ada's sign-in now has the address of Mia's account.
		assert.Equal(t, mia.ID, signIn(t, "mia@fernwell.test", issuer, "sub-ada").ID)
		after, err := store.GetUser(ctx, ada.ID)
		require.NoError(t, err)
		assert.Equal(t, "ada@new.test", after.Email)
	})
	t.Run("a new sign-in for an address is stored", func(t *testing.T) {
		otto := signIn(t, "otto@fernwell.test", elsewhere, "old-otto")
		assert.Equal(t, otto.ID, signIn(t, "otto@fernwell.test", issuer, "sub-otto").ID)
	})
	t.Run("an account from before the provider was stored", func(t *testing.T) {
		require.NoError(t, store.CreateUser(ctx, &platauth.User{ID: "vera", Email: "vera@fernwell.test", OIDCSub: "sub-vera"}))
		assert.NotEqual(t, "vera", signIn(t, "vera@new.test", issuer, "sub-vera").ID)
		assert.Equal(t, "vera", signIn(t, "vera@fernwell.test", issuer, "sub-vera").ID)
	})
	t.Run("a store that fails makes no second account", func(t *testing.T) {
		for _, fails := range []noAnswer{{store, true, false}, {store, false, true}} {
			_, err := NewAuthService(fails, "test-secret").GetOrCreateUser(ctx,
				SignIn{Email: "ada@third.test", Issuer: issuer, Subject: "sub-ada"})
			require.ErrorIs(t, err, errNoAnswer)
			_, err = store.GetUserByEmail(ctx, "ada@third.test")
			require.ErrorIs(t, err, sql.ErrNoRows)
		}
	})
	t.Run("a sign-in without an id finds nobody by it", func(t *testing.T) {
		_, err := store.GetUserBySignIn(ctx, issuer, "")
		require.ErrorIs(t, err, sql.ErrNoRows)
	})
	assert.Equal(t, []string{"ada@fernwell.test ada@new.test"}, told, "one sign-in here changes the address of an account")
}

// AccountOf finds the account that GetOrCreateUser returns, and changes nothing.
func TestAccountOf(t *testing.T) {
	const issuer, elsewhere = "https://id.test", "https://other.test"
	store := newTestAuthStore(t)
	svc, ctx := NewAuthService(store, "test-secret"), t.Context()
	for _, u := range []*platauth.User{
		{ID: "ada", Email: "ada@fernwell.test", OIDCIssuer: issuer, OIDCSub: "sub-ada"},
		{ID: "vera", Email: "vera@fernwell.test", OIDCSub: "sub-vera"}, // from before the provider was stored
		{ID: "otto", Email: "otto@fernwell.test"},                      // from before the id was stored
		{ID: "mia", Email: "Mia@Fernwell.test", OIDCIssuer: issuer, OIDCSub: "sub-mia"},
		{ID: "nils", Email: "nils@fernwell.test", OIDCIssuer: issuer, OIDCSub: "sub-nils"},
		{ID: "nils-2", Email: "Nils@fernwell.test", OIDCIssuer: issuer, OIDCSub: "sub-nils-2"},
	} {
		require.NoError(t, store.CreateUser(ctx, u))
	}
	for _, tt := range []struct {
		name, email, issuer, subject string
		account                      string
		linked                       bool
	}{
		{"the sign-in it had last", "ada@fernwell.test", issuer, "sub-ada", "ada", true},
		{"another id for the address", "ada@fernwell.test", issuer, "sub-eve", "ada", false},
		{"the same id at another provider", "ada@fernwell.test", elsewhere, "sub-ada", "ada", false},
		{"no id", "otto@fernwell.test", issuer, "", "otto", false},
		{"an account without a provider", "vera@fernwell.test", issuer, "sub-vera", "vera", true},
		{"a changed address", "ada@new.test", issuer, "sub-ada", "ada", true},
		{"other capitals", "mia@fernwell.test", issuer, "sub-mia", "mia", true},
		{"the address as it is written, of two", "Nils@fernwell.test", issuer, "sub-nils-2", "nils-2", true},
		{"neither of two", "NILS@fernwell.test", issuer, "sub-new", "", false},
		{"nobody", "eve@fernwell.test", issuer, "sub-eve", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			u, linked, err := svc.AccountOf(ctx, SignIn{Email: tt.email, Issuer: tt.issuer, Subject: tt.subject})
			require.NoError(t, err)
			assert.Equal(t, tt.linked, linked)
			if tt.account == "" {
				assert.Nil(t, u)
				return
			}
			require.NotNil(t, u)
			assert.Equal(t, tt.account, u.ID)
		})
	}
	ada, err := store.GetUser(ctx, "ada")
	require.NoError(t, err)
	assert.Equal(t, "ada@fernwell.test", ada.Email)

	for _, fails := range []noAnswer{{store, true, false}, {store, false, true}} {
		_, _, err := NewAuthService(fails, "test-secret").AccountOf(ctx, SignIn{Email: "ada@third.test", Issuer: issuer, Subject: "sub-ada"})
		require.ErrorIs(t, err, errNoAnswer, "an unknown account is not a new one")
	}
}
