package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// A person deletes their account in two steps:
//
//  1. They see what goes and what stays, type their email address, and get the
//     address of a fresh sign-in.
//  2. The fresh sign-in returns to HandleSecurityElevateCallback, which deletes the
//     workspaces that nobody else is in, the sign-in and the account, in that order.
//
// The session stays until the sign-in is gone, so the person can try again when a
// step fails. The worker deletes the other rows afterwards (package removal).

const (
	codeEmailDiffers      = "email_differs"
	codeWorkspacesChanged = "workspaces_changed"
	codeAccountDeleted    = "account_deleted"

	accountSignInOnlyMessage  = "only a person who is signed in can delete their account"
	emailDiffersMessage       = "type the email address of the account to delete it"
	workspacesChangedMessage  = "the workspaces of the account have changed: look at the list again"
	accountDeletionPath       = "/account/delete"
	accountDeletedPath        = "/account/deleted"
	accountDeletionBudget     = time.Minute
	freshSignInClockTolerance = time.Minute
)

// accountDeletionProblem is why an account was not deleted after the fresh sign-in.
// The page shows a sentence for it.
type accountDeletionProblem string

const (
	// notConfirmed is a sign-in that was stopped, took too long or was not a fresh one.
	notConfirmed accountDeletionProblem = "not_confirmed"
	// anotherPerson is a sign-in with another account.
	anotherPerson accountDeletionProblem = "another_person"
	// workspacesChanged is a list of workspaces that the person has not seen yet.
	workspacesChanged accountDeletionProblem = "workspaces_changed"
	// deletionFailed is a step that failed. The person can try again.
	deletionFailed accountDeletionProblem = "failed"
)

// accountDeletionIntent is what the person agreed to before the fresh sign-in.
type accountDeletionIntent struct {
	WorkspaceIDs []string `json:"workspace_ids"`
}

// accountDeletionView is what goes with an account and what blocks its deletion.
type accountDeletionView struct {
	// Email is what the person types.
	Email      string                 `json:"email"`
	Workspaces []accountWorkspaceView `json:"workspaces"`
	// SignInStays reports that this server cannot delete the sign-in at the identity
	// provider. AccountURL is where the person can, if the provider has a page for it.
	SignInStays bool   `json:"sign_in_stays"`
	AccountURL  string `json:"account_url,omitempty"`
}

type accountWorkspaceView struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	// Fate is left, deleted or blocks.
	Fate         auth.WorkspaceFate `json:"fate"`
	OtherMembers int                `json:"other_members"`
	// Subscribed reports a subscription that ends with the workspace.
	Subscribed bool `json:"subscribed"`
	// APIToken reports an API token of the person there, which stops working.
	APIToken bool `json:"api_token"`
}

// HandleGetAccountDeletion returns what a deletion of the caller's account deletes.
// GET /api/v1/account/deletion
func (s *Server) HandleGetAccountDeletion(c *echo.Context) error {
	user, err := s.signedInPerson(c, accountSignInOnlyMessage)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	list, err := s.AuthStore.AccountWorkspaces(ctx, user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	view := accountDeletionView{Email: user.Email, Workspaces: []accountWorkspaceView{}, SignInStays: s.SignInDeleter == nil}
	if view.SignInStays && s.CredentialManager != nil {
		view.AccountURL = s.CredentialManager.AccountURL("")
	}
	for _, w := range list {
		shown := accountWorkspaceView{
			ID: w.ID, Slug: w.Slug, Name: deletionName(&platauth.Workspace{Name: w.Name, Slug: w.Slug}),
			Fate: w.Fate(), OtherMembers: w.OtherMembers, APIToken: w.APIToken,
		}
		if shown.Fate == auth.FateDeleted {
			if shown.Subscribed, err = s.subscribed(ctx, w.ID); err != nil {
				return serverErr(c, err)
			}
		}
		view.Workspaces = append(view.Workspaces, shown)
	}
	return c.JSON(http.StatusOK, view)
}

// deleteAccountRequest is the body of POST /api/v1/account/deletion.
type deleteAccountRequest struct {
	Email string `json:"email"`
	// WorkspaceIDs are the workspaces that the person saw as deleted with the account.
	WorkspaceIDs []string `json:"workspace_ids"`
}

// HandleDeleteAccount checks what the person agreed to, and returns the address of
// the fresh sign-in that deletes the account.
// POST /api/v1/account/deletion
func (s *Server) HandleDeleteAccount(c *echo.Context) error {
	user, err := s.signedInPerson(c, accountSignInOnlyMessage)
	if err != nil {
		return err
	}
	var req deleteAccountRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if !strings.EqualFold(strings.TrimSpace(req.Email), user.Email) {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: emailDiffersMessage, Code: codeEmailDiffers})
	}
	list, err := s.AuthStore.AccountWorkspaces(c.Request().Context(), user.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if !agreedTo(list, req.WorkspaceIDs) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: workspacesChangedMessage, Code: codeWorkspacesChanged})
	}
	// Cognito deletes a user with the user's own access, and that needs this scope.
	// With Keycloak the admin client does it, and the fresh sign-in only confirms.
	scope := confirmScope
	if s.Config.AuthProvider == AuthProviderCognito {
		scope = selfServiceScope
	}
	signInURL, err := s.startElevation(c, &elevateEntry{
		UserID: user.ID, Return: accountDeletionPath, Deletion: &accountDeletionIntent{WorkspaceIDs: req.WorkspaceIDs},
	}, scope)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]string{"sign_in_url": signInURL})
}

// agreedTo reports whether ids are the workspaces that go with the account, and no
// workspace blocks the deletion.
func agreedTo(list []auth.AccountWorkspace, ids []string) bool {
	var deleted []string
	for _, w := range list {
		switch w.Fate() {
		case auth.FateBlocks:
			return false
		case auth.FateDeleted:
			deleted = append(deleted, w.ID)
		case auth.FateLeft:
		}
	}
	agreed := slices.Clone(ids)
	slices.Sort(agreed)
	slices.Sort(deleted)
	return slices.Equal(deleted, agreed)
}

// signedInPerson returns the account of the caller, who has to be signed in: an API
// token gets a 403 with only. It returns an error once it has written a response.
func (s *Server) signedInPerson(c *echo.Context, only string) (*platauth.User, error) {
	if s.AuthStore == nil {
		return nil, answered(apiErr(c, http.StatusServiceUnavailable, "auth not configured"))
	}
	actor := requestActorOf(c)
	if actor.UserID == "" || !actor.signedIn() {
		return nil, answered(apiErr(c, http.StatusForbidden, only))
	}
	user, err := s.AuthStore.GetUser(c.Request().Context(), actor.UserID)
	if err != nil {
		return nil, answered(notFoundOr(c, err, "user"))
	}
	return user, nil
}

// subscribed reports whether a workspace has a subscription that a deletion ends.
func (s *Server) subscribed(ctx context.Context, workspaceID string) (bool, error) {
	if s.BillingStore == nil {
		return false, nil
	}
	sub, err := s.BillingStore.GetSubscription(ctx, workspaceID)
	if err != nil && !noSuch(err) {
		return false, err
	}
	return sub != nil && sub.StripeSubscriptionID != "" && sub.Status != "canceled", nil
}

// deleteAccount deletes the account that the fresh sign-in belongs to. access is the
// access that the sign-in gave, and nothing stores it.
func (s *Server) deleteAccount(c *echo.Context, entry *elevateEntry, fresh *oidc.IDToken, access string) error {
	// The person may close the page now. What has started is finished.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request().Context()), accountDeletionBudget)
	defer cancel()
	user, err := s.signedInPerson(c, accountSignInOnlyMessage)
	if err != nil {
		return err
	}
	if !freshlySignedIn(fresh, time.Now()) {
		return s.accountNotDeleted(c, notConfirmed)
	}
	if !samePerson(fresh, user) {
		return s.accountNotDeleted(c, anotherPerson)
	}
	failed := func(err error) error {
		if errors.Is(err, auth.ErrWorkspacesChanged) {
			return s.accountNotDeleted(c, workspacesChanged)
		}
		slog.ErrorContext(ctx, "an account was not deleted", "user_id", user.ID, "error", err)
		return s.accountNotDeleted(c, deletionFailed)
	}

	list, err := s.AuthStore.AccountWorkspaces(ctx, user.ID)
	if err != nil {
		return failed(err)
	}
	// A purchase that is on its way has the lock. The workspace closes after it, so
	// the subscription it starts is one that the worker ends.
	if s.BillingStore != nil {
		for _, id := range entry.Deletion.WorkspaceIDs {
			unlock, err := s.BillingStore.LockBilling(ctx, id)
			if err != nil {
				return failed(fmt.Errorf("wait for the billing of a workspace: %w", err))
			}
			unlock()
		}
	}
	// The workspaces that others keep have a record of who left.
	staged := ctx
	var audits []stagedAudit
	for _, w := range list {
		if w.Fate() != auth.FateLeft {
			continue
		}
		var audit stagedAudit
		staged, audit = s.stageAudit(staged, c, auditEvent{
			Type: platev.EventMemberRemoved, WorkspaceID: w.ID, ResourceType: "workspace_member", ResourceID: user.ID,
			Data: map[string]string{"scope": "workspace", "reason": "account_deleted"},
		})
		audits = append(audits, audit)
	}
	err = s.AuthStore.EmptyAccount(staged, user.ID, entry.Deletion.WorkspaceIDs)
	for _, audit := range audits {
		audit.done(err)
	}
	if err != nil {
		return failed(err)
	}
	if s.SignInDeleter != nil {
		if err := s.SignInDeleter.DeleteSignIn(ctx, fresh.Subject, access); err != nil {
			return failed(fmt.Errorf("delete the sign-in: %w", err))
		}
	}
	// Nobody can confirm a second time once the sign-in is gone.
	for try := range 3 {
		if try > 0 {
			time.Sleep(time.Duration(try) * 200 * time.Millisecond)
		}
		if err = s.AuthStore.CloseAccount(ctx, user.ID); err == nil {
			break
		}
	}
	if err != nil {
		return failed(err)
	}
	_ = s.SessionStore.Delete(ctx, prefixIDToken+user.ID)
	s.clearElevatedToken(ctx, user.ID)
	s.clearEmailAccess(ctx, user.ID)
	s.clearSessionCookies(c)
	slog.InfoContext(ctx, "an account was deleted by its person", "user_id", user.ID)
	return c.Redirect(http.StatusFound, accountDeletedPath)
}

// accountNotDeleted returns to the page, which shows a sentence for the problem.
func (s *Server) accountNotDeleted(c *echo.Context, problem accountDeletionProblem) error {
	return c.Redirect(http.StatusFound, accountDeletionPath+"?"+url.Values{"problem": {string(problem)}}.Encode())
}

// freshlySignedIn reports whether the person signed in for this confirmation. A
// provider can return without a question when the browser has a session there.
func freshlySignedIn(token *oidc.IDToken, now time.Time) bool {
	if token == nil {
		return false
	}
	var claims struct {
		AuthTime int64 `json:"auth_time"`
	}
	if err := token.Claims(&claims); err != nil || claims.AuthTime == 0 {
		return false
	}
	age := now.Sub(time.Unix(claims.AuthTime, 0))
	return age <= elevationWindow && age >= -freshSignInClockTolerance
}

// samePerson reports whether a sign-in belongs to an account. It is the check of every
// step that a fresh sign-in confirms. An account is found by its email address at
// sign-in (service.GetOrCreateUser), so the address counts when the subject differs.
func samePerson(token *oidc.IDToken, user *platauth.User) bool {
	if token == nil {
		return false
	}
	sameProvider := user.OIDCIssuer == "" || user.OIDCIssuer == token.Issuer
	if user.OIDCSub != "" && token.Subject == user.OIDCSub && sameProvider {
		return true
	}
	claims, err := identityFromToken(token, true)
	return err == nil && claims.Email != "" && strings.EqualFold(claims.Email, user.Email)
}

// initCognitoAccount sets what changes a person's sign-in at Cognito. It needs no right
// of the server, only the access of the person.
func (s *Server) initCognitoAccount(cfg ServerConfig) {
	pool, err := auth.CognitoPoolFromIssuer(cfg.OIDCIssuerURL)
	if err != nil {
		slog.Warn("cognito account changes disabled", "error", err)
		return
	}
	client, err := auth.NewCognitoCredentialManager(context.Background(), pool)
	if err != nil {
		slog.Warn("cognito account changes disabled", "error", err)
		return
	}
	s.SignInDeleter = client
	if cfg.CognitoEmailChange {
		s.EmailChanger = client
	}
}
