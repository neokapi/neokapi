package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/termtext"
)

// defaultClientTimeout is the read/connect timeout applied to all sync operations.
const defaultClientTimeout = 120 * time.Second

// slowestUpload is the bytes per second (1 Mbit/s) at which a request's body
// still arrives in time. The time limit of a request with a body is longer by
// the time the body takes at this speed.
const slowestUpload = 125_000

// Transport is the HTTP plumbing shared by every client of the Bowrain REST
// API: the server base URL, the credentials, and a request path that refreshes
// an expired access token and replays the request once.
//
// It is a separate type because the surfaces built on it are separate: the sync
// client is bound to one project, while the editor client browses many
// workspaces and holds only a token. Both need the same 401-refresh-retry
// behaviour, and neither should own a second copy of it.
//
// A transport is safe for concurrent use. Requests that meet an expired
// access token at the same time refresh it once: the server rotates the
// refresh token on each use and revokes the sign-in when a rotated token is
// presented again, so a second refresh with the same token would sign the
// person out.
type Transport struct {
	baseURL    string
	claimToken string // ClaimToken for unclaimed projects
	httpClient *http.Client

	mu             sync.Mutex                         // guards authToken and refreshToken
	authToken      string                             // JWT bearer token
	refreshToken   string                             // opaque refresh token for auto-refresh
	onTokenRefresh func(newAccess, newRefresh string) // callback after successful refresh
	tokenSource    func() (access, refresh string, ok bool)

	refreshMu sync.Mutex // serializes refreshes
}

// RefreshError is a refresh of the access token that failed. StatusCode is
// the refresh endpoint's HTTP status, 0 when no response came back. The
// stored sign-in no longer works, so the person signs in again.
type RefreshError struct {
	StatusCode int
	Err        error
}

func (e *RefreshError) Error() string { return "token refresh failed: " + e.Err.Error() }

func (e *RefreshError) Unwrap() error { return e.Err }

// ClaimRefusedError is a claim token the server no longer takes: the project
// has been claimed, or the token has expired. The server does not say which.
type ClaimRefusedError struct {
	// ServerURL is the server that refused the token.
	ServerURL string
}

func (e *ClaimRefusedError) Error() string {
	return "the project has been claimed since this checkout was connected, or its claim token has expired: run `kapi auth login --server " +
		termtext.ShellArg(e.ServerURL) + "`, then `kapi auth claim` to connect this checkout to the claimed project"
}

// NewTransport creates a bearer-authenticated transport against serverURL.
func NewTransport(serverURL, authToken string) *Transport {
	return &Transport{
		baseURL:    strings.TrimRight(serverURL, "/"),
		authToken:  authToken,
		httpClient: &http.Client{Timeout: defaultClientTimeout},
	}
}

// BaseURL returns the server base URL with any trailing slash removed.
func (t *Transport) BaseURL() string { return t.baseURL }

// SetAuthToken updates the bearer token used for authentication. It is used
// after a token refresh or re-login.
func (t *Transport) SetAuthToken(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.authToken = token
}

// tokens answers the access and refresh tokens the transport holds now.
func (t *Transport) tokens() (access, refresh string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.authToken, t.refreshToken
}

// SetRefreshToken configures auto-refresh with the given refresh token.
// The onRefresh callback is called after a successful token refresh so the
// caller can persist the new tokens.
func (t *Transport) SetRefreshToken(token string, onRefresh func(newAccess, newRefresh string)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshToken = token
	t.onTokenRefresh = onRefresh
}

// SetTokenSource names where the sign-in is kept, such as the OS keychain.
// The transport reads it before each refresh: another process holding the
// same sign-in may have refreshed it, which consumed the refresh token this
// transport holds, and presenting a consumed token revokes the sign-in. When
// the source holds another refresh token, the transport takes the source's
// pair and refreshes with it. ok is false when the source holds no sign-in
// for this server.
func (t *Transport) SetTokenSource(source func() (access, refresh string, ok bool)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tokenSource = source
}

// RefuseRedirectsOffServer makes the transport refuse a redirect to any scheme
// or host other than the server's own. Go drops the Authorization header on a
// redirect to another host, and keeps it on one to another port of the same
// host or to a subdomain, so a caller holding a sign-in for one server pins
// its requests to that server.
func (t *Transport) RefuseRedirectsOffServer() {
	base, err := url.Parse(t.baseURL)
	t.httpClient.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if err != nil || req.URL.Scheme != base.Scheme || req.URL.Host != base.Host {
			return fmt.Errorf("stopped a redirect to %s://%s: requests go only to %s", req.URL.Scheme, req.URL.Host, t.baseURL)
		}
		return nil
	}
}

// ApplyAuth adds authorization headers. Callers that build their own request
// and send it on their own http.Client — a long-lived SSE stream, say — use
// this to authenticate it.
func (t *Transport) ApplyAuth(req *http.Request) {
	t.applyAuth(req)
}

// applyAuth adds the authorization header and answers the access token it
// carries, empty for a claim token or none.
func (t *Transport) applyAuth(req *http.Request) string {
	access, _ := t.tokens()
	if access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
		return access
	}
	if t.claimToken != "" {
		req.Header.Set("Authorization", "ClaimToken "+t.claimToken)
	}
	return ""
}

// Do executes an HTTP request and automatically retries once with a refreshed
// access token when the server returns 401 Unauthorized. The body of the retry
// comes from req.GetBody, and a body without one is buffered first. A refused
// claim token is a *ClaimRefusedError, an address that the workspace has given
// up is a *WorkspaceMovedError, and a change in a workspace that is read-only is
// a *WorkspaceReadOnlyError. With WithRepeats in its context, the request is
// also repeated while the server is away.
func (t *Transport) Do(req *http.Request) (*http.Response, error) {
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("buffer request body: %w", err)
		}
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		req.Body, _ = req.GetBody()
		req.ContentLength = int64(len(body))
	}

	hc := t.clientFor(req)
	sent := t.applyAuth(req)
	resp, err := send(hc, req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized && sent == "" && t.claimToken != "" {
		resp.Body.Close()
		return nil, &ClaimRefusedError{ServerURL: t.baseURL}
	}

	// Auto-refresh on 401 if we have a refresh token.
	if _, refresh := t.tokens(); resp.StatusCode == http.StatusUnauthorized && refresh != "" && sent != "" {
		resp.Body.Close()

		if refreshErr := t.refreshAfter(req.Context(), sent); refreshErr != nil {
			return nil, refreshErr
		}

		// Retry the original request with the new token and replayed body.
		retryReq, ok := again(req)
		if !ok {
			return nil, fmt.Errorf("%s %s: read the request body again", req.Method, req.URL.Path)
		}
		t.ApplyAuth(retryReq)
		if resp, err = send(hc, retryReq); err != nil {
			return nil, err
		}
	}

	op := req.Method + " " + req.URL.Path
	if resp, err = movedAnswer(resp, op); err != nil {
		return nil, err
	}
	return readOnlyAnswer(resp, op)
}

// clientFor returns the HTTP client for req, with a longer time limit for a
// large body (slowestUpload).
func (t *Transport) clientFor(req *http.Request) *http.Client {
	more := time.Duration(max(req.ContentLength, 0)) * time.Second / slowestUpload
	if t.httpClient.Timeout == 0 || more < time.Second {
		return t.httpClient
	}
	hc := *t.httpClient
	hc.Timeout += more
	return &hc
}

// DoJSON issues a request against an absolute path under the server base URL,
// optionally sending a JSON body and decoding a JSON response. It accepts any
// 2xx status. A nil out skips decoding (for 204 responses).
func (t *Transport) DoJSON(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := t.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := t.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", strings.TrimPrefix(path, "/"), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return NewStatusError(strings.TrimPrefix(path, "/"), resp.StatusCode, respBody)
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode %s response: %w", strings.TrimPrefix(path, "/"), err)
		}
	}
	return nil
}

// refreshAfter refreshes the access token a request was refused with. A
// refresh another request finished while this one waited has already
// replaced that token, and the request then retries with the new one.
func (t *Transport) refreshAfter(ctx context.Context, refused string) error {
	t.refreshMu.Lock()
	defer t.refreshMu.Unlock()
	if access, _ := t.tokens(); access != refused {
		return nil
	}
	t.mu.Lock()
	source := t.tokenSource
	t.mu.Unlock()
	if source != nil {
		if access, refresh, ok := source(); ok && refresh != "" {
			t.mu.Lock()
			if refresh != t.refreshToken {
				t.authToken, t.refreshToken = access, refresh
			}
			t.mu.Unlock()
		}
	}
	return t.doRefresh(ctx)
}

// doRefresh calls the /api/v1/auth/refresh endpoint to obtain a new access
// token and a rotated refresh token. A failure is a *RefreshError. It is not
// marked with sameEffect: the server uses up the refresh token, and revokes the
// sign-in when a used one arrives again.
func (t *Transport) doRefresh(ctx context.Context) error {
	_, refresh := t.tokens()
	body, _ := json.Marshal(map[string]string{"refresh_token": refresh})
	refreshURL := t.baseURL + "/api/v1/auth/refresh"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, refreshURL, bytes.NewReader(body))
	if err != nil {
		return &RefreshError{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := send(t.httpClient, req)
	if err != nil {
		return &RefreshError{Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &RefreshError{StatusCode: resp.StatusCode, Err: fmt.Errorf("refresh failed with HTTP %d", resp.StatusCode)}
	}

	var tokenResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return &RefreshError{StatusCode: resp.StatusCode, Err: err}
	}

	t.mu.Lock()
	t.authToken = tokenResp.AccessToken
	t.refreshToken = tokenResp.RefreshToken
	onRefresh := t.onTokenRefresh
	t.mu.Unlock()
	if onRefresh != nil {
		onRefresh(tokenResp.AccessToken, tokenResp.RefreshToken)
	}
	return nil
}
