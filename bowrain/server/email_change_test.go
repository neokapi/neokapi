package server

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/neokapi/neokapi/bowrain/service"
)

const accountPage = "/fernwell/user-settings"

// mailedCodes is an identity provider that mails a code. It takes the code only with
// the access that asked for it.
type mailedCodes struct {
	access  string
	address string
	changed []string
	err     error
	// answer replaces what the provider returns as the address after a code.
	answer func(address string) (string, error)
}

func (m *mailedCodes) VerifiedEmail(_ context.Context, access string) (string, error) {
	if access != m.access || len(m.changed) == 0 {
		return "", errors.New("no address was changed with this access")
	}
	address := m.changed[len(m.changed)-1]
	if m.answer != nil {
		return m.answer(address)
	}
	return address, nil
}

func (m *mailedCodes) SendEmailCode(_ context.Context, access, newEmail string) error {
	if m.err != nil {
		return m.err
	}
	m.access, m.address = access, newEmail
	return nil
}

func (m *mailedCodes) ConfirmEmailCode(_ context.Context, access, code string) error {
	switch {
	case m.err != nil:
		return m.err
	case access != m.access:
		return auth.ErrEmailChangeEnded
	case code != "123456":
		return auth.ErrWrongEmailCode
	}
	m.changed = append(m.changed, m.address)
	return nil
}

// adminOfAddresses is an identity provider with an admin client.
type adminOfAddresses struct {
	changed map[string]string
	err     error
}

func (a *adminOfAddresses) UpdateUserEmail(_ context.Context, subject, newEmail string) error {
	if a.err != nil {
		return a.err
	}
	a.changed[subject] = newEmail
	return nil
}

func withCodes(t *testing.T) (*accountEnv, *mailedCodes) {
	t.Helper()
	e, codes := newAccountEnv(t), &mailedCodes{}
	e.one.EmailChanger = codes
	var err error
	e.one.secretsCipher, err = crypto.NewCipher("MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")
	require.NoError(t, err)
	return e, codes
}

func withLinks(t *testing.T) (*accountEnv, *adminOfAddresses, *recordingSender) {
	t.Helper()
	e, admin := newAccountEnv(t), &adminOfAddresses{changed: map[string]string{}}
	sends := e.mails(t)
	e.one.IdentityAdmin = admin
	e.one.Config.AppPublicURL = "https://bowrain.test"
	return e, admin, sends
}

// mails makes the server send its emails to the returned list.
func (e *accountEnv) mails(t *testing.T) *recordingSender {
	t.Helper()
	sends := &recordingSender{}
	m, err := mailer.New(sends)
	require.NoError(t, err)
	e.one.Mailer, e.one.EmailSender = m, sends
	return sends
}

// formerAddressWasTold waits for the notice to Ada's former address, which is the nth
// email and the last.
func (e *accountEnv) formerAddressWasTold(t *testing.T, sends *recordingSender, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return len(sends.messages()) >= n }, 5*time.Second, 10*time.Millisecond)
	require.Len(t, sends.messages(), n)
	notice := sends.messages()[n-1]
	assert.Equal(t, "ada@fernwell.test", notice.to)
	assert.Equal(t, "Your Bowrain email address has changed", notice.subject)
	stored := e.emailOf(t, "ada")
	assert.Contains(t, notice.body, partlyHidden(stored))
	assert.NotContains(t, notice.body, stored, "the new address is partly hidden")
}

func (e *accountEnv) emailView(t *testing.T, token string) emailChangeView {
	t.Helper()
	code, body := e.call(t, e.one, token, http.MethodGet, "auth/me/email", "")
	require.Equal(t, http.StatusOK, code, body)
	var view emailChangeView
	require.NoError(t, json.Unmarshal([]byte(body), &view), body)
	return view
}

// newEmail enters a new address and returns the query of the fresh sign-in's address.
func (e *accountEnv) newEmail(t *testing.T, token, email string) url.Values {
	t.Helper()
	req, err := json.Marshal(emailChangeRequest{NewEmail: email, Return: accountPage})
	require.NoError(t, err)
	code, body := e.call(t, e.one, token, http.MethodPost, "auth/me/email", string(req))
	require.Equal(t, http.StatusOK, code, body)
	var answer map[string]string
	require.NoError(t, json.Unmarshal([]byte(body), &answer))
	u, err := url.Parse(answer["sign_in_url"])
	require.NoError(t, err)
	return u.Query()
}

func (e *accountEnv) emailOf(t *testing.T, id string) string {
	t.Helper()
	u, err := e.one.AuthStore.GetUser(t.Context(), id)
	require.NoError(t, err)
	return u.Email
}

func isAda() map[string]any { return map[string]any{"sub": "sub-ada", "email": "ada@fernwell.test"} }

// With Cognito, the person enters the code from the email and stays signed in.
func TestChangeEmail_WithACode(t *testing.T) {
	e, codes := withCodes(t)
	sends := e.mails(t)
	ctx := t.Context()
	assert.Equal(t, emailChangeView{Available: true}, e.emailView(t, e.ada))

	query := e.newEmail(t, e.ada, " Ada@New.test ")
	assert.Equal(t, "login", query.Get("prompt"))
	assert.Equal(t, "openid email aws.cognito.signin.user.admin", query.Get("scope"))
	assert.Empty(t, codes.address, "no email before the fresh sign-in")
	to, _ := e.back(t, e.ada, query, isAda())
	require.Equal(t, accountPage, to)

	assert.Equal(t, "ada@new.test", codes.address)
	waits := e.emailView(t, e.ada).Pending
	require.NotNil(t, waits)
	assert.Equal(t, "ada@new.test", waits.NewEmail)
	assert.Equal(t, proofCode, waits.Proof)
	assert.LessOrEqual(t, time.Until(waits.ExpiresAt), emailAccessWindow)
	assert.Equal(t, "ada@fernwell.test", e.emailOf(t, "ada"), "the old one until the code is entered")
	stored, err := e.one.SessionStore.Get(ctx, prefixEmailAccess+"ada")
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "access-of-the-person", "the access is sealed")
	assert.Nil(t, e.emailView(t, e.person(t, "nils")).Pending, "it is the change of one person")

	// An earlier sign-in on another device.
	_, before, err := e.one.startSession(ctx, &platauth.User{ID: "ada", Email: "ada@fernwell.test"})
	require.NoError(t, err)

	code, body := e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"000000"}`)
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Contains(t, body, codeWrongEmailCode)
	require.NotNil(t, e.emailView(t, e.ada).Pending, "the person can enter it again")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/me/email/code", strings.NewReader(`{"code":" 123456 "}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.ada)
	rec := httptest.NewRecorder()
	e.one.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"ada@new.test"}, codes.changed)
	assert.Equal(t, "ada@new.test", e.emailOf(t, "ada"))
	e.formerAddressWasTold(t, sends, 1)
	assert.Nil(t, e.emailView(t, e.ada).Pending)
	_, err = e.one.SessionStore.Get(ctx, prefixEmailAccess+"ada")
	require.ErrorIs(t, err, ErrSessionNotFound, "the access is deleted once it was used")

	cookies := map[string]string{}
	for _, c := range rec.Result().Cookies() {
		cookies[c.Name] = c.Value
	}
	claims, err := platauth.ValidateToken(cookies[sessionCookieName], e.secret)
	require.NoError(t, err)
	assert.Equal(t, "ada@new.test", claims.Email)
	code, _ = e.call(t, e.one, "", http.MethodPost, "auth/refresh", `{"refresh_token":"`+cookies[refreshCookieName]+`"}`)
	assert.Equal(t, http.StatusOK, code, "the person stays signed in here")
	code, _ = e.call(t, e.one, "", http.MethodPost, "auth/refresh", `{"refresh_token":"`+before+`"}`)
	assert.Equal(t, http.StatusUnauthorized, code, "and every other session has ended")

	code, body = e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"123456"}`)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, codeEmailChangeEnded)
}

// What Cognito can return for a code, and whether the change goes on waiting.
func TestChangeEmail_TheCodeIsNotTaken(t *testing.T) {
	e, codes := withCodes(t)
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
		waits  bool
	}{
		"too many tries": {auth.ErrTooManyEmailCodes, http.StatusTooManyRequests, codeTooManyEmailTry, true},
		"expired":        {auth.ErrEmailChangeEnded, http.StatusConflict, codeEmailChangeEnded, false},
		"taken":          {auth.ErrEmailTaken, http.StatusConflict, codeEmailTaken, false},
		"no answer":      {errors.New("words of the provider"), http.StatusBadGateway, codeEmailNotChanged, true},
	} {
		codes.err = nil
		to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
		require.Equal(t, accountPage, to)
		codes.err = c.err
		code, body := e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"123456"}`)
		assert.Equal(t, c.status, code, name)
		assert.Contains(t, body, c.code, name)
		assert.NotContains(t, body, "words of the provider")
		assert.Equal(t, c.waits, e.emailView(t, e.ada).Pending != nil, name)
	}
	assert.Equal(t, "ada@fernwell.test", e.emailOf(t, "ada"))

	// Somebody got an account with the address in the meantime.
	codes.err = nil
	_, _ = e.back(t, e.ada, e.newEmail(t, e.ada, "nils@fernwell.test"), isAda())
	e.person(t, "nils")
	code, body := e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"123456"}`)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, codeEmailTaken)
	assert.Empty(t, codes.changed)
}

// The address that Bowrain stores is the provider's. The change that waits can have
// another one, when a second one was started at the same time.
func TestChangeEmail_TheAddressOfTheProvider(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(string) (string, error)
		want   string
	}{
		"of the last email":    {nil, "ada@second.test"},
		"in capitals":          {func(string) (string, error) { return " Ada@Second.test ", nil }, "ada@second.test"},
		"cannot be read":       {func(a string) (string, error) { return a, errors.New("not verified") }, ""},
		"is missing":           {func(string) (string, error) { return "", nil }, ""},
		"is still the old one": {func(string) (string, error) { return "ada@fernwell.test", nil }, ""},
		"has another account":  {func(string) (string, error) { return "nils@fernwell.test", nil }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, codes := withCodes(t)
			sends := e.mails(t)
			e.person(t, "nils")
			codes.answer = c.answer
			ctx := t.Context()
			to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@second.test"), isAda())
			require.Equal(t, accountPage, to)
			// What the first of two changes stored last.
			waits, err := e.one.emailAccessOf(ctx, "ada")
			require.NoError(t, err)
			waits.NewEmail = "somebody@else.test"
			require.NoError(t, sessionSet(ctx, e.one.SessionStore, prefixEmailAccess, "ada", waits, time.Minute))
			_, before, err := e.one.startSession(ctx, &platauth.User{ID: "ada", Email: "ada@fernwell.test"})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/me/email/code", strings.NewReader(`{"code":"123456"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+e.ada)
			rec := httptest.NewRecorder()
			e.one.GetEcho().ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.JSONEq(t, `{"status":"email updated","new_email":"`+c.want+`"}`, rec.Body.String())
			if c.want != "" {
				e.formerAddressWasTold(t, sends, 1)
			}
			cookies := strings.Join(rec.Header().Values("Set-Cookie"), "\n")
			if c.want == "" {
				assert.Equal(t, "ada@fernwell.test", e.emailOf(t, "ada"), "nothing is stored")
				assert.Contains(t, cookies, sessionCookieName+"=;", "the person signs in again")
			} else {
				assert.Equal(t, c.want, e.emailOf(t, "ada"))
				assert.NotContains(t, cookies, sessionCookieName+"=;")
			}
			assert.Equal(t, "nils@fernwell.test", e.emailOf(t, "nils"))
			assert.Nil(t, e.emailView(t, e.ada).Pending)
			code, _ := e.call(t, e.one, "", http.MethodPost, "auth/refresh", `{"refresh_token":"`+before+`"}`)
			assert.Equal(t, http.StatusUnauthorized, code, "every earlier session has ended")
		})
	}
}

// The access that a person gave for their passkeys changes no address, and the access
// for an address reaches no passkeys.
func TestAccessIsForOneStep(t *testing.T) {
	e, codes := withCodes(t)
	ctx := t.Context()
	passkeys := &fakeCredentialManager{inApp: true}
	e.one.CredentialManager = passkeys

	require.NoError(t, e.one.storeElevatedToken(ctx, "ada", "access-for-passkeys", time.Now().Add(time.Hour)))
	code, body := e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"123456"}`)
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, codeEmailChangeEnded)
	assert.Empty(t, codes.changed)
	e.one.clearElevatedToken(ctx, "ada")

	to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
	require.Equal(t, accountPage, to)
	require.NotNil(t, e.emailView(t, e.ada).Pending)
	for method, path := range map[string]string{
		http.MethodGet: "account/passkeys", http.MethodPost: "account/passkeys/register/start", http.MethodDelete: "account/passkeys/p1",
	} {
		code, body = e.call(t, e.one, e.ada, method, path, "")
		assert.Equal(t, http.StatusConflict, code, path)
		assert.Contains(t, body, "elevation_required", path)
	}
}

// With Keycloak, the person opens the link from the email and signs in again.
func TestChangeEmail_WithALink(t *testing.T) {
	e, admin, sends := withLinks(t)
	ctx := t.Context()
	assert.Equal(t, emailChangeView{Available: true}, e.emailView(t, e.ada))

	query := e.newEmail(t, e.ada, "ada@new.test")
	assert.Equal(t, "openid email", query.Get("scope"))
	assert.Empty(t, sends.messages(), "no email before the fresh sign-in")
	to, _ := e.back(t, e.ada, query, isAda())
	require.Equal(t, accountPage, to)
	waits := e.emailView(t, e.ada).Pending
	require.NotNil(t, waits)
	assert.Equal(t, "ada@new.test", waits.NewEmail)
	assert.Equal(t, proofLink, waits.Proof)

	link := func(n int) string {
		t.Helper()
		require.Len(t, sends.messages(), n)
		assert.Equal(t, "ada@new.test", sends.messages()[n-1].to)
		found := regexp.MustCompile(`confirm-email\?token=(ec_[0-9a-f]+)`).FindStringSubmatch(sends.messages()[n-1].body)
		require.Len(t, found, 2)
		return `{"token":"` + found[1] + `"}`
	}
	first := link(1)
	_, _ = e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
	second := link(2)
	code, body := e.call(t, e.one, "", http.MethodPost, "auth/email/confirm", first)
	assert.Equal(t, http.StatusBadRequest, code, "a new link replaces the first one")
	assert.Contains(t, body, codeEmailLinkEnded)

	// The identity provider does not take it. The link works again later.
	admin.err = errors.New("words of the provider")
	code, body = e.call(t, e.one, "", http.MethodPost, "auth/email/confirm", second)
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, body, codeEmailNotChanged)
	assert.NotContains(t, body, "words of the provider")
	assert.Equal(t, "ada@fernwell.test", e.emailOf(t, "ada"))

	admin.err = nil
	_, before, err := e.one.startSession(ctx, &platauth.User{ID: "ada", Email: "ada@fernwell.test"})
	require.NoError(t, err)
	code, body = e.call(t, e.one, "", http.MethodPost, "auth/email/confirm", second)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, map[string]string{"sub-ada": "ada@new.test"}, admin.changed, "the sign-in that confirmed it")
	assert.Equal(t, "ada@new.test", e.emailOf(t, "ada"))
	e.formerAddressWasTold(t, sends, 3)
	assert.Nil(t, e.emailView(t, e.ada).Pending)
	code, _ = e.call(t, e.one, "", http.MethodPost, "auth/refresh", `{"refresh_token":"`+before+`"}`)
	assert.Equal(t, http.StatusUnauthorized, code)
}

// The fresh sign-in has to be a new one of the same person.
func TestChangeEmail_TheFreshSignIn(t *testing.T) {
	e, codes := withCodes(t)
	e.person(t, "nils")
	for name, c := range map[string]struct {
		claims map[string]any
		want   emailChangeProblem
	}{
		"of somebody else":       {map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"}, emailAnotherPerson},
		"an older one":           {map[string]any{"auth_time": time.Now().Add(-time.Hour).Unix()}, emailNotConfirmed},
		"for something else":     {map[string]any{"nonce": "another"}, emailNotConfirmed},
		"an address in the past": {map[string]any{"email": "ada@old.test"}, emailAnotherPerson},
	} {
		claims := isAda()
		maps.Copy(claims, c.claims)
		to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), claims)
		assert.Equal(t, accountPage+"?email_change="+string(c.want), to, name)
	}
	assert.Empty(t, codes.address)
	assert.Nil(t, e.emailView(t, e.ada).Pending)

	for err, want := range map[error]emailChangeProblem{
		auth.ErrEmailTaken: emailTaken, auth.ErrTooManyEmailCodes: emailTooMany, errors.New("no connection"): emailFailed,
	} {
		codes.err = err
		to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
		assert.Equal(t, accountPage+"?email_change="+string(want), to)
		assert.Nil(t, e.emailView(t, e.ada).Pending)
	}
	// The sign-in is known now, so its address can be another one.
	codes.err = nil
	otherAddress := map[string]any{"sub": "sub-ada", "email": "ada@old.test"}
	to, _ := e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), otherAddress)
	assert.Equal(t, accountPage, to)
	// The same id at another provider is another sign-in.
	_, err := e.db.ExecContext(t.Context(), `UPDATE users SET oidc_issuer = 'https://former.test' WHERE id = 'ada'`)
	require.NoError(t, err)
	to, _ = e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), otherAddress)
	assert.Equal(t, accountPage+"?email_change="+string(emailAnotherPerson), to)
}

// Who cannot change an address, and to what.
func TestChangeEmail_Refusals(t *testing.T) {
	e, _ := withCodes(t)
	e.person(t, "nils")
	_, apiToken, err := e.one.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
		UserID: "ada", WorkspaceID: e.workspace(t, e.ada, "fernwell"), Name: "full", ScopesJSON: `["*"]`,
	})
	require.NoError(t, err)
	for _, r := range [][2]string{
		{http.MethodGet, "auth/me/email"}, {http.MethodPost, "auth/me/email"},
		{http.MethodDelete, "auth/me/email"}, {http.MethodPost, "auth/me/email/code"},
	} {
		code, body := e.call(t, e.one, apiToken, r[0], r[1], `{"new_email":"ada@new.test","code":"123456"}`)
		assert.Equal(t, http.StatusForbidden, code, "%v with a token: %s", r, body)
		code, _ = e.call(t, e.one, "", r[0], r[1], "")
		assert.Equal(t, http.StatusUnauthorized, code, "%v", r)
	}
	for email, want := range map[string]int{
		"ada": http.StatusBadRequest, "ADA@fernwell.test": http.StatusBadRequest, "nils@fernwell.test": http.StatusConflict,
	} {
		code, body := e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email", `{"new_email":"`+email+`"}`)
		assert.Equal(t, want, code, "%s: %s", email, body)
	}

	for name, without := range map[string]func(){
		"a key that encrypts the access": func() { e.one.secretsCipher = nil },
		"a provider that changes it":     func() { e.one.EmailChanger = nil },
	} {
		without()
		assert.Equal(t, emailChangeView{}, e.emailView(t, e.ada), name)
		for _, path := range []string{"auth/me/email", "auth/me/email/code"} {
			code, body := e.call(t, e.one, e.ada, http.MethodPost, path, `{"new_email":"ada@new.test","code":"123456"}`)
			assert.Equal(t, http.StatusServiceUnavailable, code, name)
			assert.Contains(t, body, emailChangeOffMessage, name)
		}
	}
}

func TestChangeEmail_Cancel(t *testing.T) {
	e, _ := withCodes(t)
	_, _ = e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
	code, body := e.call(t, e.one, e.ada, http.MethodDelete, "auth/me/email", "")
	assert.Equal(t, http.StatusNoContent, code, body)
	assert.Nil(t, e.emailView(t, e.ada).Pending)
	code, _ = e.call(t, e.one, e.ada, http.MethodPost, "auth/me/email/code", `{"code":"123456"}`)
	assert.Equal(t, http.StatusConflict, code)

	links, _, sends := withLinks(t)
	_, _ = links.back(t, links.ada, links.newEmail(t, links.ada, "ada@new.test"), isAda())
	require.Len(t, sends.messages(), 1)
	code, _ = links.call(t, links.one, links.ada, http.MethodDelete, "auth/me/email", "")
	assert.Equal(t, http.StatusNoContent, code)
	assert.Nil(t, links.emailView(t, links.ada).Pending)
	assert.Zero(t, links.count(t, `SELECT count(*) FROM email_change_requests`))
}

// noNewEmail is a store that fails at the moment the new address is stored.
type noNewEmail struct{ auth.AuthStore }

func (noNewEmail) UpdateUser(context.Context, *platauth.User) error {
	return errors.New("no connection")
}

// The provider has the new address and Bowrain could not store it. The next sign-in
// finds the same account and stores it.
func TestChangeEmail_TheNextSignInStoresIt(t *testing.T) {
	e, codes := withCodes(t)
	sends := e.mails(t)
	_, _ = e.back(t, e.ada, e.newEmail(t, e.ada, "ada@new.test"), isAda())
	store := e.one.AuthStore
	e.one.AuthStore = noNewEmail{store}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"code":"123456"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.one.GetEcho().NewContext(req, rec)
	c.Set("user_id", "ada")
	require.NoError(t, e.one.HandleConfirmEmailCode(c))
	e.one.AuthStore = store
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, strings.Join(rec.Header().Values("Set-Cookie"), "\n"), sessionCookieName+"=;", "the person signs in again")
	assert.Equal(t, []string{"ada@new.test"}, codes.changed)
	assert.Equal(t, "ada@fernwell.test", e.emailOf(t, "ada"))
	assert.Empty(t, sends.messages(), "the notice goes out when the address is stored")

	again, err := e.one.Services.Auth.GetOrCreateUser(t.Context(), service.SignIn{
		Email: "ada@new.test", Name: "Ada", Issuer: e.provider.URL, Subject: "sub-ada",
	})
	require.NoError(t, err)
	assert.Equal(t, "ada", again.ID)
	assert.Equal(t, "ada@new.test", e.emailOf(t, "ada"))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users`))
	e.formerAddressWasTold(t, sends, 1)
}

func TestPartlyHidden(t *testing.T) {
	for email, want := range map[string]string{
		"ada@new.test": "a***@new.test", "élise@new.test": "é***@new.test", "a@new.test": "***@new.test",
		`"a@b"@new.test`: `"***@new.test`, "@new.test": "***@new.test", "ada": "***", "": "***",
	} {
		assert.Equal(t, want, partlyHidden(email), email)
	}
}

// A browser that returns without a session gets a page that signs the person in, and
// never the JSON of an API request.
func TestSessionEnded(t *testing.T) {
	e, _ := withCodes(t)
	e.workspace(t, e.ada, "fernwell")
	open := func(path, token string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		}
		rec := httptest.NewRecorder()
		e.one.GetEcho().ServeHTTP(rec, req)
		return rec.Code, rec.Header().Get("Location")
	}
	const elevate = "/api/v1/account/security/elevate"
	ended := func(from string) string { return "/account/session-ended?return=" + url.QueryEscape(from) }
	old, err := platauth.GenerateToken(&platauth.User{ID: "ada"}, e.secret, -time.Minute)
	require.NoError(t, err)
	for name, c := range map[string]struct{ path, token, want string }{
		"the start":                 {elevate + "?return=" + url.QueryEscape(accountPage), "", ended(accountPage)},
		"with an old session":       {elevate + "?return=" + url.QueryEscape(accountPage), old, ended(accountPage)},
		"another site":              {elevate + "?return=" + url.QueryEscape("//elsewhere.test"), "", ended("/")},
		"the return, to an address": {elevate + "/callback?code=c&state=" + e.newEmail(t, e.ada, "ada@new.test").Get("state"), "", ended(accountPage)},
		"the return, to a deletion": {elevate + "/callback?code=c&state=" + e.start(t, e.ada, "ada@fernwell.test").Get("state"), "", ended(accountDeletionPath)},
		"a state that nobody has":   {elevate + "/callback?code=c&state=x", "", ended("/")},
	} {
		code, to := open(c.path, c.token)
		assert.Equal(t, http.StatusFound, code, name)
		assert.Equal(t, c.want, to, name)
	}
	// The account was deleted while its session was still valid.
	state := e.newEmail(t, e.ada, "ada@new.test").Get("state")
	_, err = e.db.ExecContext(t.Context(), `DELETE FROM workspace_members; DELETE FROM users`)
	require.NoError(t, err)
	code, to := open(elevate+"/callback?code=c&state="+state, e.ada)
	assert.Equal(t, http.StatusFound, code)
	assert.Equal(t, ended(accountPage), to)
}

// The access to a person's passkeys comes from their own sign-in.
func TestElevate_TheSamePerson(t *testing.T) {
	e, _ := withCodes(t)
	e.one.CredentialManager = &fakeCredentialManager{inApp: true}
	start := func() url.Values {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/account/security/elevate?return="+url.QueryEscape(accountPage), nil)
		req.Header.Set("Authorization", "Bearer "+e.ada)
		rec := httptest.NewRecorder()
		e.one.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusFound, rec.Code, rec.Body.String())
		u, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		return u.Query()
	}
	to, _ := e.back(t, e.ada, start(), map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"})
	assert.Equal(t, accountPage+"?elevated=0", to)
	_, err := e.one.elevatedCognitoAccessToken(t.Context(), "ada")
	require.ErrorIs(t, err, errElevationRequired)

	to, _ = e.back(t, e.ada, start(), isAda())
	assert.Equal(t, accountPage+"?elevated=1", to)
	access, err := e.one.elevatedCognitoAccessToken(t.Context(), "ada")
	require.NoError(t, err)
	assert.Equal(t, "access-of-the-person", access)
}
