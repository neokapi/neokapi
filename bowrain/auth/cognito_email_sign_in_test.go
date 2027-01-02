package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/cognitotest"
)

const ada = "ada@example.com"

func newCognitoSignIn(t *testing.T) (*cognitotest.Pool, *CognitoEmailSignIn) {
	t.Helper()
	pool := cognitotest.New(t)
	pool.ClosedEnvironment(t.Setenv)
	client, err := NewCognitoEmailSignIn(t.Context(), CognitoPool{ID: "p", Region: "eu-north-1"}, cognitotest.ClientID, cognitotest.ClientSecret)
	require.NoError(t, err)
	return pool, client
}

func lastCode(t *testing.T, pool *cognitotest.Pool, to string) string {
	t.Helper()
	mails := pool.Mails(to)
	require.NotEmpty(t, mails)
	return mails[len(mails)-1].Code
}

func TestCognitoEmailSignIn(t *testing.T) {
	tests := map[string]struct {
		prepare  func(*cognitotest.Pool)
		confirms bool
		// codes is how many codes the person enters.
		codes int
	}{
		"an address without an account": {func(*cognitotest.Pool) {}, true, 1},
		"an address without an account, and no session after the confirmation": {
			func(p *cognitotest.Pool) { p.NoSessionAfterConfirmation = true }, true, 2,
		},
		"a confirmed account": {
			func(p *cognitotest.Pool) { p.Add(cognitotest.User{Email: ada, Confirmed: true, Password: "pw"}) }, false, 1,
		},
		"an account that was never confirmed, which can get a code": {
			func(p *cognitotest.Pool) { p.Add(cognitotest.User{Email: ada}) }, false, 1,
		},
		"an account that was never confirmed, which has to be": {
			func(p *cognitotest.Pool) { p.Add(cognitotest.User{Email: ada}); p.UnconfirmedCannotSignIn = true }, true, 1,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			pool, client := newCognitoSignIn(t)
			tt.prepare(pool)

			sent, err := client.SendCode(t.Context(), ada)
			require.NoError(t, err)
			assert.Equal(t, tt.confirms, sent.Confirms)
			require.Len(t, pool.Mails(ada), 1)

			_, err = client.CheckCode(t.Context(), ada, sent, "x")
			require.ErrorIs(t, err, ErrSignInRefused)

			var tokens *ProviderTokens
			for entered := 1; tokens == nil; entered++ {
				require.LessOrEqual(t, entered, tt.codes)
				result, err := client.CheckCode(t.Context(), ada, sent, lastCode(t, pool, ada))
				require.NoError(t, err)
				tokens, sent = result.Tokens, result.Next
			}
			assert.Len(t, pool.Mails(ada), tt.codes)
			assert.NotEmpty(t, tokens.ID)
			assert.NotEmpty(t, tokens.Access)
			assert.WithinDuration(t, time.Now().Add(time.Hour), tokens.AccessEnds, time.Minute)
			assert.True(t, pool.User(ada).Confirmed)
		})
	}
}

// A disabled account gets the answer of any other address, and no code works.
func TestCognitoEmailSignInOfADisabledAccount(t *testing.T) {
	pool, client := newCognitoSignIn(t)
	pool.Add(cognitotest.User{Email: ada, Confirmed: true, Disabled: true})
	sent, err := client.SendCode(t.Context(), ada)
	require.NoError(t, err)
	assert.Empty(t, pool.Mails(ada))
	_, err = client.CheckCode(t.Context(), ada, sent, "123456")
	assert.ErrorIs(t, err, ErrSignInRefused)
}

func TestCognitoPasskeySignIn(t *testing.T) {
	pool, client := newCognitoSignIn(t)
	device, other := cognitotest.NewAuthenticator(), cognitotest.NewAuthenticator()
	pool.Add(cognitotest.User{Email: ada, Confirmed: true, Passkeys: []cognitotest.Passkey{device.Passkey()}})
	pool.Add(cognitotest.User{Email: "no-passkey@example.com", Confirmed: true})

	for _, email := range []string{"no-passkey@example.com", "nobody@example.com"} {
		challenge, err := client.StartPasskey(t.Context(), email)
		require.NoError(t, err, email)
		assert.Nil(t, challenge, email)
		assert.Empty(t, pool.Mails(email), "a passkey sign-in mails nothing")
	}

	challenge, err := client.StartPasskey(t.Context(), ada)
	require.NoError(t, err)
	assert.Equal(t, cognitotest.RPID, challenge.RPID)
	_, err = client.CheckPasskey(t.Context(), ada, challenge.Session, other.Answer(challenge.Challenge, challenge.RPID))
	require.ErrorIs(t, err, ErrSignInRefused)
	_, err = client.CheckPasskey(t.Context(), ada, challenge.Session, []byte("not json"))
	require.ErrorIs(t, err, ErrSignInRefused)
	tokens, err := client.CheckPasskey(t.Context(), ada, challenge.Session, device.Answer(challenge.Challenge, challenge.RPID))
	require.NoError(t, err)
	assert.NotEmpty(t, tokens.Access)
}

func TestCognitoReplaceAccount(t *testing.T) {
	pool, client := newCognitoSignIn(t)
	before := pool.Add(cognitotest.User{Email: ada, Password: "a stranger's"})
	sent, err := client.SendCode(t.Context(), ada)
	require.NoError(t, err)
	result, err := client.CheckCode(t.Context(), ada, sent, lastCode(t, pool, ada))
	require.NoError(t, err)
	has, err := client.HasPassword(t.Context(), result.Tokens.Access)
	require.NoError(t, err)
	assert.True(t, has)

	sent, err = client.ReplaceAccount(t.Context(), result.Tokens.Access, ada)
	require.NoError(t, err)
	now := pool.User(ada)
	assert.Empty(t, now.Password)
	assert.NotEqual(t, before.Sub, now.Sub)
	assert.Equal(t, now.Sub, sent.Created)
	result, err = client.CheckCode(t.Context(), ada, sent, lastCode(t, pool, ada))
	require.NoError(t, err)
	has, err = client.HasPassword(t.Context(), result.Tokens.Access)
	require.NoError(t, err)
	assert.False(t, has)
}

// Cognito's messages quote the request, so an error for the log holds only its code.
func TestCognitoSignInErrors(t *testing.T) {
	for code, meaning := range map[string]error{
		"CodeMismatchException":          ErrSignInRefused,
		"ExpiredCodeException":           ErrSignInRefused,
		"LimitExceededException":         ErrTooManySignIns,
		"TooManyFailedAttemptsException": ErrTooManySignIns,
		"TooManyRequestsException":       ErrTooManySignIns,
		"InternalErrorException":         nil,
		"CodeDeliveryFailureException":   nil,
	} {
		t.Run(code, func(t *testing.T) {
			pool, client := newCognitoSignIn(t)
			pool.Before = func(string, string) string { return code }
			_, err := client.SendCode(t.Context(), ada)
			require.Error(t, err)
			assert.Contains(t, err.Error(), code)
			assert.NotContains(t, err.Error(), "ada")
			assert.Equal(t, errors.Is(meaning, ErrSignInRefused), errors.Is(err, ErrSignInRefused))
			assert.Equal(t, errors.Is(meaning, ErrTooManySignIns), errors.Is(err, ErrTooManySignIns))
			if code == "LimitExceededException" || code == "TooManyFailedAttemptsException" {
				assert.Len(t, pool.Calls(), 1, "the limit of an account is not tried again")
			}
		})
	}
}

func TestCognitoEmailSignInNeedsTheSecret(t *testing.T) {
	_, err := NewCognitoEmailSignIn(t.Context(), CognitoPool{Region: "eu-north-1"}, "client", "")
	assert.Error(t, err)
}
