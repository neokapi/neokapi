package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The app's user sign-in. A person authorizes the GitHub App with their own
// account, and the server asks GitHub which of the app's installations that
// person administers. That answer is the evidence a workspace may use an
// installation: an installation id on its own proves nothing, because the app
// can mint a token for any of its installations.
//
// The user's token is used for these calls only. It is never stored, and it is
// revoked once the answer is in.

// SetOAuthClient sets the app's OAuth client id and secret, which the user
// sign-in needs. Without them, UserSignInURL and AdministeredInstallations fail.
func (a *GitHubApp) SetOAuthClient(clientID, clientSecret string) {
	a.clientID = clientID
	a.clientSecret = clientSecret
}

// UserSignInEnabled reports whether the app has the OAuth client the user
// sign-in needs.
func (a *GitHubApp) UserSignInEnabled() bool {
	return a.clientID != "" && a.clientSecret != ""
}

// webBase is where GitHub's browser pages and OAuth endpoints live.
func (a *GitHubApp) webBase() string {
	if a.oauthBase != "" {
		return a.oauthBase
	}
	return "https://" + a.WebHost()
}

// SetOAuthBase overrides where the OAuth endpoints live, for a test server.
func (a *GitHubApp) SetOAuthBase(u string) { a.oauthBase = strings.TrimSuffix(u, "/") }

// UserSignInURL is the GitHub page where a person authorizes the app. GitHub
// returns them to redirectURI with a code and the state.
func (a *GitHubApp) UserSignInURL(redirectURI, state string) (string, error) {
	if !a.UserSignInEnabled() {
		return "", errors.New("github app: user sign-in needs GITHUB_APP_CLIENT_ID and GITHUB_APP_CLIENT_SECRET")
	}
	q := url.Values{}
	q.Set("client_id", a.clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("allow_signup", "false")
	return a.webBase() + "/login/oauth/authorize?" + q.Encode(), nil
}

// AdministeredInstallation is an installation of the app that the signed-in
// GitHub user administers.
type AdministeredInstallation struct {
	ID          int64
	Account     string
	AccountType string // "Organization" or "User"
}

// AdministeredInstallations exchanges the sign-in code for a user token and
// returns the app's installations that user administers: those on their own
// account, and those on an organization they own. Membership alone, or write
// access to a repository, is not enough.
func (a *GitHubApp) AdministeredInstallations(ctx context.Context, code, redirectURI string) (string, []AdministeredInstallation, error) {
	if !a.UserSignInEnabled() {
		return "", nil, errors.New("github app: user sign-in is not configured")
	}
	tok, err := a.exchangeCode(ctx, code, redirectURI)
	if err != nil {
		return "", nil, err
	}
	defer a.revokeUserToken(context.WithoutCancel(ctx), tok)

	var user struct {
		Login string `json:"login"`
	}
	if err := a.doUser(ctx, tok, a.api()+"/user", &user); err != nil {
		return "", nil, err
	}
	var out []AdministeredInstallation
	for page := 1; page <= 10; page++ {
		var resp struct {
			Installations []struct {
				ID      int64 `json:"id"`
				Account struct {
					Login string `json:"login"`
					Type  string `json:"type"`
				} `json:"account"`
			} `json:"installations"`
		}
		if err := a.doUser(ctx, tok, fmt.Sprintf("%s/user/installations?per_page=100&page=%d", a.api(), page), &resp); err != nil {
			return "", nil, err
		}
		for _, inst := range resp.Installations {
			admin, err := a.administers(ctx, tok, user.Login, inst.Account.Login, inst.Account.Type)
			if err != nil {
				return "", nil, err
			}
			if admin {
				out = append(out, AdministeredInstallation{ID: inst.ID, Account: inst.Account.Login, AccountType: inst.Account.Type})
			}
		}
		if len(resp.Installations) < 100 {
			break
		}
	}
	return user.Login, out, nil
}

// administers reports whether the user administers the account an
// installation sits on: it is their own account, or they are an owner of the
// organization.
func (a *GitHubApp) administers(ctx context.Context, tok, login, account, accountType string) (bool, error) {
	if accountType != "Organization" {
		return strings.EqualFold(login, account), nil
	}
	var m struct {
		State string `json:"state"`
		Role  string `json:"role"`
	}
	err := a.doUser(ctx, tok, fmt.Sprintf("%s/user/memberships/orgs/%s", a.api(), url.PathEscape(account)), &m)
	var se *statusError
	if errors.As(err, &se) && (se.code == http.StatusNotFound || se.code == http.StatusForbidden) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return m.State == "active" && m.Role == "admin", nil
}

type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return e.msg }

func (a *GitHubApp) exchangeCode(ctx context.Context, code, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("client_id", a.clientID)
	form.Set("client_secret", a.clientSecret)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.webBase()+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return "", fmt.Errorf("github sign-in: %s", resp.Status)
	}
	if out.AccessToken == "" {
		// GitHub answers 200 with an error field for a bad or used code.
		return "", fmt.Errorf("github sign-in: %s %s", out.Error, out.Description)
	}
	return out.AccessToken, nil
}

func (a *GitHubApp) doUser(ctx context.Context, tok, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &statusError{code: resp.StatusCode, msg: fmt.Sprintf("github GET %s: %s: %s", u, resp.Status, strings.TrimSpace(string(msg)))}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// revokeUserToken deletes the user token once the installations are read, so
// nothing holds a credential for the person's GitHub account. Best effort.
func (a *GitHubApp) revokeUserToken(ctx context.Context, tok string) {
	body, _ := json.Marshal(map[string]string{"access_token": tok})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		fmt.Sprintf("%s/applications/%s/token", a.api(), url.PathEscape(a.clientID)), strings.NewReader(string(body)))
	if err != nil {
		return
	}
	req.SetBasicAuth(a.clientID, a.clientSecret)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if resp, err := a.http.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}
