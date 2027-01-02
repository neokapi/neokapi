package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/service"
)

// The three flows that end in a sign-in. Each has one function that finishes it with the
// identity that the provider confirmed, whether the person signed in on the provider's
// page or on ours. It returns where the browser goes next.

// The callbacks of the provider, one for each flow.
const (
	webCallback     = "/api/v1/auth/callback"
	desktopCallback = "/api/v1/auth/desktop/callback"
	deviceCallback  = "/api/v1/auth/device/callback"
)

// returnPathCookie holds where the person was going before the sign-in.
const returnPathCookie = "bowrain_return_path"

// toProvider sends the browser to the sign-in page of the identity provider, which
// returns it to callbackPath. keep stores what the callback needs, under the state.
func (s *Server) toProvider(c *echo.Context, callbackPath string, keep func(ctx context.Context, ap *oidcAuthParams) error) error {
	ctx := c.Request().Context()
	provider, err := oidc.NewProvider(s.oidcContext(ctx), s.Config.OIDCIssuerURL)
	if err != nil {
		return serverErr(c, fmt.Errorf("OIDC discovery failed: %w", err))
	}
	// If a public URL is configured (Docker), rewrite the discovered auth endpoint to
	// use the public URL so the browser can reach it.
	authURL := provider.Endpoint().AuthURL
	if s.Config.OIDCPublicURL != "" && s.Config.OIDCPublicURL != s.Config.OIDCIssuerURL {
		authURL = strings.Replace(authURL, s.Config.OIDCIssuerURL, s.Config.OIDCPublicURL, 1)
	}
	ap, err := newOIDCAuthParams()
	if err != nil {
		return serverErr(c, err)
	}
	if err := keep(ctx, ap); err != nil {
		return serverErr(c, fmt.Errorf("store the pending sign-in: %w", err))
	}
	params := url.Values{
		"client_id":             {s.Config.OIDCClientID},
		"redirect_uri":          {requestBaseURL(c) + callbackPath},
		"response_type":         {"code"},
		"scope":                 {"openid profile email"},
		"state":                 {ap.State},
		"code_challenge":        {ap.Challenge},
		"code_challenge_method": {"S256"},
		"nonce":                 {ap.Nonce},
	}
	return c.Redirect(http.StatusFound, authURL+"?"+params.Encode())
}

// webAtProvider starts the web sign-in on the provider's page.
func (s *Server) webAtProvider(c *echo.Context) error {
	return s.toProvider(c, webCallback, func(ctx context.Context, ap *oidcAuthParams) error {
		return sessionSet(ctx, s.SessionStore, prefixWebAuth, ap.State,
			&webAuthEntry{CodeVerifier: ap.CodeVerifier, Nonce: ap.Nonce}, authStateTTL)
	})
}

// desktopAtProvider starts the sign-in of a desktop or phone app on the provider's page.
func (s *Server) desktopAtProvider(c *echo.Context, entry desktopAuthEntry) error {
	return s.toProvider(c, desktopCallback, func(ctx context.Context, ap *oidcAuthParams) error {
		entry.CodeVerifier, entry.Nonce = ap.CodeVerifier, ap.Nonce
		return sessionSet(ctx, s.SessionStore, prefixDesktopAuth, ap.State, &entry, authStateTTL)
	})
}

// deviceAtProvider starts the sign-in that authorizes a device on the provider's page.
func (s *Server) deviceAtProvider(c *echo.Context, deviceCode string) error {
	return s.toProvider(c, deviceCallback, func(ctx context.Context, ap *oidcAuthParams) error {
		return sessionSet(ctx, s.SessionStore, prefixDeviceVerify, ap.State,
			&deviceVerifyEntry{DeviceCode: deviceCode, CodeVerifier: ap.CodeVerifier, Nonce: ap.Nonce}, authStateTTL)
	})
}

// serviceSignIn is the identity as the account service takes it.
func (who *signedIn) serviceSignIn(c *echo.Context) service.SignIn {
	return service.SignIn{
		Email: who.Email, Name: who.Name, Issuer: who.Issuer, Subject: who.Subject, Locale: requestLocale(c),
	}
}

// recordSignIn returns the Bowrain account of a confirmed identity. It creates the account
// at the first sign-in, and records the sign-in.
func (s *Server) recordSignIn(c *echo.Context, in service.SignIn, method string) (*platauth.User, error) {
	ctx := c.Request().Context()
	user, err := s.Services.Auth.GetOrCreateUser(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	s.trackPersonEvent(ctx, user.ID, analytics.EventUserLogin, nil)
	s.emitAuthEvent(c, platev.EventAuthLogin, user.ID, user.Name, method)
	return user, nil
}

// finishWebSignIn signs the browser in with cookies.
func (s *Server) finishWebSignIn(c *echo.Context, who *signedIn) (next string, user *platauth.User, err error) {
	ctx := c.Request().Context()
	user, err = s.recordSignIn(c, who.serviceSignIn(c), who.Method)
	if err != nil {
		return "", nil, err
	}
	token, refreshToken, err := s.startSession(ctx, user)
	if err != nil {
		return "", nil, err
	}
	// The tokens travel in HttpOnly cookies, never in an address.
	s.setSessionCookies(c, token, refreshToken)

	// Store the raw OIDC ID token for RP-Initiated Logout (id_token_hint).
	_ = s.SessionStore.Set(ctx, prefixIDToken+user.ID, []byte(who.IDToken), 24*time.Hour)

	next = "/"
	if rp, err := c.Cookie(returnPathCookie); err == nil && rp.Value != "" {
		next = sanitizeReturnPath(rp.Value)
		c.SetCookie(&http.Cookie{
			Name:     returnPathCookie,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   s.cookieSecure(c),
			SameSite: http.SameSiteLaxMode,
		})
	}
	return next, user, nil
}

// finishDesktopSignIn returns the browser to a desktop or phone app: with a one-time
// code, or with the tokens for installed desktop releases that predate the code redirect.
func (s *Server) finishDesktopSignIn(c *echo.Context, entry *desktopAuthEntry, who *signedIn) (next string, err error) {
	ctx := c.Request().Context()
	target, err := url.Parse(entry.RedirectURI)
	if err != nil {
		return "", fmt.Errorf("read the redirect of an app: %w", err)
	}
	user, err := s.recordSignIn(c, who.serviceSignIn(c), who.Method)
	if err != nil {
		return "", err
	}
	q := target.Query()
	if entry.ResponseMode == desktopResponseModeCode {
		code, err := s.newLoginCode(ctx, entry, user.ID)
		if err != nil {
			return "", err
		}
		q.Set("code", code)
		q.Set("state", entry.ClientState)
	} else {
		token, refreshToken, err := s.startSession(ctx, user)
		if err != nil {
			return "", err
		}
		q.Set("token", token)
		if refreshToken != "" {
			q.Set("refresh_token", refreshToken)
		}
		q.Set("user", who.Email)
		q.Set("name", who.Name)
	}
	target.RawQuery = q.Encode()
	return target.String(), nil
}

// finishDeviceSignIn authorizes a pending device for the identity. The account is created
// when the device asks for its token.
func (s *Server) finishDeviceSignIn(ctx context.Context, deviceCode string, who *signedIn) (next string, err error) {
	device, err := sessionGet[deviceCodeEntry](ctx, s.SessionStore, prefixDeviceCode, deviceCode)
	if errors.Is(err, ErrSessionNotFound) {
		return "", signInDeviceExpired
	}
	if err != nil {
		return "", fmt.Errorf("read the device code: %w", err)
	}
	device.Authorized = true
	device.UserEmail = who.Email
	device.UserName = who.Name
	device.OIDCIssuer = who.Issuer
	device.OIDCSub = who.Subject
	device.Method = who.Method
	if err := sessionSet(ctx, s.SessionStore, prefixDeviceCode, deviceCode, device, authStateTTL); err != nil {
		return "", fmt.Errorf("update the device code: %w", err)
	}
	return "/device/authorized", nil
}
