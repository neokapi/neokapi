package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// Our own sign-in page, for an identity provider that lets a server sign people in
// (auth.EmailSignIn). One page is for new and for known addresses:
//
//	GET  /api/v1/auth/signin           what the page shows
//	POST /api/v1/auth/signin/email     {email}       mail a code
//	POST /api/v1/auth/signin/code      {code}        sign in with it
//	POST /api/v1/auth/signin/passkey/start  {email}  what the browser asks a passkey for
//	POST /api/v1/auth/signin/passkey/finish {credential}
//	GET  /api/v1/auth/signin/password  the provider's own page
//
// The pending sign-in stays on the server, under a random id in a cookie. So a code works
// only in the browser that asked for it, and the page never gets the provider's session.
//
// No answer shows whether an address has an account. The requests that could show it take
// the same time in both cases, see holdUntil.

const (
	// signInPath is the page in the web app.
	signInPath = "/signin"
	// passkeyOfferPath is the page that offers a passkey after the first sign-in.
	passkeyOfferPath = "/signin/passkey"

	signInCookieName = "bowrain_signin"
	// signInCookieNameSecure is the name over https. Browsers accept it only from this
	// host itself, so a page on a sibling host cannot plant an id of its own.
	signInCookieNameSecure = "__Host-" + signInCookieName

	// signInTTL is how long a pending sign-in lasts after the last code was asked for.
	signInTTL = authStateTTL
	// newCodeWait is how long a person waits before they can ask for another code.
	newCodeWait = 30 * time.Second
	// maxCodeTries is how many codes can be tried against one that was sent.
	maxCodeTries = 5
	// sendTimeout bounds the requests to the provider that send a code.
	sendTimeout = 30 * time.Second
	// defaultSignInPace is the step to which the answers are timed.
	defaultSignInPace = 500 * time.Millisecond
	// defaultCodeValidity is Cognito's own default for the session of a code.
	defaultCodeValidity = 3 * time.Minute
)

// The flows a sign-in can belong to.
const (
	flowWeb     = "web"
	flowDesktop = "desktop"
	flowDevice  = "device"
)

// What the page is told when a step fails. The sentences are in the apierror package.
const (
	errSignInOff     = "sign_in_page_off"
	errSignInEnded   = "sign_in_ended"
	errWrongCode     = "wrong_code"
	errCodeExpired   = "code_expired"
	errWrongCodes    = "too_many_wrong_codes"
	errTooManyCodes  = "too_many_codes"
	errTooManyTries  = "too_many_tries"
	errCodeNotSent   = "code_not_sent"
	errPasskeyFailed = "passkey_rejected"
	errInvalidEmail  = "invalid email address"
)

// signInEntry is a pending sign-in on our page.
type signInEntry struct {
	Flow string `json:"flow"`
	// Desktop is the request of an app, in flowDesktop.
	Desktop *desktopAuthEntry `json:"desktop,omitempty"`
	// DeviceCode is the pending device, and UserCode what the device shows, in flowDevice.
	DeviceCode string `json:"device_code,omitempty"`
	UserCode   string `json:"user_code,omitempty"`

	Email string `json:"email,omitempty"`
	// Code is the code that was asked for last.
	Code *askedCode `json:"code,omitempty"`
	// Passkey is the passkey that was asked for last.
	Passkey *askedPasskey `json:"passkey,omitempty"`
	// Proven is a sign-in that the person finished on the provider's page or with a
	// passkey, and that waits for the code. See askForMailbox.
	Proven *provenSignIn `json:"proven,omitempty"`
}

// askedCode is a code that was asked for. What became of it is stored under ID.
type askedCode struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// Second is set for a code that follows a right one.
	Second bool `json:"second,omitempty"`
}

type askedPasskey struct {
	Email string `json:"email"`
	// Session is the provider's session, sealed. It is empty when the address has no
	// passkey.
	Session string `json:"session,omitempty"`
}

type provenSignIn struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// codeOutcome is what became of a code: it was sent, or not.
type codeOutcome struct {
	Failed bool `json:"failed,omitempty"`
	// Sealed is the auth.EmailCode.
	Sealed string `json:"sealed,omitempty"`
}

// signInStatus is what the page shows.
type signInStatus struct {
	// Step is "email" or "code".
	Step string `json:"step"`
	Flow string `json:"flow"`
	// Email is the address that this browser entered.
	Email string `json:"email,omitempty"`
	// UserCode is the code that the device shows, for the person to compare.
	UserCode string `json:"user_code,omitempty"`
	// CodeNotSent is set when the last code did not go out.
	CodeNotSent bool `json:"code_not_sent,omitempty"`
	// ResendInSeconds is the time until the person can ask for another code.
	ResendInSeconds int `json:"resend_in_seconds"`
	// SecondCode is set when a code was right and the provider needs one more.
	SecondCode bool `json:"second_code,omitempty"`
	// Passkeys is set when people can have passkeys here.
	Passkeys bool `json:"passkeys"`
}

// signInNext is where the browser goes after a sign-in.
type signInNext struct {
	Next string `json:"next"`
	Flow string `json:"flow"`
}

// initSignInPage sets up our own sign-in page with Cognito.
func (s *Server) initSignInPage(cfg ServerConfig) {
	if !cfg.SignInPage {
		return
	}
	off := func(why any) {
		slog.Warn("the sign-in page is off: people sign in on the provider's page", "reason", why)
	}
	if cfg.AuthProvider != AuthProviderCognito {
		off("the identity provider does not support it")
		return
	}
	if !s.secretsCipher.Enabled() {
		off("BOWRAIN_SECRETS_KEY is not set")
		return
	}
	pool, err := auth.CognitoPoolFromIssuer(cfg.OIDCIssuerURL)
	if err != nil {
		off(err)
		return
	}
	client, err := auth.NewCognitoEmailSignIn(context.Background(), pool, cfg.OIDCClientID, cfg.OIDCClientSecret)
	if err != nil {
		off(err)
		return
	}
	s.EmailSignIn = client
}

// signInPageOn reports whether people sign in on our own page.
func (s *Server) signInPageOn() bool {
	return s.EmailSignIn != nil && s.SessionStore != nil && s.Services != nil && s.Services.Auth != nil
}

func (s *Server) codeValidity() time.Duration {
	if s.Config.SignInCodeValidity > 0 {
		return s.Config.SignInCodeValidity
	}
	return defaultCodeValidity
}

// --- The pending sign-in ---

// signInKey is the place of a pending sign-in: the browser's id, and the state in the
// page's address. The web sign-in has no state, so its page has one address. The other
// flows have one each, so that a link that starts one cannot change what an open page
// signs in to.
type signInKey struct{ browser, state string }

func (k signInKey) String() string { return k.browser + ":" + k.state }

var (
	browserIDPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	signInStatePattern = regexp.MustCompile(`^(s[0-9a-f]{32})?$`)
)

// newSignInState begins with a letter, because the web app's router reads a value that
// looks like a number as one.
func newSignInState() string { return "s" + randomHex(16) }

func (s *Server) signInCookie(c *echo.Context) string {
	if s.cookieSecure(c) {
		return signInCookieNameSecure
	}
	return signInCookieName
}

// browserID returns the id in the browser's cookie, or "".
func (s *Server) browserID(c *echo.Context) string {
	cookie, err := c.Cookie(s.signInCookie(c))
	if err != nil || !browserIDPattern.MatchString(cookie.Value) {
		return ""
	}
	return cookie.Value
}

func (s *Server) setBrowserID(c *echo.Context, id string, maxAge int) {
	c.SetCookie(&http.Cookie{
		Name: s.signInCookie(c), Value: id, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.cookieSecure(c), SameSite: http.SameSiteLaxMode,
	})
}

// dropBrowserID removes the cookie, when a sign-in is over.
func (s *Server) dropBrowserID(c *echo.Context) { s.setBrowserID(c, "", -1) }

// readSignIn returns the pending sign-in of this browser. The web sign-in starts with the
// first request that stores something, so without an entry it is a new one. Another flow
// without an entry has ended.
func (s *Server) readSignIn(c *echo.Context, state string) (signInKey, *signInEntry, error) {
	key := signInKey{browser: s.browserID(c), state: state}
	if !signInStatePattern.MatchString(state) {
		return key, nil, ErrSessionNotFound
	}
	if key.browser != "" {
		entry, err := sessionGet[signInEntry](c.Request().Context(), s.SessionStore, prefixSignIn, key.String())
		if err == nil || !errors.Is(err, ErrSessionNotFound) {
			return key, entry, err
		}
	}
	if state != "" {
		return key, nil, ErrSessionNotFound
	}
	return key, &signInEntry{Flow: flowWeb}, nil
}

// keepSignIn stores a pending sign-in, and gives the browser its id.
func (s *Server) keepSignIn(c *echo.Context, key signInKey, entry *signInEntry) (signInKey, error) {
	if key.browser == "" {
		key.browser = randomHex(32)
	}
	if err := sessionSet(c.Request().Context(), s.SessionStore, prefixSignIn, key.String(), entry, signInTTL); err != nil {
		return key, fmt.Errorf("store the pending sign-in: %w", err)
	}
	s.setBrowserID(c, key.browser, int(signInTTL/time.Second))
	return key, nil
}

// takeSignIn removes the pending sign-in. Of two requests that take the same one, only
// the first gets true.
func (s *Server) takeSignIn(ctx context.Context, key signInKey, entry *signInEntry) (bool, error) {
	_, err := s.SessionStore.Take(ctx, prefixSignIn+key.String())
	if errors.Is(err, ErrSessionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("end the pending sign-in: %w", err)
	}
	if entry.Code != nil {
		_ = sessionDelete(ctx, s.SessionStore, prefixSignInCode, entry.Code.ID)
	}
	return true, nil
}

// openSignInPage sends the browser to our page for the sign-in of an app or a device.
func (s *Server) openSignInPage(c *echo.Context, entry *signInEntry) error {
	key, err := s.keepSignIn(c, signInKey{browser: s.browserID(c), state: newSignInState()}, entry)
	if err != nil {
		return serverErr(c, err)
	}
	return c.Redirect(http.StatusFound, signInPageAt(key))
}

func signInPageAt(key signInKey) string {
	if key.state == "" {
		return signInPath
	}
	return signInPath + "?state=" + key.state
}

// statusOf returns what the page shows for an entry.
func (s *Server) statusOf(ctx context.Context, entry *signInEntry) signInStatus {
	out := signInStatus{
		Step: "email", Flow: entry.Flow, Email: entry.Email, UserCode: entry.UserCode, Passkeys: s.CredentialManager != nil,
	}
	switch {
	case entry.Code == nil:
	case s.codeFailed(ctx, entry.Code):
		out.CodeNotSent = true
	default:
		out.Step = "code"
		out.ResendInSeconds = inSeconds(time.Until(entry.Code.At.Add(newCodeWait)))
		out.SecondCode = entry.Code.Second
	}
	return out
}

// --- Sending a code ---

// sendCode asks the provider for a code in the background, because the time it takes
// depends on whether the address has an account. The outcome is stored for the request
// that tries the code.
func (s *Server) sendCode(ctx context.Context, email string, code *askedCode) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	s.actions.Go(func() {
		defer cancel()
		err := observe.Contain(ctx, "sign-in code", func() error {
			sent, err := s.EmailSignIn.SendCode(ctx, email)
			if err != nil {
				return err
			}
			return s.keepCode(ctx, code, sent)
		})
		if err != nil {
			slog.ErrorContext(ctx, "a sign-in code was not sent", "error", err)
			_ = sessionSet(ctx, s.SessionStore, prefixSignInCode, code.ID, &codeOutcome{Failed: true}, signInTTL)
		}
	})
}

// keepCode stores a code that was sent, sealed: its session signs the person in.
func (s *Server) keepCode(ctx context.Context, code *askedCode, sent *auth.EmailCode) error {
	raw, err := json.Marshal(sent)
	if err != nil {
		return err
	}
	sealed, err := s.secretsCipher.Seal(string(raw))
	if err != nil {
		return fmt.Errorf("seal the session of a code: %w", err)
	}
	if err := sessionSet(ctx, s.SessionStore, prefixSignInCode, code.ID, &codeOutcome{Sealed: sealed}, signInTTL); err != nil {
		return fmt.Errorf("store the session of a code: %w", err)
	}
	return nil
}

func (s *Server) codeFailed(ctx context.Context, code *askedCode) bool {
	outcome, err := sessionGet[codeOutcome](ctx, s.SessionStore, prefixSignInCode, code.ID)
	return err == nil && outcome.Failed
}

// sentCode returns the code that was sent, or nil when none was. A request that comes
// before the provider has answered waits for it.
func (s *Server) sentCode(ctx context.Context, code *askedCode) (*auth.EmailCode, error) {
	var outcome *codeOutcome
	var err error
	for deadline := time.Now().Add(3 * time.Second); ; {
		outcome, err = sessionGet[codeOutcome](ctx, s.SessionStore, prefixSignInCode, code.ID)
		if !errors.Is(err, ErrSessionNotFound) || time.Now().After(deadline) || !pause(ctx, 100*time.Millisecond) {
			break
		}
	}
	if errors.Is(err, ErrSessionNotFound) || (err == nil && outcome.Failed) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the session of a code: %w", err)
	}
	raw, err := s.secretsCipher.Open(outcome.Sealed)
	if err != nil {
		return nil, fmt.Errorf("open the session of a code: %w", err)
	}
	var sent auth.EmailCode
	if err := json.Unmarshal([]byte(raw), &sent); err != nil {
		return nil, fmt.Errorf("read the session of a code: %w", err)
	}
	return &sent, nil
}

// pause waits, and returns false when the request ends first.
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// holdUntil waits for the next full step of the pace since a request started, and at
// least for steps of them. The provider takes longer for some addresses than for others,
// and an answer that waits for a full step does not show that.
func (s *Server) holdUntil(ctx context.Context, started time.Time, steps int) {
	pace := s.signInPace
	if pace <= 0 {
		return
	}
	full := max(time.Duration(steps), (time.Since(started)+pace-1)/pace)
	pause(ctx, time.Until(started.Add(full*pace)))
}

// --- The endpoints ---

// signInRequest is the body of the page's requests.
type signInRequest struct {
	State      string          `json:"state"`
	Email      string          `json:"email"`
	Code       string          `json:"code"`
	Credential json.RawMessage `json:"credential"`
}

// signInStep wraps the handlers of the page's requests. They change something for the
// browser of the cookie, so they need the header that a page of another site cannot send.
func (s *Server) signInStep(step func(c *echo.Context, req *signInRequest, key signInKey, entry *signInEntry) error) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		if !s.signInPageOn() {
			return apiErr(c, http.StatusNotFound, errSignInOff)
		}
		if err := enforceCSRFForCookie(c); err != nil {
			return err
		}
		var req signInRequest
		if c.Request().Method == http.MethodGet {
			req.State = c.QueryParam("state")
		} else if err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 16<<10)).Decode(&req); err != nil {
			return apiErr(c, http.StatusBadRequest, "invalid request body")
		}
		key, entry, err := s.readSignIn(c, req.State)
		if errors.Is(err, ErrSessionNotFound) {
			return apiErr(c, http.StatusConflict, errSignInEnded)
		}
		if err != nil {
			return serverErr(c, fmt.Errorf("read the pending sign-in: %w", err))
		}
		return step(c, &req, key, entry)
	}
}

// tooMany answers a request that is over a limit.
func tooMany(c *echo.Context, code string, wait time.Duration) error {
	c.Response().Header().Set("Retry-After", retryAfter(wait))
	return apiErr(c, http.StatusTooManyRequests, code, map[string]any{"retry_after_seconds": inSeconds(wait)})
}

// signInRoutes are the requests of the page.
func (s *Server) signInRoutes(g *echo.Group) {
	g.GET("", s.signInStep(s.showSignIn))
	g.POST("/email", s.signInStep(s.signInEmail))
	g.POST("/code", s.signInStep(s.signInCode))
	g.POST("/passkey/start", s.signInStep(s.startPasskey))
	g.POST("/passkey/finish", s.signInStep(s.finishPasskey))
	g.GET("/password", s.HandleSignInPassword)
}

func (s *Server) showSignIn(c *echo.Context, _ *signInRequest, _ signInKey, entry *signInEntry) error {
	return c.JSON(http.StatusOK, s.statusOf(c.Request().Context(), entry))
}

// HandleSignInPassword opens the provider's own page for the same flow. The pending
// sign-in stays, for a person who comes back. The browser opens this address itself, so
// a failure is a page.
func (s *Server) HandleSignInPassword(c *echo.Context) error {
	if !s.signInPageOn() {
		return signInPage(c, signInIncomplete)
	}
	_, entry, err := s.readSignIn(c, c.QueryParam("state"))
	if errors.Is(err, ErrSessionNotFound) {
		return signInPage(c, signInExpired)
	}
	if err != nil {
		return serverErr(c, fmt.Errorf("read the pending sign-in: %w", err))
	}
	switch entry.Flow {
	case flowDesktop:
		return s.desktopAtProvider(c, *entry.Desktop)
	case flowDevice:
		return s.deviceAtProvider(c, entry.DeviceCode)
	default:
		return s.webAtProvider(c)
	}
}

// signInEmail mails a code to an address, the first one or another one.
func (s *Server) signInEmail(c *echo.Context, req *signInRequest, key signInKey, entry *signInEntry) error {
	started, ctx := time.Now(), c.Request().Context()
	email := normalEmail(req.Email)
	if !looksLikeEmail(email) {
		return apiErr(c, http.StatusBadRequest, errInvalidEmail)
	}
	same := strings.EqualFold(email, entry.Email)
	if same && entry.Code != nil && time.Since(entry.Code.At) < newCodeWait && !s.codeFailed(ctx, entry.Code) {
		// The code is on its way: a second click, or a person who went back.
		return c.JSON(http.StatusOK, s.statusOf(ctx, entry))
	}
	wait, err := s.spend(ctx, s.signInLimits.codes(email, c.RealIP()))
	if err != nil {
		return serverErr(c, fmt.Errorf("count the codes of an address: %w", err))
	}
	if wait > 0 {
		return tooMany(c, errTooManyCodes, wait)
	}
	if !same || entry.Proven == nil {
		// The provider returned the address of a proven sign-in as its account has it.
		entry.Email, entry.Proven = email, nil
	}
	entry.Passkey = nil
	entry.Code = &askedCode{ID: randomHex(16), At: started}
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		return serverErr(c, err)
	}
	s.sendCode(ctx, entry.Email, entry.Code)
	s.holdUntil(ctx, started, 2)
	if s.codeFailed(ctx, entry.Code) {
		return apiErr(c, http.StatusBadGateway, errCodeNotSent)
	}
	return c.JSON(http.StatusOK, s.statusOf(ctx, entry))
}

// signInCode tries a code.
func (s *Server) signInCode(c *echo.Context, req *signInRequest, key signInKey, entry *signInEntry) error {
	started, ctx := time.Now(), c.Request().Context()
	if entry.Code == nil {
		return apiErr(c, http.StatusConflict, errSignInEnded)
	}
	// Cognito reports an expired code in one way for a new account and in another for a
	// known one, so this server goes by the time at which the code was asked for.
	if time.Since(entry.Code.At) > s.codeValidity() {
		return apiErr(c, http.StatusUnprocessableEntity, errCodeExpired)
	}
	wait, err := s.spend(ctx, s.signInLimits.tries(entry.Email, c.RealIP()))
	if err != nil {
		return serverErr(c, fmt.Errorf("count the tries of an address: %w", err))
	}
	if wait > 0 {
		return tooMany(c, errTooManyTries, wait)
	}
	tries, _, err := s.SessionStore.Count(ctx, prefixSignInTries+entry.Code.ID, signInTTL)
	if err != nil {
		return serverErr(c, fmt.Errorf("count the tries of a code: %w", err))
	}
	if tries > maxCodeTries {
		if _, err := s.takeSignIn(ctx, key, entry); err != nil {
			return serverErr(c, err)
		}
		s.dropBrowserID(c)
		return apiErr(c, http.StatusConflict, errWrongCodes)
	}
	sent, err := s.sentCode(ctx, entry.Code)
	if err != nil {
		return serverErr(c, err)
	}
	if sent == nil {
		return apiErr(c, http.StatusBadGateway, errCodeNotSent)
	}

	var result *auth.EmailCodeResult
	if code := onlyDigits(req.Code); code == "" {
		err = auth.ErrSignInRefused
	} else {
		result, err = s.EmailSignIn.CheckCode(ctx, entry.Email, sent, code)
	}
	limited := errors.Is(err, auth.ErrTooManySignIns)
	if limited || errors.Is(err, auth.ErrSignInRefused) {
		// Cognito limits the tries of a new account and of a known one at different
		// counts, so its limit gets the answer of a wrong code. The cause is in the log.
		slog.InfoContext(ctx, "sign-in code refused", "error", err, "try", tries, "provider_limit", limited)
		s.holdUntil(ctx, started, 1)
		return apiErr(c, http.StatusUnprocessableEntity, errWrongCode)
	}
	if err != nil {
		return s.codeSpent(c, key, entry, err)
	}
	if result.Next != nil {
		return s.askSecondCode(c, key, entry, result.Next)
	}

	who, err := s.identityOfTokens(c, entry.Email, result.Tokens, methodEmailCode)
	if err != nil {
		return s.codeSpent(c, key, entry, err)
	}
	fresh, err := s.replaceForeignPassword(c, entry, sent, who)
	if err != nil {
		return s.codeSpent(c, key, entry, err)
	}
	if fresh != nil {
		return s.askSecondCode(c, key, entry, fresh)
	}
	return s.finishSignIn(c, key, entry, who)
}

// codeSpent answers a failure of ours after the provider took the code. The code is used
// up, so the page goes back to the address.
func (s *Server) codeSpent(c *echo.Context, key signInKey, entry *signInEntry, cause error) error {
	entry.Code = nil
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		slog.ErrorContext(c.Request().Context(), "the pending sign-in was not stored", "error", err)
	}
	if stop, ok := errors.AsType[*signInStop](cause); ok {
		return apiErr(c, stop.status, stop.text)
	}
	return serverErr(c, cause)
}

// askSecondCode goes on with another code, which was mailed after a right one.
func (s *Server) askSecondCode(c *echo.Context, key signInKey, entry *signInEntry, sent *auth.EmailCode) error {
	ctx := c.Request().Context()
	taken, err := s.takeSignIn(ctx, key, entry)
	if err != nil {
		return serverErr(c, err)
	}
	if !taken {
		return apiErr(c, http.StatusConflict, errSignInEnded)
	}
	entry.Code = &askedCode{ID: randomHex(16), At: time.Now(), Second: true}
	if err := s.keepCode(ctx, entry.Code, sent); err != nil {
		return serverErr(c, err)
	}
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, s.statusOf(ctx, entry))
}

// startPasskey returns what the browser asks a passkey for. An address without a passkey
// gets an answer of the same form, which no passkey can sign in with. The ids of the
// passkeys are left out, because only an address with an account has some: the browser
// offers the person's passkeys without them.
func (s *Server) startPasskey(c *echo.Context, req *signInRequest, key signInKey, entry *signInEntry) error {
	started, ctx := time.Now(), c.Request().Context()
	if s.CredentialManager == nil {
		return apiErr(c, http.StatusServiceUnavailable, "passkey management is not configured")
	}
	email := normalEmail(req.Email)
	if !looksLikeEmail(email) {
		return apiErr(c, http.StatusBadRequest, errInvalidEmail)
	}
	wait, err := s.spend(ctx, s.signInLimits.passkeys(c.RealIP()))
	if err != nil {
		return serverErr(c, fmt.Errorf("count the passkeys of a client: %w", err))
	}
	if wait > 0 {
		return tooMany(c, errTooManyTries, wait)
	}
	challenge, err := s.EmailSignIn.StartPasskey(ctx, email)
	if err != nil {
		// A failure for one address only would show that it has an account.
		slog.WarnContext(ctx, "the provider started no passkey sign-in", "error", err)
		challenge = nil
	}
	options := map[string]any{
		"challenge": randomChallenge(), "rpId": relyingPartyID(c), "userVerification": "required",
		"timeout": (3 * time.Minute).Milliseconds(),
	}
	asked := &askedPasskey{Email: email}
	if challenge != nil {
		if asked.Session, err = s.secretsCipher.Seal(challenge.Session); err != nil {
			return serverErr(c, fmt.Errorf("seal the session of a passkey: %w", err))
		}
		if challenge.RPID != options["rpId"] {
			slog.WarnContext(ctx, "passkeys belong to another domain than this server's", "domain", challenge.RPID)
		}
		options["challenge"], options["rpId"] = challenge.Challenge, challenge.RPID
	}
	if !strings.EqualFold(email, entry.Email) {
		// The code and the proof belong to the earlier address.
		entry.Code, entry.Proven = nil, nil
	}
	entry.Passkey = asked
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		return serverErr(c, err)
	}
	s.holdUntil(ctx, started, 1)
	return c.JSON(http.StatusOK, options)
}

// finishPasskey signs the person in with the browser's answer.
func (s *Server) finishPasskey(c *echo.Context, req *signInRequest, key signInKey, entry *signInEntry) error {
	started, ctx := time.Now(), c.Request().Context()
	asked := entry.Passkey
	if asked == nil {
		return apiErr(c, http.StatusConflict, errSignInEnded)
	}
	// A challenge is good for one answer.
	entry.Passkey = nil
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		return serverErr(c, err)
	}
	session, err := s.secretsCipher.Open(asked.Session)
	if err != nil {
		return serverErr(c, fmt.Errorf("open the session of a passkey: %w", err))
	}
	tokens, err := s.EmailSignIn.CheckPasskey(ctx, asked.Email, session, req.Credential)
	if errors.Is(err, auth.ErrSignInRefused) || errors.Is(err, auth.ErrTooManySignIns) {
		slog.InfoContext(ctx, "passkey refused", "error", err)
		s.holdUntil(ctx, started, 1)
		return apiErr(c, http.StatusUnprocessableEntity, errPasskeyFailed)
	}
	if err != nil {
		return serverErr(c, err)
	}
	who, err := s.identityOfTokens(c, asked.Email, tokens, methodPasskey)
	if err != nil {
		return signInEnded(c, err, func(c *echo.Context, stop *signInStop) error { return apiErr(c, stop.status, stop.text) })
	}
	_, linked, err := s.Services.Auth.AccountOf(ctx, who.serviceSignIn(c))
	if err != nil {
		return serverErr(c, err)
	}
	if !linked {
		if err := s.proveMailbox(c, key, entry, who); err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusOK, s.statusOf(ctx, entry))
	}
	return s.finishSignIn(c, key, entry, who)
}

// --- Who signed in ---

// identityOfTokens verifies the tokens that the provider returned for an address.
func (s *Server) identityOfTokens(c *echo.Context, email string, tokens *auth.ProviderTokens, method string) (*signedIn, error) {
	idToken, err := s.verifyIDToken(c, tokens.ID)
	if err != nil {
		return nil, err
	}
	who, err := identityIn(c, idToken, tokens.ID, true)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(who.Email, email) {
		return nil, errors.New("the provider's tokens are for another address than the one that signed in")
	}
	who.Method, who.Access, who.AccessEnds = method, tokens.Access, tokens.AccessEnds
	return who, nil
}

// replaceForeignPassword closes an account at the provider that somebody else can have
// prepared. Anybody can sign an address up on the provider's page with a password of
// their own, and leave it unconfirmed. The code of the owner then confirms that account,
// and the stranger could sign in to it.
//
// So an account that has a password, and that nobody has signed in to Bowrain with, is
// replaced by a new one without a password. The result is the code of the new account, or
// nil when the sign-in can go on.
func (s *Server) replaceForeignPassword(c *echo.Context, entry *signInEntry, sent *auth.EmailCode, who *signedIn) (*auth.EmailCode, error) {
	ctx := c.Request().Context()
	if sent.Created != "" && sent.Created == who.Subject {
		return nil, nil
	}
	if p := entry.Proven; p != nil && p.Subject == who.Subject && p.Issuer == who.Issuer {
		// The same person entered the password in this browser.
		return nil, nil
	}
	_, linked, err := s.Services.Auth.AccountOf(ctx, who.serviceSignIn(c))
	if err != nil || linked {
		return nil, err
	}
	hasPassword, err := s.EmailSignIn.HasPassword(ctx, who.Access)
	if err != nil || !hasPassword {
		return nil, err
	}
	slog.InfoContext(ctx, "replacing a provider account whose password is not proven")
	return s.EmailSignIn.ReplaceAccount(ctx, who.Access, entry.Email)
}

// askForMailbox asks a person who signed in on the provider's page for a code, when that
// sign-in is new to Bowrain. A password alone does not show that the mailbox is theirs
// now, see replaceForeignPassword. It reports whether it has answered the request.
func (s *Server) askForMailbox(c *echo.Context, who *signedIn, entry *signInEntry) (asked bool, err error) {
	if !s.signInPageOn() {
		return false, nil
	}
	_, linked, err := s.Services.Auth.AccountOf(c.Request().Context(), who.serviceSignIn(c))
	if err != nil {
		return true, serverErr(c, err)
	}
	if linked {
		return false, nil
	}
	key := signInKey{browser: s.browserID(c)}
	if entry.Flow != flowWeb {
		key.state = newSignInState()
	}
	if key.browser == "" {
		key.browser = randomHex(32)
	}
	if err := s.proveMailbox(c, key, entry, who); err != nil {
		return true, serverErr(c, err)
	}
	return true, c.Redirect(http.StatusFound, signInPageAt(key))
}

// proveMailbox sends a code to the address of a proven sign-in, and stores both. Over the
// limit it sends none, and the page shows the address.
func (s *Server) proveMailbox(c *echo.Context, key signInKey, entry *signInEntry, who *signedIn) error {
	ctx := c.Request().Context()
	entry.Email, entry.Proven = who.Email, &provenSignIn{Issuer: who.Issuer, Subject: who.Subject}
	entry.Code, entry.Passkey = nil, nil
	wait, err := s.spend(ctx, s.signInLimits.codes(who.Email, c.RealIP()))
	if err != nil {
		return fmt.Errorf("count the codes of an address: %w", err)
	}
	if wait == 0 {
		entry.Code = &askedCode{ID: randomHex(16), At: time.Now()}
	}
	if _, err := s.keepSignIn(c, key, entry); err != nil {
		return err
	}
	if entry.Code != nil {
		s.sendCode(ctx, entry.Email, entry.Code)
	}
	return nil
}

// finishSignIn ends the pending sign-in, and finishes its flow.
func (s *Server) finishSignIn(c *echo.Context, key signInKey, entry *signInEntry, who *signedIn) error {
	ctx := c.Request().Context()
	taken, err := s.takeSignIn(ctx, key, entry)
	if err != nil {
		return serverErr(c, err)
	}
	if !taken {
		return apiErr(c, http.StatusConflict, errSignInEnded)
	}
	s.dropBrowserID(c)
	// The entry can hold another address, which this person only typed.
	s.forgiveAddress(ctx, who.Email, c.RealIP())

	var next string
	switch entry.Flow {
	case flowDesktop:
		next, err = s.finishDesktopSignIn(c, entry.Desktop, who)
	case flowDevice:
		next, err = s.finishDeviceSignIn(ctx, entry.DeviceCode, who)
	default:
		next, err = s.finishOnWeb(c, who)
	}
	if err != nil {
		return signInEnded(c, err, func(c *echo.Context, stop *signInStop) error { return apiErr(c, stop.status, stop.text) })
	}
	return c.JSON(http.StatusOK, signInNext{Next: next, Flow: entry.Flow})
}

// finishOnWeb signs the browser in. The first sign-in of a new account goes on to the
// page that offers a passkey. The access for it is stored as a fresh sign-in's is, so
// the person does not sign in a second time.
func (s *Server) finishOnWeb(c *echo.Context, who *signedIn) (string, error) {
	ctx := c.Request().Context()
	known, _, err := s.Services.Auth.AccountOf(ctx, who.serviceSignIn(c))
	if err != nil {
		return "", err
	}
	next, user, err := s.finishWebSignIn(c, who)
	if err != nil {
		return "", err
	}
	if known != nil || s.CredentialManager == nil {
		return next, nil
	}
	if err := s.storeElevatedToken(ctx, user.ID, who.Access, who.AccessEnds); err != nil {
		slog.WarnContext(ctx, "no passkey is offered after a sign-up", "error", err)
		return next, nil
	}
	return passkeyOfferPath + "?next=" + url.QueryEscape(next), nil
}

// onlyDigits returns the digits of a code that a person typed or pasted with spaces. Any
// other character makes it no code.
func onlyDigits(code string) string {
	code = strings.Join(strings.Fields(code), "")
	if len(code) > 12 || strings.Trim(code, "0123456789") != "" {
		return ""
	}
	return code
}

// randomChallenge has the form of a WebAuthn challenge of the provider: 32 bytes.
func randomChallenge() string {
	b := make([]byte, 32)
	// crypto/rand.Read never returns an error as of Go 1.24.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// relyingPartyID is the domain that passkeys belong to: the parent of this server's own.
func relyingPartyID(c *echo.Context) string {
	if parent := parentCookieDomain(c); parent != "" {
		return strings.TrimPrefix(parent, ".")
	}
	host := c.Request().Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}
