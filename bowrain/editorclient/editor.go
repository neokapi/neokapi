// Package editorclient is the REST/SSE client the Bowrain Desktop shell uses
// to manage its session with a server: the reachability probe, the user's
// workspaces, the project change-event stream, and presence. Everything else
// the shell shows goes through the web app's own REST adapter.
//
// It is distinct from the venue sync client, which drives one project's local
// work. The two share only HTTP plumbing, through an embedded client.Transport.
package editorclient

import (
	"context"
	"net/http"

	"github.com/neokapi/neokapi/host/venue/client"
)

// EditorClient reaches the session surface of the Bowrain REST API. Unlike the
// sync client (which is scoped to a single project by its constructor), its
// methods take the workspace slug and project id as explicit arguments: the
// desktop connects to one server but browses many workspaces and projects.
type EditorClient struct {
	*client.Transport
}

// New creates a client for the session surface. It holds only a base URL and
// bearer token; workspace and project are passed per call, so it is not bound
// to a single project like the sync clients.
func New(serverURL, authToken string) *EditorClient {
	return &EditorClient{Transport: client.NewTransport(serverURL, authToken)}
}

// EditorWorkspace mirrors a workspace from GET /api/v1/workspaces.
type EditorWorkspace struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description"`
	LogoURL     string `json:"logo_url"`
	Role        string `json:"role"`
}

// ---------------------------------------------------------------------------
// Reachability
// ---------------------------------------------------------------------------

// Ping asks the server for the authenticated user's own profile. It answers two
// questions in one round trip: the server is reachable, and it accepts this
// client's credentials. A dead network fails with a transport error; a rejected
// session fails with a 401 StatusError, after the transport has spent its one
// refresh attempt. Callers that must know whether a connection is real, rather
// than assumed from a stored token, use this.
//
// Pass a context with a short deadline: a probe that hangs is a probe that
// stalls whatever is waiting on it.
func (c *EditorClient) Ping(ctx context.Context) error {
	return c.DoJSON(ctx, http.MethodGet, "/api/v1/auth/me", nil, nil, nil)
}

// ---------------------------------------------------------------------------
// Workspaces
// ---------------------------------------------------------------------------

// ListWorkspaces returns all workspaces the authenticated user belongs to.
func (c *EditorClient) ListWorkspaces(ctx context.Context) ([]EditorWorkspace, error) {
	var out []EditorWorkspace
	if err := c.DoJSON(ctx, http.MethodGet, "/api/v1/workspaces", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
