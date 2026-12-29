package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"
	"golang.org/x/oauth2"

	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/mailer"
)

// A person changes the email address they sign in with in three steps:
//
//  1. They enter the new address and get the address of a fresh sign-in.
//  2. The fresh sign-in returns to HandleSecurityElevateCallback, and an email goes to
//     the new address. With Keycloak it is Bowrain's own email, with a link. With
//     Cognito it is Cognito's, with a code.
//  3. The person opens the link or enters the code. The address changes at the identity
//     provider and then in Bowrain, and every other session ends.
//
// Cognito checks a code only with the access that asked for it. That access is stored
// until then, for emailAccessWindow at most. It is sealed, belongs to one person, has a
// key that nothing else reads (prefixEmailAccess), and is deleted once it was used.

const (
	// emailAccessWindow is how long a person has to enter the code.
	emailAccessWindow = 15 * time.Minute
	// emailReadTimeout is the limit for reading the address that a code changed to.
	emailReadTimeout = 10 * time.Second

	codeEmailTaken       = "that email is already in use"
	codeWrongEmailCode   = "wrong_email_code"
	codeEmailChangeEnded = "email_change_ended"
	codeEmailLinkEnded   = "email_link_ended"
	codeTooManyEmailTry  = "too_many_email_codes"
	// codeEmailNotChanged is the error of a change that the identity provider did
	// not take. The address stays the old one, and the page shows that.
	codeEmailNotChanged = "email_not_changed"

	emailSignInOnlyMessage = "only a person who is signed in can change their email address"
	emailChangeOffMessage  = "this server cannot change email addresses"
)

// emailProof is how a person shows that the new address is theirs.
type emailProof string

const (
	proofLink emailProof = "link"
	proofCode emailProof = "code"
)

// emailChangeProblem is why no email went to the new address after the fresh sign-in.
// The page shows a sentence for it.
type emailChangeProblem string

const (
	emailNotConfirmed  emailChangeProblem = "not_confirmed"
	emailAnotherPerson emailChangeProblem = "another_person"
	emailTaken         emailChangeProblem = "taken"
	emailTooMany       emailChangeProblem = "too_many"
	emailFailed        emailChangeProblem = "failed"
)

// emailChangeIntent is what the person entered before the fresh sign-in.
type emailChangeIntent struct {
	NewEmail string `json:"new_email"`
}

// emailAccess is a change that waits for its code.
type emailAccess struct {
	NewEmail string `json:"new_email"`
	// Sealed is the person's access at the identity provider, encrypted.
	Sealed    string    `json:"sealed"`
	ExpiresAt time.Time `json:"expires_at"`
}

// emailChangeView is what the account page shows beside the address.
type emailChangeView struct {
	// Available reports whether this server can change the address.
	Available bool                `json:"available"`
	Pending   *pendingEmailChange `json:"pending,omitempty"`
}

// pendingEmailChange is a change that waits for the person.
type pendingEmailChange struct {
	NewEmail  string     `json:"new_email"`
	Proof     emailProof `json:"proof"`
	ExpiresAt time.Time  `json:"expires_at"`
}

// changesEmailBy returns how this server changes an address, or "" when it cannot. The
// way with a code stores the person's access, so it needs a key that encrypts it.
func (s *Server) changesEmailBy(c *echo.Context) emailProof {
	switch {
	case s.EmailChanger != nil && s.SessionStore != nil && s.secretsCipher.Enabled():
		return proofCode
	case s.IdentityAdmin != nil && s.sendsEmail(c):
		return proofLink
	default:
		return ""
	}
}

// HandleGetEmailChange returns whether the caller can change their address, and the
// change that waits for them.
// GET /api/v1/auth/me/email
func (s *Server) HandleGetEmailChange(c *echo.Context) error {
	user, err := s.signedInPerson(c, emailSignInOnlyMessage)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	view := emailChangeView{}
	switch s.changesEmailBy(c) {
	case proofCode:
		view.Available = true
		waits, err := s.emailAccessOf(ctx, user.ID)
		if err != nil {
			return serverErr(c, err)
		}
		if waits != nil {
			view.Pending = &pendingEmailChange{NewEmail: waits.NewEmail, Proof: proofCode, ExpiresAt: waits.ExpiresAt}
		}
	case proofLink:
		view.Available = true
		waits, err := s.AuthStore.PendingEmailChange(ctx, user.ID)
		if err != nil && !noSuch(err) {
			return serverErr(c, err)
		}
		if err == nil {
			view.Pending = &pendingEmailChange{NewEmail: waits.NewEmail, Proof: proofLink, ExpiresAt: waits.ExpiresAt}
		}
	}
	return c.JSON(http.StatusOK, view)
}

// emailChangeRequest is the body of POST /api/v1/auth/me/email.
type emailChangeRequest struct {
	NewEmail string `json:"new_email"`
	// Return is the page that the fresh sign-in returns to.
	Return string `json:"return"`
}

// HandleRequestEmailChange checks the new address, and returns the address of the fresh
// sign-in that confirms the change.
// POST /api/v1/auth/me/email
func (s *Server) HandleRequestEmailChange(c *echo.Context) error {
	user, err := s.signedInPerson(c, emailSignInOnlyMessage)
	if err != nil {
		return err
	}
	by := s.changesEmailBy(c)
	if by == "" {
		return apiErr(c, http.StatusServiceUnavailable, emailChangeOffMessage)
	}
	var req emailChangeRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	newEmail := strings.TrimSpace(strings.ToLower(req.NewEmail))
	if !looksLikeEmail(newEmail) {
		return apiErr(c, http.StatusBadRequest, "that is not an email address")
	}
	if strings.EqualFold(strings.TrimSpace(user.Email), newEmail) {
		return apiErr(c, http.StatusBadRequest, "that is your email address already")
	}
	taken, err := s.emailTakenFor(c.Request().Context(), newEmail, user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if taken {
		return apiErr(c, http.StatusConflict, codeEmailTaken)
	}
	scope := confirmScope
	if by == proofCode {
		scope = selfServiceScope
	}
	signInURL, err := s.startElevation(c, &elevateEntry{
		UserID: user.ID, Return: sanitizeReturnPath(req.Return), Email: &emailChangeIntent{NewEmail: newEmail},
	}, scope)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]string{"sign_in_url": signInURL})
}

// emailTakenFor reports whether another account than userID has the address.
func (s *Server) emailTakenFor(ctx context.Context, email, userID string) (bool, error) {
	existing, err := s.AuthStore.GetUserByEmail(ctx, email)
	if noSuch(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return existing.ID != userID, nil
}

// askForEmailProof sends the email to the new address after the fresh sign-in, and
// returns to the account page, which shows the change that waits.
func (s *Server) askForEmailProof(c *echo.Context, entry *elevateEntry, fresh *oidc.IDToken, access *oauth2.Token) error {
	user, err := s.signedInPerson(c, emailSignInOnlyMessage)
	if err != nil {
		return err
	}
	if !freshlySignedIn(fresh, time.Now()) {
		return emailNotSent(c, entry, emailNotConfirmed)
	}
	if !samePerson(fresh, user) {
		return emailNotSent(c, entry, emailAnotherPerson)
	}
	ctx := c.Request().Context()
	newEmail := entry.Email.NewEmail
	failed := func(err error) error {
		switch {
		case errors.Is(err, auth.ErrEmailTaken):
			return emailNotSent(c, entry, emailTaken)
		case errors.Is(err, auth.ErrTooManyEmailCodes):
			return emailNotSent(c, entry, emailTooMany)
		}
		slog.ErrorContext(ctx, "no email went to a new address", "user_id", user.ID, "error", err)
		return emailNotSent(c, entry, emailFailed)
	}
	taken, err := s.emailTakenFor(ctx, newEmail, user.ID)
	if err != nil {
		return failed(err)
	}
	if taken {
		return failed(auth.ErrEmailTaken)
	}
	// The sign-in at the provider is what the address changes for.
	if user.OIDCIssuer != fresh.Issuer || user.OIDCSub != fresh.Subject {
		user.OIDCIssuer, user.OIDCSub = fresh.Issuer, fresh.Subject
		if err := s.AuthStore.UpdateUser(ctx, user); err != nil {
			return failed(err)
		}
	}
	switch s.changesEmailBy(c) {
	case proofCode:
		err = s.sendEmailCode(ctx, user, newEmail, access)
	case proofLink:
		err = s.sendEmailLink(c, user, newEmail)
	default:
		err = errors.New(emailChangeOffMessage)
	}
	if err != nil {
		return failed(err)
	}
	return c.Redirect(http.StatusFound, sanitizeReturnPath(entry.Return))
}

// emailNotSent returns to the page, which shows a sentence for the problem.
func emailNotSent(c *echo.Context, entry *elevateEntry, problem emailChangeProblem) error {
	return c.Redirect(http.StatusFound,
		sanitizeReturnPath(entry.Return)+"?"+url.Values{"email_change": {string(problem)}}.Encode())
}

// sendEmailCode asks the identity provider to send the code, and stores the access that
// checks it.
func (s *Server) sendEmailCode(ctx context.Context, user *platauth.User, newEmail string, access *oauth2.Token) error {
	ends := time.Now().Add(emailAccessWindow)
	if !access.Expiry.IsZero() && access.Expiry.Before(ends) {
		ends = access.Expiry
	}
	sealed, err := s.secretsCipher.Seal(access.AccessToken)
	if err != nil {
		return err
	}
	if err := s.EmailChanger.SendEmailCode(ctx, access.AccessToken, newEmail); err != nil {
		return err
	}
	return sessionSet(ctx, s.SessionStore, prefixEmailAccess, user.ID,
		&emailAccess{NewEmail: newEmail, Sealed: sealed, ExpiresAt: ends.UTC()}, time.Until(ends))
}

// emailAccessOf returns the change of a person that waits for its code, or nil.
func (s *Server) emailAccessOf(ctx context.Context, userID string) (*emailAccess, error) {
	waits, err := sessionGet[emailAccess](ctx, s.SessionStore, prefixEmailAccess, userID)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the change of an email address: %w", err)
	}
	return waits, nil
}

// clearEmailAccess deletes the access that a change waits with.
func (s *Server) clearEmailAccess(ctx context.Context, userID string) {
	if s.SessionStore != nil {
		_ = s.SessionStore.Delete(ctx, prefixEmailAccess+userID)
	}
}

// sendEmailLink mails the link that changes the address to the new address. Only the
// hash of its token is stored.
func (s *Server) sendEmailLink(c *echo.Context, user *platauth.User, newEmail string) error {
	ctx := c.Request().Context()
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return fmt.Errorf("generate token: %w", err)
	}
	plaintext := "ec_" + hex.EncodeToString(tokenBytes)
	hash := sha256.Sum256([]byte(plaintext))
	confirmURL := s.mailOrigin(c).linkFor(ctx, "address confirmation email", applink.ConfirmEmail(plaintext), "user_id", user.ID)
	if confirmURL == "" {
		return errors.New("this server does not know its own address")
	}
	// A new link replaces an earlier one.
	if err := s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID); err != nil {
		return err
	}
	if err := s.AuthStore.CreateEmailChangeRequest(ctx,
		&platauth.EmailChangeRequest{UserID: user.ID, NewEmail: newEmail}, hex.EncodeToString(hash[:])); err != nil {
		return err
	}
	if err := s.Mailer.SendEmailChangeVerify(ctx, newEmail, user.Locale, mailer.EmailChangeVerifyData{
		NewEmail:   newEmail,
		ConfirmURL: confirmURL,
		ExpiresIn:  "24 hours",
	}); err != nil {
		_ = s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID)
		return fmt.Errorf("send verification email: %w", err)
	}
	return nil
}

// HandleCancelEmailChange drops the change that waits.
// DELETE /api/v1/auth/me/email
func (s *Server) HandleCancelEmailChange(c *echo.Context) error {
	user, err := s.signedInPerson(c, emailSignInOnlyMessage)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	s.clearEmailAccess(ctx, user.ID)
	if err := s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID); err != nil {
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// emailCodeRequest is the body of POST /api/v1/auth/me/email/code.
type emailCodeRequest struct {
	Code string `json:"code"`
}

// HandleConfirmEmailCode changes the address with the code from the email. The person
// stays signed in here, and every other session of theirs ends.
// POST /api/v1/auth/me/email/code
func (s *Server) HandleConfirmEmailCode(c *echo.Context) error {
	user, err := s.signedInPerson(c, emailSignInOnlyMessage)
	if err != nil {
		return err
	}
	if s.changesEmailBy(c) != proofCode {
		return apiErr(c, http.StatusServiceUnavailable, emailChangeOffMessage)
	}
	var req emailCodeRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	ctx := c.Request().Context()
	waits, err := s.emailAccessOf(ctx, user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	ended := func(status int, code string) error {
		s.clearEmailAccess(ctx, user.ID)
		return apiErr(c, status, code)
	}
	if waits == nil {
		return ended(http.StatusConflict, codeEmailChangeEnded)
	}
	access, err := s.secretsCipher.Open(waits.Sealed)
	if err != nil || access == "" {
		return ended(http.StatusConflict, codeEmailChangeEnded)
	}
	taken, err := s.emailTakenFor(ctx, waits.NewEmail, user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if taken {
		return ended(http.StatusConflict, codeEmailTaken)
	}
	switch err := s.EmailChanger.ConfirmEmailCode(ctx, access, strings.TrimSpace(req.Code)); {
	case err == nil:
	case errors.Is(err, auth.ErrWrongEmailCode):
		return apiErr(c, http.StatusUnprocessableEntity, codeWrongEmailCode)
	case errors.Is(err, auth.ErrTooManyEmailCodes):
		return apiErr(c, http.StatusTooManyRequests, codeTooManyEmailTry)
	case errors.Is(err, auth.ErrEmailTaken):
		return ended(http.StatusConflict, codeEmailTaken)
	case errors.Is(err, auth.ErrEmailChangeEnded):
		return ended(http.StatusConflict, codeEmailChangeEnded)
	default:
		slog.ErrorContext(ctx, "the identity provider did not change an email address", "user_id", user.ID, "error", err)
		return apiErr(c, http.StatusBadGateway, codeEmailNotChanged)
	}
	newEmail := s.emailAfterCode(ctx, user, access)
	if !s.takeNewEmail(ctx, user, newEmail) {
		s.clearSessionCookies(c)
		return c.JSON(http.StatusOK, emailChanged(newEmail))
	}
	// This person signed in a moment ago and has shown that the address is theirs.
	token, refresh, err := s.startSession(ctx, user)
	if err != nil {
		slog.WarnContext(ctx, "no new session after a changed email address", "user_id", user.ID, "error", err)
		s.clearSessionCookies(c)
	} else {
		s.setSessionCookies(c, token, refresh)
	}
	return c.JSON(http.StatusOK, emailChanged(newEmail))
}

// emailAfterCode returns the address that the provider has after it took a code, or ""
// when Bowrain cannot store it now. The code belongs to the address that the provider
// was asked for last. That can be another one than waits has, because two changes of a
// person can run at the same time. Only the provider's answer is a verified address.
func (s *Server) emailAfterCode(ctx context.Context, user *platauth.User, access string) string {
	// The person may close the page now. What has started is finished.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailReadTimeout)
	defer cancel()
	verified, err := s.EmailChanger.VerifiedEmail(ctx, access)
	verified = strings.ToLower(strings.TrimSpace(verified))
	if err == nil && strings.EqualFold(verified, strings.TrimSpace(user.Email)) {
		err = errors.New("the identity provider still returns the old address")
	}
	if err == nil {
		var taken bool
		if taken, err = s.emailTakenFor(ctx, verified, user.ID); err == nil && taken {
			err = auth.ErrEmailTaken
		}
	}
	if err != nil {
		slog.ErrorContext(ctx, "a changed email address is not known yet", "user_id", user.ID, "error", err)
		return ""
	}
	return verified
}

// emailConfirmRequest is the body of POST /api/v1/auth/email/confirm.
type emailConfirmRequest struct {
	Token string `json:"token"`
}

// HandleConfirmEmailChange changes the address with the token of the mailed link. The
// token alone authorizes it: the person can open the link in a browser where they have
// no session. They sign in again afterwards.
// POST /api/v1/auth/email/confirm
func (s *Server) HandleConfirmEmailChange(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	if s.IdentityAdmin == nil {
		return apiErr(c, http.StatusServiceUnavailable, emailChangeOffMessage)
	}

	var req emailConfirmRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if strings.TrimSpace(req.Token) == "" {
		return apiErr(c, http.StatusBadRequest, "token is required")
	}

	hash := sha256.Sum256([]byte(req.Token))
	tokenHash := hex.EncodeToString(hash[:])

	ctx := c.Request().Context()
	pending, err := s.AuthStore.GetEmailChangeRequestByToken(ctx, tokenHash)
	if noSuch(err) {
		return apiErr(c, http.StatusBadRequest, codeEmailLinkEnded)
	}
	if err != nil {
		return serverErr(c, err)
	}
	if time.Now().After(pending.ExpiresAt) {
		_ = s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, pending.UserID)
		return apiErr(c, http.StatusBadRequest, codeEmailLinkEnded)
	}

	user, err := s.AuthStore.GetUser(ctx, pending.UserID)
	if err != nil {
		return notFoundOr(c, err, "user")
	}

	// Another account can have taken the address while the link was on its way.
	taken, err := s.emailTakenFor(ctx, pending.NewEmail, user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if taken {
		_ = s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID)
		return apiErr(c, http.StatusConflict, codeEmailTaken)
	}

	// The provider changes first. When it fails, both have the old address.
	if user.OIDCSub == "" {
		_ = s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID)
		return apiErr(c, http.StatusConflict, "user has no identity-provider subject; cannot update upstream")
	}
	if err := s.IdentityAdmin.UpdateUserEmail(ctx, user.OIDCSub, pending.NewEmail); err != nil {
		slog.ErrorContext(ctx, "upstream identity email update failed", "user_id", user.ID, "error", err)
		return apiErr(c, http.StatusBadGateway, codeEmailNotChanged)
	}
	s.takeNewEmail(ctx, user, pending.NewEmail)
	s.clearSessionCookies(c)
	return c.JSON(http.StatusOK, emailChanged(pending.NewEmail))
}

// emailChanged is the answer to a change that was made. newEmail is "" when only the
// identity provider has the new address.
func emailChanged(newEmail string) map[string]string {
	return map[string]string{"status": "email updated", "new_email": newEmail}
}

// takeNewEmail stores the address that the identity provider has changed to, and ends
// what the old one was used for. It returns false when the address was not stored, as
// for "". The person's next sign-in then stores it: their account is found by the id
// they have at the provider (service.GetOrCreateUser).
func (s *Server) takeNewEmail(ctx context.Context, user *platauth.User, newEmail string) (stored bool) {
	// The person may close the page now. What has started is finished.
	ctx = context.WithoutCancel(ctx)
	if newEmail != "" {
		former := user.Email
		user.Email = newEmail
		if err := s.AuthStore.UpdateUser(ctx, user); err != nil {
			slog.ErrorContext(ctx, "a changed email address waits for the next sign-in", "user_id", user.ID, "error", err)
		} else {
			stored = true
			s.tellFormerAddress(ctx, user, former)
		}
	}
	if err := s.AuthStore.DeleteEmailChangeRequestsForUser(ctx, user.ID); err != nil {
		slog.WarnContext(ctx, "delete the requests of a changed email address", "user_id", user.ID, "error", err)
	}
	if err := s.AuthStore.RevokeUserRefreshTokens(ctx, user.ID); err != nil {
		slog.WarnContext(ctx, "revoke refresh tokens after email change", "user_id", user.ID, "error", err)
	}
	s.clearEmailAccess(ctx, user.ID)
	s.clearElevatedToken(ctx, user.ID)
	return stored
}

// tellFormerAddress sends a notice to the address that an account had until now, so that
// its owner notices a change that somebody else made. The email goes out after the
// request, and a mail server that fails undoes nothing.
func (s *Server) tellFormerAddress(ctx context.Context, user *platauth.User, former string) {
	if s.Mailer == nil || former == "" || strings.EqualFold(former, user.Email) {
		return
	}
	id, locale, hidden := user.ID, user.Locale, partlyHidden(user.Email)
	s.goContained(context.WithoutCancel(ctx), "changed address email", func(ctx context.Context) {
		if err := s.Mailer.SendEmailChanged(ctx, former, locale, mailer.EmailChangedData{NewEmail: hidden}); err != nil {
			slog.WarnContext(ctx, "the former email address got no notice", "user_id", id, "error", err)
		}
	})
}

// partlyHidden returns an address with only the first letter before the @. The notice
// can reach a mailbox that is no longer the person's own.
func partlyHidden(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 0 {
		return "***"
	}
	first := ""
	if name := []rune(email[:at]); len(name) > 1 {
		first = string(name[:1])
	}
	return first + "***" + email[at:]
}

// looksLikeEmail is a permissive check (RFC-5321/5322 are not worth
// implementing here; the identity provider rejects malformed addresses).
func looksLikeEmail(s string) bool {
	if len(s) < 3 || len(s) > 254 {
		return false
	}
	at := strings.IndexByte(s, '@')
	if at <= 0 || at >= len(s)-1 {
		return false
	}
	if strings.IndexByte(s[at+1:], '.') < 0 {
		return false
	}
	if strings.ContainsAny(s, " \t\r\n,;<>") {
		return false
	}
	return true
}
