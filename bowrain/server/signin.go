package server

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	"golang.org/x/oauth2"
)

// signInStop is why a sign-in stops, in a sentence for the person at the
// browser. Every other failure of a sign-in is ours, and is answered by
// serverErr with the request's reference.
type signInStop struct {
	status  int
	heading string
	text    string
}

func (e *signInStop) Error() string { return e.text }

var (
	signInCancelled = &signInStop{http.StatusBadRequest, "Sign-in cancelled",
		"The sign-in was cancelled. Start it again when you are ready."}
	signInRefused = &signInStop{http.StatusBadRequest, "Sign-in rejected",
		"The sign-in service rejected this sign-in. Start it again."}
	signInIncomplete = &signInStop{http.StatusBadRequest, "Sign-in incomplete",
		"This sign-in link is incomplete. Start the sign-in again."}
	signInExpired = &signInStop{http.StatusBadRequest, "Sign-in expired",
		"This sign-in has expired or was used already. Start it again."}
	signInUnverified = &signInStop{http.StatusForbidden, "Email address not verified",
		"Your email address is not verified. Verify it with your sign-in service, then sign in again."}
	signInClock = &signInStop{http.StatusInternalServerError, "The clocks differ",
		"The sign-in service and this server have different times. The person who runs this server has to correct its clock."}
	signInDeviceExpired = &signInStop{http.StatusBadRequest, "Code expired", deviceCodeExpired}
)

// The sentences of the page a device code is entered on.
const (
	deviceCodeUnknown = "Invalid or expired code. Please check and try again."
	deviceCodeExpired = "This code has expired. Start the sign-in again from your device."
)

// signInPage shows why a sign-in stopped.
func signInPage(c *echo.Context, stop *signInStop) error {
	return c.HTML(stop.status, `<!DOCTYPE html><html><body style="font-family:system-ui;text-align:center;padding:60px">
<h1>`+html.EscapeString(stop.heading)+`</h1><p>`+html.EscapeString(stop.text)+`</p></body></html>`)
}

// deviceVerifyPage sends the browser back to the page a device code is entered
// on, with the sentence that page shows.
func deviceVerifyPage(c *echo.Context, text string) error {
	return c.Redirect(http.StatusFound, "/device/verify?error="+url.QueryEscape(text))
}

// signInEnded answers a sign-in that did not finish: stopped shows a signInStop,
// and any other error is sessionErr's.
func signInEnded(c *echo.Context, err error, stopped func(*echo.Context, *signInStop) error) error {
	if stop, ok := errors.AsType[*signInStop](err); ok {
		return stopped(c, stop)
	}
	return sessionErr(c, err)
}

// refusedAtProvider reads a callback that carries no code: the person cancelled
// at the sign-in service, or the service refused. The query string of an
// unauthenticated GET is written by whoever sends the link, so neither of its
// parameters is shown; the service's error code goes to the log.
func refusedAtProvider(c *echo.Context) *signInStop {
	reason := c.QueryParam("error")
	stop := signInRefused
	switch reason {
	case "":
		return signInIncomplete
	case "access_denied":
		stop = signInCancelled
	}
	if len(reason) > 64 {
		reason = reason[:64]
	}
	slog.InfoContext(c.Request().Context(), "sign-in ended at the provider", "path", c.Path(), "provider_error", reason)
	return stop
}

// pendingSignIn reads and consumes the state a sign-in was started with. A
// state that is not held is one that has expired or was used.
func pendingSignIn[T any](ctx context.Context, store SessionStateStore, prefix, state string) (*T, error) {
	entry, err := sessionGet[T](ctx, store, prefix, state)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, signInExpired
	}
	if err != nil {
		return nil, fmt.Errorf("read the pending sign-in: %w", err)
	}
	_ = sessionDelete(ctx, store, prefix, state)
	return entry, nil
}

// signedIn is an identity the provider confirmed.
type signedIn struct {
	oidcIdentityClaims
	// Issuer is the provider, and Subject the person's id there.
	Issuer  string
	Subject string
	// IDToken is the raw token, for the provider's sign-out.
	IDToken string
	// Method is how the person signed in, for the audit log.
	Method string
	// Access can change the person's account at the provider until AccessEnds. Only the
	// sign-in on our own page has it.
	Access     string
	AccessEnds time.Time
}

// How a person signed in.
const (
	methodProviderPage = "oidc"
	methodEmailCode    = "email_code"
	methodPasskey      = "passkey"
)

// confirmSignIn exchanges the code a callback carries and verifies the identity
// the provider answers with. callbackPath, verifier and nonce are what the
// sign-in was started with. The error is a signInStop, or one for serverErr
// that holds no code, no token and no query string.
func (s *Server) confirmSignIn(c *echo.Context, callbackPath, code, verifier, nonce string) (*signedIn, error) {
	// oidcContext handles Docker URL mismatches: an insecure issuer URL and an
	// HTTP client that rewrites public to internal URLs.
	oidcCtx := s.oidcContext(c.Request().Context())
	cfg, err := auth.NewOAuth2Config(oidcCtx, auth.OIDCConfig{
		IssuerURL:    s.Config.OIDCIssuerURL,
		ClientID:     s.Config.OIDCClientID,
		ClientSecret: s.Config.OIDCClientSecret,
		RedirectURL:  requestBaseURL(c) + callbackPath,
	})
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery failed: %w", signInCause(err))
	}

	token, err := cfg.Exchange(oidcCtx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok && re.ErrorCode == "invalid_grant" {
			return nil, refuseSignIn(c, signInExpired, slog.LevelWarn, signInCause(err))
		}
		return nil, fmt.Errorf("exchange the sign-in code: %w", signInCause(err))
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, errors.New("the provider's token response holds no id_token")
	}

	idToken, err := s.verifyIDToken(c, raw)
	if err != nil {
		return nil, err
	}
	// The nonce ties the token to the sign-in that was started here.
	if idToken.Nonce != nonce {
		return nil, refuseSignIn(c, signInExpired, slog.LevelWarn, errors.New("the id_token's nonce is another sign-in's"))
	}
	return identityIn(c, idToken, raw, !s.Config.AllowUnverifiedEmail)
}

// refuseSignIn logs why a sign-in stops, and returns the sentence for the person.
func refuseSignIn(c *echo.Context, stop *signInStop, level slog.Level, cause error) error {
	slog.Log(c.Request().Context(), level, "sign-in refused", "path", c.Path(), "answer", stop.heading, "error", cause)
	return stop
}

// verifyIDToken checks that the provider signed the token for this server, and that it
// is valid now.
func (s *Server) verifyIDToken(c *echo.Context, raw string) (*oidc.IDToken, error) {
	oidcCtx := s.oidcContext(c.Request().Context())
	verifier, err := auth.NewOIDCVerifier(oidcCtx, s.Config.OIDCIssuerURL, s.Config.OIDCClientID)
	if err != nil {
		return nil, fmt.Errorf("create the id_token verifier: %w", signInCause(err))
	}
	idToken, err := verifier.Verify(oidcCtx, raw)
	if err != nil {
		if _, expired := errors.AsType[*oidc.TokenExpiredError](err); expired {
			// The token was issued a moment ago, so one of the two clocks is
			// wrong.
			return nil, refuseSignIn(c, signInClock, slog.LevelError, err)
		}
		return nil, fmt.Errorf("verify the id_token: %w", signInCause(err))
	}
	return idToken, nil
}

// identityIn reads the identity from a verified token.
func identityIn(c *echo.Context, idToken *oidc.IDToken, raw string, requireVerified bool) (*signedIn, error) {
	claims, err := identityFromToken(idToken, requireVerified)
	if errors.Is(err, errEmailNotVerified) {
		return nil, refuseSignIn(c, signInUnverified, slog.LevelWarn, err)
	}
	if err != nil {
		return nil, fmt.Errorf("read the id_token's claims: %w", err)
	}
	return &signedIn{
		oidcIdentityClaims: claims, Issuer: idToken.Issuer, Subject: idToken.Subject, IDToken: raw, Method: methodProviderPage,
	}, nil
}

// signInCause is err as the log may hold it. The provider's answer can quote
// the request, so of an answer only its status and error code are kept, and of
// an address its query is dropped.
func signInCause(err error) error {
	if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		status := "no response"
		if re.Response != nil {
			status = re.Response.Status
		}
		return fmt.Errorf("the token endpoint answered %s with error %q", status, re.ErrorCode)
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		at := "an address that does not parse"
		if u, perr := url.Parse(ue.URL); perr == nil {
			at = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
		}
		return fmt.Errorf("%s %s: %w", ue.Op, at, ue.Err)
	}
	return err
}
