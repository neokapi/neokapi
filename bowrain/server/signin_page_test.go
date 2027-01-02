package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/cognitotest"
	venueauth "github.com/neokapi/neokapi/host/venue/auth"
)

const ada = "ada@example.com"

// signInHarness is a server with our own sign-in page, and the pool behind it.
type signInHarness struct {
	t    *testing.T
	srv  *Server
	web  *httptest.Server
	pool *cognitotest.Pool
}

func newSignInHarness(t *testing.T) *signInHarness {
	t.Helper()
	pool := cognitotest.New(t)
	pool.ClosedEnvironment(t.Setenv)
	return newSignInHarnessOn(t, pool)
}

func newSignInHarnessOn(t *testing.T, pool *cognitotest.Pool) *signInHarness {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.OIDCIssuerURL = pool.URL
	cfg.OIDCClientID = cognitotest.ClientID
	cfg.OIDCClientSecret = cognitotest.ClientSecret
	// The throttles of the routes are not under test here.
	for _, name := range []string{"AUTH_PER_MIN", "AUTH_BURST", "SIGNIN_PER_MIN", "SIGNIN_BURST"} {
		t.Setenv("BOWRAIN_RL_"+name, "100000")
	}
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	return servePageOn(t, srv, pool)
}

// servePageOn turns the page on for a server whose issuer is the pool.
func servePageOn(t *testing.T, srv *Server, pool *cognitotest.Pool) *signInHarness {
	t.Helper()
	var err error
	srv.secretsCipher, err = crypto.NewCipher("MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")
	require.NoError(t, err)
	poolOf := auth.CognitoPool{ID: "p", Region: "eu-north-1"}
	srv.EmailSignIn, err = auth.NewCognitoEmailSignIn(t.Context(), poolOf, cognitotest.ClientID, cognitotest.ClientSecret)
	require.NoError(t, err)
	srv.CredentialManager, err = auth.NewCognitoCredentialManager(t.Context(), poolOf)
	require.NoError(t, err)
	srv.signInPace = 20 * time.Millisecond
	web := httptest.NewServer(srv.GetEcho())
	t.Cleanup(web.Close)
	return &signInHarness{t: t, srv: srv, web: web, pool: pool}
}

// person is somebody at a browser of their own, at an address of their own.
type person struct {
	*signInHarness
	client *http.Client
	ip     string
	state  string
}

func (h *signInHarness) person(ip string) *person {
	jar, err := cookiejar.New(nil)
	require.NoError(h.t, err)
	return &person{signInHarness: h, ip: ip, client: &http.Client{
		Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// answer is a response as the page reads it.
type answer struct {
	Status int
	Header http.Header
	Raw    string
	Error  string `json:"error"`
	signInStatus
	Next        string `json:"next"`
	RetryAfter  int    `json:"retry_after_seconds"`
	Challenge   string `json:"challenge"`
	RPID        string `json:"rpId"`
	Credentials any    `json:"allowCredentials"`
}

func (p *person) do(method, path string, body any, header map[string]string) answer {
	p.t.Helper()
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(p.t, err)
		in = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(p.t.Context(), method, p.web.URL+path, in)
	require.NoError(p.t, err)
	req.Header.Set("X-Forwarded-For", p.ip)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := p.client.Do(req)
	require.NoError(p.t, err)
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	require.NoError(p.t, err)
	out := answer{Status: res.StatusCode, Header: res.Header, Raw: string(raw)}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (p *person) get(path string) answer {
	p.t.Helper()
	return p.do(http.MethodGet, path, nil, nil)
}

// post sends a request of the page, with its header and state.
func (p *person) post(step string, body map[string]any) answer {
	p.t.Helper()
	if body == nil {
		body = map[string]any{}
	}
	body["state"] = p.state
	return p.do(http.MethodPost, "/api/v1/auth/signin/"+step, body, map[string]string{csrfHeaderName: "1"})
}

func (p *person) status() answer {
	p.t.Helper()
	return p.get("/api/v1/auth/signin?state=" + p.state)
}

// asks enters an address and waits for the n-th code that the pool mails to it.
func (p *person) asks(email string, n int) string {
	p.t.Helper()
	got := p.post("email", map[string]any{"email": email})
	require.Equal(p.t, http.StatusOK, got.Status, got.Raw)
	require.Equal(p.t, "code", got.Step)
	return p.mailed(normalEmail(email), n)
}

func (p *person) mailed(email string, n int) string {
	p.t.Helper()
	code, err := p.pool.WaitForMail(p.t.Context(), email, n)
	require.NoError(p.t, err)
	return code
}

func (p *person) enters(code string) answer {
	p.t.Helper()
	return p.post("code", map[string]any{"code": code})
}

// signedInAs returns the address that the browser is signed in with, or "".
func (p *person) signedInAs() string {
	p.t.Helper()
	got := p.get("/api/v1/auth/me")
	if got.Status != http.StatusOK {
		return ""
	}
	var me struct{ Email string }
	require.NoError(p.t, json.Unmarshal([]byte(got.Raw), &me))
	return me.Email
}

func (p *person) cookie(name string) string {
	at, _ := url.Parse(p.web.URL)
	for _, c := range p.client.Jar.Cookies(at) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func (p *person) setCookie(name, value string) {
	at, _ := url.Parse(p.web.URL)
	p.client.Jar.SetCookies(at, []*http.Cookie{{Name: name, Value: value, Path: "/"}})
}

func (p *person) key() string {
	return signInKey{browser: p.cookie(signInCookieName), state: p.state}.String()
}

// passes lets time pass for the code that this browser waits for.
func (p *person) passes(d time.Duration) {
	p.t.Helper()
	entry, err := sessionGet[signInEntry](p.t.Context(), p.srv.SessionStore, prefixSignIn, p.key())
	require.NoError(p.t, err)
	entry.Code.At = entry.Code.At.Add(-d)
	require.NoError(p.t, sessionSet(p.t.Context(), p.srv.SessionStore, prefixSignIn, p.key(), entry, signInTTL))
}

// wrong returns a code that is not right.
func wrong(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func (h *signInHarness) account(email string) *platauth.User {
	h.t.Helper()
	u, err := h.srv.AuthStore.GetUserByEmail(h.t.Context(), email)
	if noSuch(err) {
		return nil
	}
	require.NoError(h.t, err)
	return u
}

// known puts a person into the pool and into Bowrain, as after a sign-in.
func (h *signInHarness) known(u cognitotest.User) *platauth.User {
	h.t.Helper()
	u.Confirmed = true
	added := h.pool.Add(u)
	account := &platauth.User{Email: u.Email, Name: "Ada", OIDCIssuer: h.pool.URL, OIDCSub: added.Sub}
	require.NoError(h.t, h.srv.AuthStore.CreateUser(h.t.Context(), account))
	return account
}

func TestSignInPage(t *testing.T) {
	tests := map[string]struct {
		prepare func(h *signInHarness)
		codes   int
		// offer is set when the person goes on to the page that offers a passkey.
		offer bool
	}{
		"a new address":                       {func(*signInHarness) {}, 1, true},
		"a new address that needs two codes":  {func(h *signInHarness) { h.pool.NoSessionAfterConfirmation = true }, 2, true},
		"an account that was never confirmed": {func(h *signInHarness) { h.pool.Add(cognitotest.User{Email: ada}) }, 1, true},
		"one that only its own code can change": {func(h *signInHarness) {
			h.pool.Add(cognitotest.User{Email: ada})
			h.pool.UnconfirmedCannotSignIn = true
		}, 1, true},
		"a known person":                 {func(h *signInHarness) { h.known(cognitotest.User{Email: ada}) }, 1, false},
		"a known person with a password": {func(h *signInHarness) { h.known(cognitotest.User{Email: ada, Password: "pw"}) }, 1, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newSignInHarness(t)
			tt.prepare(h)
			p := h.person("203.0.113.1")
			p.setCookie(returnPathCookie, url.QueryEscape("/join/abc?plan=team"))

			login := p.get("/api/v1/auth/login")
			assert.Equal(t, http.StatusFound, login.Status)
			assert.Equal(t, "/signin", login.Header.Get("Location"))
			assert.Equal(t, "email", p.status().Step)

			var got answer
			p.asks(" Ada@Example.com ", 1)
			assert.Equal(t, ada, p.status().Email)
			for n := 1; n <= tt.codes; n++ {
				got = p.enters(p.mailed(ada, n))
				require.Equal(t, http.StatusOK, got.Status, got.Raw)
				if n < tt.codes {
					assert.Equal(t, "code", got.Step)
					assert.True(t, got.SecondCode)
					assert.Empty(t, p.signedInAs())
				}
			}
			next := "/join/abc?plan=team"
			if tt.offer {
				next = "/signin/passkey?next=" + url.QueryEscape(next)
			}
			assert.Equal(t, next, got.Next)
			assert.Equal(t, ada, p.signedInAs())
			assert.Empty(t, p.cookie(signInCookieName), "the pending sign-in is over")
			assert.Empty(t, p.cookie(returnPathCookie))
			assert.Len(t, p.pool.Mails(ada), tt.codes)

			account := h.account(ada)
			require.NotNil(t, account)
			assert.Equal(t, h.pool.User(ada).Sub, account.OIDCSub)

			// The access at the provider is kept only for the offer of a passkey.
			_, err := h.srv.elevatedCognitoAccessToken(t.Context(), account.ID)
			if tt.offer {
				require.NoError(t, err)
				options := p.do(http.MethodPost, "/api/v1/account/passkeys/register/start", nil, map[string]string{csrfHeaderName: "1"})
				assert.Equal(t, http.StatusOK, options.Status, options.Raw)
			} else {
				assert.ErrorIs(t, err, errElevationRequired)
			}
		})
	}
}

// The page must not show whether an address has an account: not in an answer, not in a
// header, and not in what the browser keeps.
func TestSignInAnswersAreAlikeForEveryAddress(t *testing.T) {
	h := newSignInHarness(t)
	h.pool.RPID = "127.0.0.1" // the domain of this server
	device := cognitotest.NewAuthenticator()
	h.pool.Add(cognitotest.User{Email: "p-unconfirmed@example.com", Password: "pw"})
	h.pool.Add(cognitotest.User{Email: "p-disabled@example.com", Confirmed: true, Disabled: true})
	h.known(cognitotest.User{Email: "p-known@example.com"})
	h.known(cognitotest.User{Email: "p-passkey@example.com", Passkeys: []cognitotest.Passkey{device.Passkey()}})

	seen := map[string][]string{}
	for i, name := range []string{"new", "unconfirmed", "disabled", "known", "passkey"} {
		email := "p-" + name + "@example.com"
		p := h.person("203.0.113." + string(rune('1'+i)))
		look := func(got answer) {
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.Raw), &body), got.Raw)
			for _, random := range []string{"reference", "challenge"} {
				if s, ok := body[random].(string); ok {
					body[random] = len(s)
				}
			}
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			cookies := []string{}
			for _, c := range got.Header.Values("Set-Cookie") {
				cookies = append(cookies, browserIDPattern.ReplaceAllString(strings.SplitN(c, ";", 2)[1], ""))
			}
			names := slices.Sorted(func(yield func(string) bool) {
				for k := range got.Header {
					if !yield(k) {
						return
					}
				}
			})
			seen[name] = append(seen[name], strings.ReplaceAll(
				http.StatusText(got.Status)+string(raw)+strings.Join(names, ",")+strings.Join(cookies, "|"), email, "EMAIL"))
		}
		look(p.post("email", map[string]any{"email": email}))
		look(p.status())
		if name != "disabled" {
			// The pool has answered when it has mailed the code.
			p.mailed(email, 1)
		}
		look(p.enters("12"))
		look(p.enters("not a code"))
		look(p.post("passkey/start", map[string]any{"email": email}))
		look(p.post("passkey/finish", map[string]any{"credential": map[string]any{"id": "x"}}))
	}
	for name, got := range seen {
		assert.Equal(t, seen["new"], got, name)
	}
}

// An answer comes at the same step of time, whether the provider was fast or slow.
func TestSignInAnswersTakeTheSameTime(t *testing.T) {
	h := newSignInHarness(t)
	const pace = 200 * time.Millisecond
	h.srv.signInPace = pace
	h.known(cognitotest.User{Email: "known@example.com"})
	h.pool.Before = func(operation, username string) string {
		if username == "known@example.com" {
			time.Sleep(70 * time.Millisecond)
		}
		return ""
	}
	took := func(email, step string, body map[string]any, p *person) int {
		started := time.Now()
		p.post(step, body)
		return int(time.Since(started) / pace)
	}
	for i, email := range []string{"new@example.com", "known@example.com"} {
		p := h.person("203.0.113." + string(rune('1'+i)))
		assert.Equal(t, 2, took(email, "email", map[string]any{"email": email}, p), email)
		p.mailed(email, 1)
		assert.Equal(t, 1, took(email, "code", map[string]any{"code": "12"}, p), email)
		assert.Equal(t, 1, took(email, "passkey/start", map[string]any{"email": email}, p), email)
	}
	// A provider that does not answer does not hold the page either.
	h.pool.Before = func(string, string) string { time.Sleep(3 * pace); return "" }
	p := h.person("203.0.113.9")
	assert.Equal(t, 2, took("slow@example.com", "email", map[string]any{"email": "slow@example.com"}, p))
	// The code comes later, and works.
	assert.Equal(t, http.StatusOK, p.enters(p.mailed("slow@example.com", 1)).Status)
}

// A code signs in only the browser that asked for it.
func TestSignInCodeBelongsToOneBrowser(t *testing.T) {
	for name, known := range map[string]bool{"a new address": false, "a known one": true} {
		t.Run(name, func(t *testing.T) {
			h := newSignInHarness(t)
			if known {
				h.known(cognitotest.User{Email: ada})
			}
			owner, stranger := h.person("203.0.113.1"), h.person("203.0.113.2")
			code := owner.asks(ada, 1)

			// Without a pending sign-in, with one for another address, and with an id of
			// the stranger's own making.
			got := stranger.enters(code)
			assert.Equal(t, http.StatusConflict, got.Status)
			assert.Equal(t, errSignInEnded, got.Error)
			stranger.asks("eve@example.com", 1)
			assert.Equal(t, errWrongCode, stranger.enters(code).Error)
			stranger.setCookie(signInCookieName, strings.Repeat("a", 64))
			assert.Equal(t, errSignInEnded, stranger.enters(code).Error)
			assert.Empty(t, stranger.signedInAs())

			assert.Equal(t, http.StatusOK, owner.enters(code).Status)
			assert.Equal(t, ada, owner.signedInAs())
		})
	}
}

func TestSignInIsSingleUse(t *testing.T) {
	h := newSignInHarness(t)
	h.known(cognitotest.User{Email: ada})
	p := h.person("203.0.113.1")
	code := p.asks(ada, 1)
	id := p.cookie(signInCookieName)

	const together = 5
	got := make([]answer, together)
	var wg sync.WaitGroup
	for i := range together {
		wg.Go(func() { got[i] = p.enters(code) })
	}
	wg.Wait()
	finished := 0
	for _, a := range got {
		if a.Status == http.StatusOK {
			finished++
		}
	}
	assert.Equal(t, 1, finished, "one of %d requests signs in", together)

	// The same cookie and code again, after the sign-in.
	p.setCookie(signInCookieName, id)
	again := p.enters(code)
	assert.Equal(t, http.StatusConflict, again.Status)
	assert.Equal(t, errSignInEnded, again.Error)
}

func TestSignInExpires(t *testing.T) {
	h := newSignInHarness(t)
	p := h.person("203.0.113.1")
	code := p.asks(ada, 1)
	p.passes(defaultCodeValidity)
	assert.Equal(t, errCodeExpired, p.enters(code).Error)
	assert.Equal(t, "code", p.status().Step, "the person can ask for a new code")
	code = p.asks(ada, 2)
	assert.Equal(t, http.StatusOK, p.enters(code).Status)

	// The pending sign-in itself ends too.
	p = h.person("203.0.113.1")
	p.asks("eve@example.com", 1)
	require.NoError(t, h.srv.SessionStore.Delete(t.Context(), prefixSignIn+p.key()))
	assert.Equal(t, errSignInEnded, p.enters("123456").Error)
	assert.Equal(t, "email", p.status().Step)
}

func TestSignInCodeTries(t *testing.T) {
	h := newSignInHarness(t)
	h.known(cognitotest.User{Email: ada})
	p := h.person("203.0.113.1")
	code := p.asks(ada, 1)
	for range maxCodeTries {
		got := p.enters(wrong(code))
		assert.Equal(t, http.StatusUnprocessableEntity, got.Status)
		assert.Equal(t, errWrongCode, got.Error)
	}
	got := p.enters(code)
	assert.Equal(t, http.StatusConflict, got.Status)
	assert.Equal(t, errWrongCodes, got.Error, "the right code is too late")
	assert.Equal(t, errSignInEnded, p.enters(code).Error)
	assert.Equal(t, "email", p.status().Step)
	assert.Empty(t, p.signedInAs())
}

// Cognito limits the tries of a code in its own way for a new account and for a known one.
// The answers must not show which of them an address is: each one waits for the same step,
// and a request over the limit is not repeated.
func TestSignInTriesAreAlikeWhenTheProviderLimitsThem(t *testing.T) {
	h := newSignInHarness(t)
	pace := h.srv.signInPace
	h.pool.Add(cognitotest.User{Email: "t-unconfirmed@example.com"})
	h.pool.UnconfirmedCannotSignIn = true
	h.known(cognitotest.User{Email: "t-known@example.com"})
	var mu sync.Mutex
	confirmations := map[string]int{}
	h.pool.Before = func(operation, username string) string {
		if operation != "ConfirmSignUp" {
			return ""
		}
		mu.Lock()
		defer mu.Unlock()
		confirmations[username]++
		switch confirmations[username] {
		case 1, 2:
			return ""
		case 3:
			return "TooManyFailedAttemptsException"
		default:
			return "LimitExceededException"
		}
	}

	// Each error has a random reference.
	reference := regexp.MustCompile(`"reference":"[0-9a-f-]{36}"`)
	series := map[string][]string{}
	for i, name := range []string{"new", "unconfirmed", "known"} {
		p := h.person("203.0.113." + string(rune('1'+i)))
		code := p.asks("t-"+name+"@example.com", 1)
		for range maxCodeTries + 2 {
			started := time.Now()
			got := p.enters(wrong(code))
			assert.Empty(t, got.Header.Get("Retry-After"), name)
			if got.Error == errWrongCode {
				assert.GreaterOrEqual(t, time.Since(started), pace, name)
			}
			series[name] = append(series[name], strconv.Itoa(got.Status)+" "+reference.ReplaceAllString(got.Raw, ""))
		}
	}
	require.Len(t, series["known"], maxCodeTries+2)
	assert.Contains(t, series["known"][maxCodeTries-1], errWrongCode)
	assert.Contains(t, series["known"][maxCodeTries], errWrongCodes)
	assert.Contains(t, series["known"][maxCodeTries+1], errSignInEnded)
	for name, got := range series {
		assert.Equal(t, series["known"], got, name)
	}
	assert.Equal(t, maxCodeTries, confirmations["t-new@example.com"], "one request for each try")
	assert.Equal(t, maxCodeTries, confirmations["t-unconfirmed@example.com"])
	assert.Zero(t, confirmations["t-known@example.com"])
}

// A new code belongs to an account that the first one created, and the server no longer
// knows that. A person without a password then enters one code more at most.
func TestSignInNewCodeOfANewAccount(t *testing.T) {
	for name, tt := range map[string]struct {
		cannotSignIn, noSession bool
		codes                   int
	}{
		"the code signs in":                        {false, false, 1},
		"the code confirms":                        {true, false, 1},
		"the code confirms, and another signs in":  {true, true, 2},
		"the code signs in, and no session is due": {false, true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSignInHarness(t)
			h.pool.UnconfirmedCannotSignIn, h.pool.NoSessionAfterConfirmation = tt.cannotSignIn, tt.noSession
			p := h.person("203.0.113.1")
			p.asks(ada, 1)
			sub := h.pool.User(ada).Sub
			p.passes(newCodeWait)
			code := p.asks(ada, 2)
			for entered := 1; ; entered++ {
				got := p.enters(code)
				require.Equal(t, http.StatusOK, got.Status, got.Raw)
				if got.Next != "" {
					assert.Equal(t, tt.codes, entered)
					break
				}
				require.Less(t, entered, tt.codes, "one code more at most")
				code = p.mailed(ada, 2+entered)
			}
			assert.Equal(t, ada, p.signedInAs())
			assert.Equal(t, sub, h.pool.User(ada).Sub, "the account was not replaced")
			assert.NotContains(t, h.pool.Calls(), "DeleteUser")
		})
	}
}

// The terms of service wait for a new person after our page as after the provider's: the
// app reads them, and that there is no workspace yet, from the same answer.
func TestSignInLeadsToTheTerms(t *testing.T) {
	seen := map[string]map[string]any{}
	for name, signIn := range map[string]func(h *signInHarness, p *person) answer{
		"our page": func(_ *signInHarness, p *person) answer { return p.enters(p.asks(ada, 1)) },
		"the provider's page": func(h *signInHarness, p *person) answer {
			h.srv.EmailSignIn = nil
			h.pool.Add(cognitotest.User{Email: ada, Password: "pw", Confirmed: true})
			to, err := url.Parse(p.get("/api/v1/auth/login").Header.Get("Location"))
			require.NoError(t, err)
			code := h.pool.SignInOnPage(ada, to.Query().Get("nonce"))
			return p.get(webCallback + "?" + url.Values{"code": {code}, "state": {to.Query().Get("state")}}.Encode())
		},
	} {
		h := newSignInHarness(t)
		h.srv.Config.Terms = testTerms
		p := h.person("203.0.113.1")
		got := signIn(h, p)
		if name == "our page" {
			assert.Equal(t, "/signin/passkey?next=%2F", got.Next)
		} else {
			assert.Equal(t, "/", got.Header.Get("Location"))
		}
		var me map[string]any
		require.NoError(t, json.Unmarshal([]byte(p.get("/api/v1/auth/me").Raw), &me))
		assert.Equal(t, ada, me["email"], name)
		assert.Equal(t, shownTerms(false), me["terms"], name)
		assert.Empty(t, me["onboarded_at"], name)
		for _, own := range []string{"id", "oidc_sub", "created_at"} {
			delete(me, own)
		}
		seen[name] = me
	}
	assert.Equal(t, seen["the provider's page"], seen["our page"])
}

// A person whose only workspace is read-only can sign in, and none of the page's requests
// changes anything in the workspace.
func TestReadOnly_SignIn(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	pool := cognitotest.New(t)
	pool.ClosedEnvironment(t.Setenv)
	w.Config.OIDCIssuerURL, w.Config.OIDCClientID = pool.URL, cognitotest.ClientID
	device := cognitotest.NewAuthenticator()
	const kari = "kari@fernwell.test"
	pool.Add(cognitotest.User{Email: kari, Confirmed: true, Passkeys: []cognitotest.Passkey{device.Passkey()}})

	w.deckSorter.sweepContained(time.Time{})
	before := w.settle(t)
	h := servePageOn(t, w.Server, pool)
	byCode, byPasskey := h.person("203.0.113.1"), h.person("203.0.113.2")
	got := byCode.enters(byCode.asks(kari, 1))
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	assert.Equal(t, kari, byCode.signedInAs())
	asked := byPasskey.post("passkey/start", map[string]any{"email": kari})
	require.Equal(t, http.StatusOK, asked.Status, asked.Raw)
	got = byPasskey.post("passkey/finish", map[string]any{"credential": device.Answer(asked.Challenge, asked.RPID)})
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	assert.Equal(t, kari, byPasskey.signedInAs())

	after := w.settle(t)
	var changed []string
	for _, table := range slices.Sorted(maps.Keys(before)) {
		if before[table] != after[table] {
			changed = append(changed, table)
		}
	}
	assert.Equal(t, []string{"audit_log", "refresh_tokens", "users"}, changed, "the account, its sessions and its log")

	db, err := storage.OpenPostgres(w.Config.DatabaseURL)
	require.NoError(t, err)
	defer db.Close()
	var signIns, inAWorkspace int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT count(*), count(*) FILTER (WHERE workspace_id <> '' OR project_id <> '') FROM audit_log WHERE resource_type = 'session'`).
		Scan(&signIns, &inAWorkspace))
	assert.Equal(t, 2, signIns)
	assert.Zero(t, inAWorkspace, "a sign-in is not in the log of a workspace")
}

// A second click sends no second code, and another address starts again.
func TestSignInNewCode(t *testing.T) {
	h := newSignInHarness(t)
	p := h.person("203.0.113.1")
	first := p.asks(ada, 1)
	got := p.post("email", map[string]any{"email": ada})
	assert.Equal(t, "code", got.Step)
	assert.Positive(t, got.ResendInSeconds)
	assert.LessOrEqual(t, got.ResendInSeconds, int(newCodeWait/time.Second))
	p.passes(newCodeWait)
	assert.Zero(t, p.status().ResendInSeconds)
	second := p.asks(ada, 2)
	if first != second {
		assert.Equal(t, errWrongCode, p.enters(first).Error, "the first code ends with the second")
	}
	code := p.asks("grace@example.com", 1)
	assert.Equal(t, http.StatusOK, p.enters(code).Status)
	assert.Equal(t, "grace@example.com", p.signedInAs())
}

func TestSignInCodeNotSent(t *testing.T) {
	h := newSignInHarness(t)
	h.srv.signInPace = 200 * time.Millisecond
	h.pool.Before = func(string, string) string { return "CodeDeliveryFailureException" }
	p := h.person("203.0.113.1")
	got := p.post("email", map[string]any{"email": ada})
	assert.Equal(t, http.StatusBadGateway, got.Status)
	assert.Equal(t, errCodeNotSent, got.Error)
	now := p.status()
	assert.Equal(t, "email", now.Step)
	assert.True(t, now.CodeNotSent, "the page shows why it is back at the address")
	assert.Equal(t, ada, now.Email, "the person does not type the address again")
	h.pool.Before = nil
	assert.Equal(t, http.StatusOK, p.enters(p.asks(ada, 1)).Status, "without a waiting time")
}

func TestSignInRefusesWhatIsNoAddress(t *testing.T) {
	h := newSignInHarness(t)
	p := h.person("203.0.113.1")
	for _, email := range []string{"", "ada", "ada@localhost", "ada@example.com, eve@example.com", "a da@example.com"} {
		for _, step := range []string{"email", "passkey/start"} {
			got := p.post(step, map[string]any{"email": email})
			assert.Equal(t, http.StatusBadRequest, got.Status, email)
		}
	}
	assert.Empty(t, h.pool.Calls())
}

// The limits hold over all server instances, and one client cannot use up the limit of an
// address.
func TestSignInLimits(t *testing.T) {
	pool := cognitotest.New(t)
	pool.ClosedEnvironment(t.Setenv)
	mr := miniredis.RunT(t)
	instances := make([]*signInHarness, 2)
	for i := range instances {
		h := newSignInHarnessOn(t, pool)
		shared, err := NewRedisSessionStore("redis://"+mr.Addr(), "")
		require.NoError(t, err)
		require.NoError(t, h.srv.SessionStore.(*MemorySessionStore).Close())
		h.srv.SessionStore = shared
		h.srv.signInLimits = signInLimits{CodesPerAddress: 4, CodesPerIP: 6, TriesPerAddress: 8, TriesPerIP: 9}
		h.srv.signInPace = 0
		instances[i] = h
	}
	n := 0
	ask := func(ip, email string) answer {
		n++
		return instances[n%2].person(ip).post("email", map[string]any{"email": email})
	}
	limited := func(t *testing.T, got answer, code string) {
		t.Helper()
		assert.Equal(t, http.StatusTooManyRequests, got.Status)
		assert.Equal(t, code, got.Error)
		assert.Positive(t, got.RetryAfter)
		assert.NotEmpty(t, got.Header.Get("Retry-After"))
	}

	t.Run("codes for an address", func(t *testing.T) {
		mr.FlushAll()
		for range 2 {
			assert.Equal(t, http.StatusOK, ask("203.0.113.1", ada).Status)
		}
		limited(t, ask("203.0.113.1", ada), errTooManyCodes)
		limited(t, ask("203.0.113.1", "Ada+news@example.com"), errTooManyCodes)
		// Another client still can, until the address has had all its codes.
		for range 2 {
			assert.Equal(t, http.StatusOK, ask("203.0.113.2", ada).Status)
		}
		limited(t, ask("203.0.113.3", ada), errTooManyCodes)
		assert.Equal(t, http.StatusOK, ask("203.0.113.3", "eve@example.com").Status)
		mr.FastForward(time.Hour + time.Second)
		assert.Equal(t, http.StatusOK, ask("203.0.113.1", ada).Status)
	})

	t.Run("codes for a client", func(t *testing.T) {
		mr.FlushAll()
		for i := range 6 {
			assert.Equal(t, http.StatusOK, ask("2001:db8::"+string(rune('1'+i)), string(rune('a'+i))+"@example.com").Status)
		}
		limited(t, ask("2001:db8::ffff", "g@example.com"), errTooManyCodes)
		assert.Equal(t, http.StatusOK, ask("2001:db8:0:1::1", "g@example.com").Status)
	})

	t.Run("tries", func(t *testing.T) {
		mr.FlushAll()
		p := instances[0].person("203.0.113.1")
		p.asks("tries@example.com", 1)
		// The browser goes from one instance to the other.
		try := func() answer {
			n++
			p.signInHarness = instances[n%2]
			return p.enters("12")
		}
		for range 4 {
			assert.Equal(t, errWrongCode, try().Error)
		}
		limited(t, try(), errTooManyTries)
	})

	t.Run("a sign-in gives an address its limits back", func(t *testing.T) {
		mr.FlushAll()
		p := instances[0].person("203.0.113.1")
		p.asks(ada, len(pool.Mails(ada))+1)
		p.enters("12")
		assert.Equal(t, http.StatusOK, p.enters(p.mailed(ada, len(pool.Mails(ada)))).Status)
		for range 2 {
			assert.Equal(t, http.StatusOK, ask("203.0.113.1", ada).Status)
		}
	})

	t.Run("without the store nothing is sent", func(t *testing.T) {
		mr.SetError("down")
		defer mr.SetError("")
		assert.Equal(t, http.StatusInternalServerError, ask("203.0.113.8", "down@example.com").Status)
		assert.Nil(t, pool.User("down@example.com"))
	})
}

// Somebody signed the address up on the provider's page with a password of their own. The
// owner's code must not give them the account.
func TestSignInReplacesAStrangersPassword(t *testing.T) {
	h := newSignInHarness(t)
	h.pool.Add(cognitotest.User{Email: ada, Password: "a stranger's"})
	p := h.person("203.0.113.1")
	got := p.enters(p.asks(ada, 1))
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	assert.Equal(t, "code", got.Step)
	assert.True(t, got.SecondCode)
	assert.Nil(t, h.account(ada))
	assert.Equal(t, http.StatusOK, p.enters(p.mailed(ada, 2)).Status)
	assert.Equal(t, ada, p.signedInAs())
	assert.Empty(t, h.pool.User(ada).Password)

	t.Run("a check that fails stops the sign-in", func(t *testing.T) {
		h.pool.Add(cognitotest.User{Email: "eve@example.com", Password: "a stranger's"})
		h.pool.Before = func(operation, _ string) string {
			if operation == "GetUserAuthFactors" {
				return "InternalErrorException"
			}
			return ""
		}
		p := h.person("203.0.113.1")
		assert.Equal(t, http.StatusInternalServerError, p.enters(p.asks("eve@example.com", 1)).Status)
		assert.Empty(t, p.signedInAs())
		assert.Nil(t, h.account("eve@example.com"))
		assert.Equal(t, "email", p.status().Step, "the code is used up")
	})
}

// callback returns the browser from the provider's page, where the person entered the
// password.
func (p *person) callback(path, email string) answer {
	p.t.Helper()
	at := p.get("/api/v1/auth/signin/password?state=" + p.state)
	require.Equal(p.t, http.StatusFound, at.Status, at.Raw)
	to, err := url.Parse(at.Header.Get("Location"))
	require.NoError(p.t, err)
	require.Equal(p.t, p.pool.URL, "http://"+to.Host)
	require.NotContains(p.t, to.RawQuery, "example.com")
	require.True(p.t, strings.HasSuffix(to.Query().Get("redirect_uri"), path), to.Query().Get("redirect_uri"))
	code := p.pool.SignInOnPage(email, to.Query().Get("nonce"))
	return p.get(path + "?" + url.Values{"code": {code}, "state": {to.Query().Get("state")}}.Encode())
}

func TestSignInWithAPassword(t *testing.T) {
	t.Run("a known person goes straight on", func(t *testing.T) {
		h := newSignInHarness(t)
		h.known(cognitotest.User{Email: ada, Password: "pw"})
		p := h.person("203.0.113.1")
		p.setCookie(returnPathCookie, "/claim/abc")
		got := p.callback(webCallback, ada)
		assert.Equal(t, http.StatusFound, got.Status)
		assert.Equal(t, "/claim/abc", got.Header.Get("Location"))
		assert.Equal(t, ada, p.signedInAs())
		assert.Empty(t, h.pool.Mails(ada))
	})

	// The stranger confirmed nothing, but a code of the owner that was entered while the
	// provider failed did. The stranger's password then works on the provider's page.
	t.Run("a new one proves the mailbox, and keeps the password", func(t *testing.T) {
		h := newSignInHarness(t)
		h.pool.Add(cognitotest.User{Email: ada, Password: "pw", Confirmed: true})
		p := h.person("203.0.113.1")
		got := p.callback(webCallback, ada)
		assert.Equal(t, http.StatusFound, got.Status)
		assert.Equal(t, "/signin", got.Header.Get("Location"))
		assert.Empty(t, p.signedInAs())
		assert.Nil(t, h.account(ada))
		now := p.status()
		assert.Equal(t, "code", now.Step)
		assert.Equal(t, ada, now.Email)
		assert.Equal(t, http.StatusOK, p.enters(p.mailed(ada, 1)).Status)
		assert.Equal(t, ada, p.signedInAs())
		assert.Equal(t, "pw", h.pool.User(ada).Password)
		assert.Len(t, h.pool.Mails(ada), 1)
	})

	// The proof belongs to the account at the provider, not to the address in the form.
	t.Run("a proof does not cover another address", func(t *testing.T) {
		h := newSignInHarness(t)
		h.pool.Add(cognitotest.User{Email: "eve@example.com", Password: "pw", Confirmed: true})
		h.pool.Add(cognitotest.User{Email: ada, Password: "pw"})
		p := h.person("203.0.113.1")
		p.callback(webCallback, "eve@example.com")
		assert.True(t, p.enters(p.asks(ada, 1)).SecondCode, "the password of this one is not proven")
	})

	t.Run("a browser with no pending sign-in", func(t *testing.T) {
		h := newSignInHarness(t)
		p := h.person("203.0.113.1")
		assert.Equal(t, http.StatusBadRequest, p.get("/api/v1/auth/signin/password?state="+newSignInState()).Status)
	})
}

func TestSignInWithAPasskey(t *testing.T) {
	h := newSignInHarness(t)
	device := cognitotest.NewAuthenticator()
	h.known(cognitotest.User{Email: ada, Passkeys: []cognitotest.Passkey{device.Passkey()}})
	p := h.person("203.0.113.1")
	finish := func(p *person, a *cognitotest.Authenticator, challenge, rpID string) answer {
		return p.post("passkey/finish", map[string]any{"credential": a.Answer(challenge, rpID)})
	}

	asked := p.post("passkey/start", map[string]any{"email": ada})
	require.Equal(t, http.StatusOK, asked.Status, asked.Raw)
	assert.Equal(t, cognitotest.RPID, asked.RPID)
	assert.Nil(t, asked.Credentials)
	assert.NotContains(t, asked.Raw, device.ID)

	got := finish(p, cognitotest.NewAuthenticator(), asked.Challenge, asked.RPID)
	assert.Equal(t, http.StatusUnprocessableEntity, got.Status)
	assert.Equal(t, errPasskeyFailed, got.Error)
	assert.Equal(t, errSignInEnded, finish(p, device, asked.Challenge, asked.RPID).Error, "a challenge is good for one answer")

	asked = p.post("passkey/start", map[string]any{"email": ada})
	assert.Equal(t, errSignInEnded, finish(h.person("203.0.113.2"), device, asked.Challenge, asked.RPID).Error, "and for one browser")
	got = finish(p, device, asked.Challenge, asked.RPID)
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	assert.Equal(t, "/", got.Next)
	assert.Equal(t, ada, p.signedInAs())
	assert.Empty(t, h.pool.Mails(ada))

	// Without a passkey the person goes on with a code, in the same browser.
	p = h.person("203.0.113.1")
	asked = p.post("passkey/start", map[string]any{"email": "eve@example.com"})
	assert.Equal(t, errPasskeyFailed, finish(p, device, asked.Challenge, asked.RPID).Error)
	assert.Equal(t, http.StatusOK, p.enters(p.asks("eve@example.com", 1)).Status)
}

// Somebody's own passkey gives the address of somebody else no new codes and tries.
func TestSignInWithAPasskeyForgivesOnlyItsAddress(t *testing.T) {
	h := newSignInHarness(t)
	h.srv.signInLimits = signInLimits{CodesPerAddress: 4, CodesPerIP: 100, TriesPerAddress: 4, TriesPerIP: 100}
	const eve, ip = "eve@example.com", "203.0.113.1"
	device := cognitotest.NewAuthenticator()
	h.known(cognitotest.User{Email: eve, Passkeys: []cognitotest.Passkey{device.Passkey()}})

	// One client uses up its codes and its tries for an address.
	waiting, p := h.person(ip), h.person(ip)
	code := waiting.asks(ada, 1)
	p.asks(ada, 2)
	for range 2 {
		require.Equal(t, errWrongCode, p.enters("12").Error)
	}
	usedUp := func(when string) {
		t.Helper()
		assert.Equal(t, errTooManyCodes, h.person(ip).post("email", map[string]any{"email": ada}).Error, when)
		assert.Equal(t, errTooManyTries, waiting.enters(wrong(code)).Error, when)
	}
	usedUp("before")
	asked := p.post("passkey/start", map[string]any{"email": eve})
	got := p.post("passkey/finish", map[string]any{"credential": device.Answer(asked.Challenge, asked.RPID)})
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	require.Equal(t, eve, p.signedInAs())
	usedUp("after the sign-in of another address")
}

// A passkey for another address ends what was asked for the earlier one.
func TestSignInPasskeyAndCodeInOneBrowser(t *testing.T) {
	h := newSignInHarness(t)
	h.known(cognitotest.User{Email: ada})
	p := h.person("203.0.113.1")
	entry := func() *signInEntry {
		got, err := sessionGet[signInEntry](t.Context(), h.srv.SessionStore, prefixSignIn, p.key())
		require.NoError(t, err)
		return got
	}

	code := p.asks(ada, 1)
	p.post("passkey/start", map[string]any{"email": " Ada@example.com "})
	assert.Equal(t, http.StatusOK, p.enters(code).Status, "the code for the same address still works")
	assert.Equal(t, ada, p.signedInAs())

	p = h.person("203.0.113.2")
	h.pool.Add(cognitotest.User{Email: "grace@example.com", Password: "pw", Confirmed: true})
	p.callback(webCallback, "grace@example.com")
	code = p.mailed("grace@example.com", 1)
	require.NotNil(t, entry().Proven)
	p.post("passkey/start", map[string]any{"email": ada})
	assert.Nil(t, entry().Proven)
	assert.Nil(t, entry().Code)
	assert.Equal(t, errSignInEnded, p.enters(code).Error)
	assert.Empty(t, p.signedInAs())
}

// A passkey of an account that Bowrain has not seen proves the mailbox first.
func TestSignInWithAPasskeyOfAnUnknownAccount(t *testing.T) {
	h := newSignInHarness(t)
	device := cognitotest.NewAuthenticator()
	h.pool.Add(cognitotest.User{Email: ada, Confirmed: true, Password: "pw", Passkeys: []cognitotest.Passkey{device.Passkey()}})
	p := h.person("203.0.113.1")
	asked := p.post("passkey/start", map[string]any{"email": ada})
	got := p.post("passkey/finish", map[string]any{"credential": device.Answer(asked.Challenge, asked.RPID)})
	assert.Equal(t, "code", got.Step)
	assert.Empty(t, p.signedInAs())
	assert.Equal(t, http.StatusOK, p.enters(p.mailed(ada, 1)).Status)
	assert.Equal(t, ada, p.signedInAs())
	assert.Len(t, h.pool.User(ada).Passkeys, 1)
}

// An app opens the page, and gets a one-time code for the person who signed in.
func TestSignInOfAnApp(t *testing.T) {
	login := func(p *person, more url.Values) {
		q := url.Values{
			"redirect_uri": {codeTestRedirect}, "code_challenge": {venueauth.ComputeCodeChallenge(codeTestVerifier)},
			"code_challenge_method": {"S256"},
		}
		maps.Copy(q, more)
		at := p.get("/api/v1/auth/desktop/login?" + q.Encode())
		require.Equal(p.t, http.StatusFound, at.Status, at.Raw)
		to, err := url.Parse(at.Header.Get("Location"))
		require.NoError(p.t, err)
		require.Equal(p.t, "/signin", to.Path)
		p.state = to.Query().Get("state")
		require.NotEmpty(p.t, p.state)
	}
	codeMode := url.Values{"response_mode": {"code"}, "state": {"client-state"}}

	for name, signIn := range map[string]func(p *person) string{
		"with a code by email": func(p *person) string {
			got := p.enters(p.asks(ada, 1))
			require.Equal(p.t, http.StatusOK, got.Status, got.Raw)
			require.Equal(p.t, flowDesktop, got.Flow)
			return got.Next
		},
		"with a password": func(p *person) string {
			return p.callback(desktopCallback, ada).Header.Get("Location")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSignInHarness(t)
			account := h.known(cognitotest.User{Email: ada, Password: "pw"})
			p := h.person("203.0.113.1")
			login(p, codeMode)
			assert.Equal(t, flowDesktop, p.status().Flow)
			next, err := url.Parse(signIn(p))
			require.NoError(t, err)
			assert.Equal(t, "bowrain", next.Scheme)
			assert.Equal(t, "client-state", next.Query().Get("state"))
			assert.Empty(t, next.Query().Get("token"))
			assert.Empty(t, p.signedInAs(), "the browser itself is not signed in")
			tokens := redeem(t, h.srv, next.Query().Get("code"), codeTestVerifier, codeTestRedirect)
			assert.Equal(t, http.StatusOK, tokens.Code, tokens.Body.String())
			assert.Equal(t, h.pool.User(ada).Sub, account.OIDCSub)
		})
	}

	t.Run("a new person gets no offer of a passkey there", func(t *testing.T) {
		h := newSignInHarness(t)
		p := h.person("203.0.113.1")
		login(p, codeMode)
		got := p.enters(p.asks(ada, 1))
		assert.True(t, strings.HasPrefix(got.Next, codeTestRedirect), got.Next)
		_, err := h.srv.elevatedCognitoAccessToken(t.Context(), h.account(ada).ID)
		assert.ErrorIs(t, err, errElevationRequired)
	})

	t.Run("a password that is new to Bowrain stays in the flow", func(t *testing.T) {
		h := newSignInHarness(t)
		h.pool.Add(cognitotest.User{Email: ada, Password: "pw", Confirmed: true})
		p := h.person("203.0.113.1")
		login(p, codeMode)
		to, err := url.Parse(p.callback(desktopCallback, ada).Header.Get("Location"))
		require.NoError(t, err)
		p.state = to.Query().Get("state")
		got := p.enters(p.mailed(ada, 1))
		assert.True(t, strings.HasPrefix(got.Next, codeTestRedirect), got.Next)
	})

	// A page that starts a flow in the background must not change what an open page does.
	t.Run("two flows in one browser stay apart", func(t *testing.T) {
		h := newSignInHarness(t)
		p := h.person("203.0.113.1")
		code := p.asks(ada, 1)
		app := *p
		login(&app, codeMode)
		assert.Equal(t, "email", app.status().Step)
		got := p.enters(code)
		assert.Equal(t, flowWeb, got.Flow)
		assert.Equal(t, ada, p.signedInAs())
	})

	t.Run("an old release gets its tokens", func(t *testing.T) {
		h := newSignInHarness(t)
		p := h.person("203.0.113.1")
		login(p, url.Values{"redirect_uri": {"http://127.0.0.1:1234/callback"}})
		next, err := url.Parse(p.enters(p.asks(ada, 1)).Next)
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1:1234", next.Host)
		assert.NotEmpty(t, next.Query().Get("token"))
		assert.Equal(t, ada, next.Query().Get("user"))
	})
}

func TestSignInOfADevice(t *testing.T) {
	h := newSignInHarness(t)
	seedPendingDevice(t, h.srv, "device-1", "1111-2222")
	p := h.person("203.0.113.1")
	at := p.get("/api/v1/auth/device/verify?user_code=1111-2222")
	require.Equal(t, http.StatusFound, at.Status, at.Raw)
	to, err := url.Parse(at.Header.Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/signin", to.Path)
	assert.NotContains(t, to.String(), "1111")
	p.state = to.Query().Get("state")

	now := p.status()
	assert.Equal(t, flowDevice, now.Flow)
	assert.Equal(t, "1111-2222", now.UserCode, "the person compares it with the device")
	got := p.enters(p.asks(ada, 1))
	assert.Equal(t, "/device/authorized", got.Next)
	assert.Empty(t, p.signedInAs(), "the browser itself is not signed in")
	device, err := sessionGet[deviceCodeEntry](t.Context(), h.srv.SessionStore, prefixDeviceCode, "device-1")
	require.NoError(t, err)
	assert.True(t, device.Authorized)
	assert.Equal(t, ada, device.UserEmail)
	assert.Equal(t, h.pool.User(ada).Sub, device.OIDCSub)

	t.Run("one that gave up", func(t *testing.T) {
		seedPendingDevice(t, h.srv, "device-2", "3333-4444")
		p := h.person("203.0.113.1")
		to, err := url.Parse(p.get("/api/v1/auth/device/verify?user_code=3333-4444").Header.Get("Location"))
		require.NoError(t, err)
		p.state = to.Query().Get("state")
		code := p.asks("eve@example.com", 1)
		require.NoError(t, sessionDelete(t.Context(), h.srv.SessionStore, prefixDeviceCode, "device-2"))
		got := p.enters(code)
		assert.Equal(t, http.StatusBadRequest, got.Status)
		assert.Equal(t, deviceCodeExpired, got.Error)
	})
}

func TestSignInRequestsNeedTheHeaderAndAState(t *testing.T) {
	h := newSignInHarness(t)
	p := h.person("203.0.113.1")
	p.asks(ada, 1)
	calls := len(h.pool.Calls())
	for _, step := range []string{"email", "code", "passkey/start", "passkey/finish"} {
		got := p.do(http.MethodPost, "/api/v1/auth/signin/"+step, map[string]any{"email": "eve@example.com", "code": "1"}, nil)
		assert.Equal(t, http.StatusForbidden, got.Status, step)
	}
	for _, state := range []string{"x", "s" + strings.Repeat("a", 32), "a:b", strings.Repeat("a", 32)} {
		p.state = state
		got := p.post("email", map[string]any{"email": "eve@example.com"})
		assert.Equal(t, http.StatusConflict, got.Status, state)
		assert.Equal(t, errSignInEnded, got.Error, state)
	}
	assert.Len(t, h.pool.Calls(), calls)
}

func TestSignInCookie(t *testing.T) {
	h := newSignInHarness(t)
	p := h.person("203.0.113.1")
	got := p.do(http.MethodPost, "/api/v1/auth/signin/email", map[string]any{"email": ada},
		map[string]string{csrfHeaderName: "1", "X-Forwarded-Proto": "https"})
	require.Equal(t, http.StatusOK, got.Status, got.Raw)
	set, err := http.ParseSetCookie(got.Header.Get("Set-Cookie"))
	require.NoError(t, err)
	assert.Equal(t, "__Host-bowrain_signin", set.Name)
	assert.Equal(t, "/", set.Path)
	assert.Empty(t, set.Domain)
	assert.True(t, set.HttpOnly)
	assert.True(t, set.Secure)
	assert.Equal(t, http.SameSiteLaxMode, set.SameSite)
	assert.Equal(t, 600, set.MaxAge)
	assert.Regexp(t, browserIDPattern, set.Value)
	assert.Equal(t, "no-store", got.Header.Get("Cache-Control"))
	assert.NotContains(t, got.Raw, set.Value)

	// The session of the provider is sealed in the store, and never sent.
	p.mailed(ada, 1)
	entry, err := sessionGet[signInEntry](t.Context(), h.srv.SessionStore, prefixSignIn, set.Value+":")
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		outcome, err := sessionGet[codeOutcome](t.Context(), h.srv.SessionStore, prefixSignInCode, entry.Code.ID)
		return err == nil && crypto.Sealed(outcome.Sealed)
	}, 5*time.Second, 5*time.Millisecond)
}

// otherTokens signs people in with an ID token of the test's own.
type otherTokens struct {
	auth.EmailSignIn
	id string
}

func (o otherTokens) CheckCode(ctx context.Context, email string, sent *auth.EmailCode, code string) (*auth.EmailCodeResult, error) {
	result, err := o.EmailSignIn.CheckCode(ctx, email, sent, code)
	if err == nil && result.Tokens != nil {
		result.Tokens.ID = o.id
	}
	return result, err
}

func TestSignInVerifiesTheToken(t *testing.T) {
	now := time.Now()
	for name, claims := range map[string]map[string]any{
		"another client":         {"aud": "another-client"},
		"another issuer":         {"iss": "https://issuer.example"},
		"an expired token":       {"exp": now.Add(-time.Hour).Unix()},
		"an unverified address":  {"email_verified": false},
		"somebody else's token":  {"email": "eve@example.com"},
		"no address":             {"email": ""},
		"an access token's form": {"aud": nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSignInHarness(t)
			// The setting for other providers does not weaken this page.
			h.srv.Config.AllowUnverifiedEmail = true
			all := map[string]any{
				"iss": h.pool.URL, "aud": cognitotest.ClientID, "sub": "s", "email": ada, "email_verified": true,
				"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
			}
			maps.Copy(all, claims)
			h.srv.EmailSignIn = otherTokens{h.srv.EmailSignIn, h.pool.Sign(all)}
			p := h.person("203.0.113.1")
			got := p.enters(p.asks(ada, 1))
			assert.GreaterOrEqual(t, got.Status, 400)
			assert.Empty(t, p.signedInAs())
			assert.Nil(t, h.account(ada))
		})
	}
}

// The log and the addresses that the browser opens hold no email address, no code, no
// token and no session.
func TestSignInLeavesNoSecretBehind(t *testing.T) {
	log := &logBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	h := newSignInHarness(t)
	h.pool.Add(cognitotest.User{Email: ada, Password: "a stranger's"})
	h.pool.Add(cognitotest.User{Email: "disabled@example.com", Confirmed: true, Disabled: true})
	p := h.person("203.0.113.1")
	first := p.asks(ada, 1)
	id := p.cookie(signInCookieName)
	p.enters(wrong(first))
	p.enters(first)
	second := p.mailed(ada, 2)
	got := p.enters(second)
	require.Equal(t, http.StatusOK, got.Status)
	p.post("email", map[string]any{"email": "disabled@example.com"})
	h.pool.Before = func(string, string) string { return "InternalErrorException" }
	p.post("email", map[string]any{"email": "ada@other.example"})
	p.post("passkey/start", map[string]any{"email": "ada@other.example"})
	assert.Eventually(t, func() bool { return strings.Contains(log.String(), "a sign-in code was not sent") }, 5*time.Second, 5*time.Millisecond)

	for what, secret := range map[string]string{
		"an address": "ada@", "another address": "disabled@", "a code": first, "the second code": second,
		"the browser's id": id, "a token": "access-", "an id token": "eyJ",
	} {
		assert.NotContains(t, log.String(), secret, what)
		assert.NotContains(t, got.Next, secret, what)
	}
}

// Without the page, the server keeps the provider's.
func TestSignInPageOff(t *testing.T) {
	h := newSignInHarness(t)
	h.srv.EmailSignIn = nil
	h.pool.Add(cognitotest.User{Email: ada, Password: "pw", Confirmed: true})
	p := h.person("203.0.113.1")
	at := p.get("/api/v1/auth/login")
	to, err := url.Parse(at.Header.Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/oauth2/authorize", to.Path)
	got := p.status()
	assert.Equal(t, http.StatusNotFound, got.Status)
	assert.Equal(t, errSignInOff, got.Error)
	assert.Equal(t, http.StatusNotFound, p.post("email", map[string]any{"email": ada}).Status)

	code := h.pool.SignInOnPage(ada, to.Query().Get("nonce"))
	back := p.get(webCallback + "?" + url.Values{"code": {code}, "state": {to.Query().Get("state")}}.Encode())
	assert.Equal(t, "/", back.Header.Get("Location"))
	assert.Equal(t, ada, p.signedInAs())
}

// The address of a person who signed up with capitals finds the same account.
func TestSignInFindsAnAddressWithCapitals(t *testing.T) {
	h := newSignInHarness(t)
	account := &platauth.User{Email: "Ada@Example.com", Name: "Ada", OIDCIssuer: h.pool.URL, OIDCSub: "sub-of-before"}
	require.NoError(t, h.srv.AuthStore.CreateUser(t.Context(), account))
	p := h.person("203.0.113.1")
	got := p.enters(p.asks(ada, 1))
	assert.Equal(t, "/", got.Next, "no new account")
	assert.Equal(t, "Ada@Example.com", p.signedInAs())

	// Two accounts that differ only in capitals: neither is preferred.
	for _, email := range []string{"Eve@example.com", "EVE@example.com"} {
		require.NoError(t, h.srv.AuthStore.CreateUser(t.Context(), &platauth.User{Email: email}))
	}
	assert.Nil(t, h.account("eve@example.com"))
	assert.NotNil(t, h.account("EVE@example.com"))
}

func TestInitSignInPage(t *testing.T) {
	pool := cognitotest.New(t)
	pool.ClosedEnvironment(t.Setenv)
	complete := func() ServerConfig {
		cfg := DefaultConfig()
		cfg.JWTSecret = "test-secret"
		cfg.AuthProvider = AuthProviderCognito
		cfg.OIDCIssuerURL = "https://cognito-idp.eu-north-1.amazonaws.com/eu-north-1_test"
		cfg.OIDCClientID, cfg.OIDCClientSecret = "client", "secret"
		cfg.SecretsKey = "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="
		cfg.SignInPage = true
		return cfg
	}
	for name, tt := range map[string]struct {
		change func(*ServerConfig)
		on     bool
	}{
		"complete":                {func(*ServerConfig) {}, true},
		"not asked for":           {func(c *ServerConfig) { c.SignInPage = false }, false},
		"another provider":        {func(c *ServerConfig) { c.AuthProvider = AuthProviderKeycloak }, false},
		"no key for the sessions": {func(c *ServerConfig) { c.SecretsKey = "" }, false},
		"no client secret":        {func(c *ServerConfig) { c.OIDCClientSecret = "" }, false},
		"no pool":                 {func(c *ServerConfig) { c.OIDCIssuerURL = "https://issuer.example" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := complete()
			tt.change(&cfg)
			srv := shutdownOnCleanup(t, NewServer(cfg))
			assert.Equal(t, tt.on, srv.EmailSignIn != nil)
		})
	}
}

func TestMailboxAndNetworkOfALimit(t *testing.T) {
	assert.Equal(t, "ada@example.com", mailboxOf(" Ada@Example.com "))
	for address, mailbox := range map[string]string{
		"ada+news@example.com":     "ada@example.com",
		"a.d.a@example.com":        "a.d.a@example.com",
		"a.d.a+x@gmail.com":        "ada@gmail.com",
		"a.da@googlemail.com":      "ada@gmail.com",
		"ada@mail.gmail.com.local": "ada@mail.gmail.com.local",
	} {
		assert.Equal(t, mailbox, mailboxOf(address))
	}
	for ip, network := range map[string]string{
		"203.0.113.7": "203.0.113.7", "::ffff:203.0.113.7": "203.0.113.7",
		"2001:db8:1:2:3::4": "2001:db8:1:2::/64", "": "",
	} {
		assert.Equal(t, network, networkOf(ip))
	}
}
