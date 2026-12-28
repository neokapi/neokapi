package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/neokapi/neokapi/host/venue/schema"
)

// workspaceMovedCode is the code of a 404 for an address that the caller's
// workspace has given up.
const workspaceMovedCode = "workspace_moved"

// WorkspaceMovedError is a request to an address that the workspace has given
// up. The server tells a member of the workspace where it is now. It unwraps
// to the *StatusError of the answer.
type WorkspaceMovedError struct {
	// Address is the present address (slug) of the workspace.
	Address string
	// URL is the client's project at that address, as server.url in kapi.yaml
	// names it. It is empty for a request that belongs to no project.
	URL string

	refused *StatusError
}

func (e *WorkspaceMovedError) Error() string {
	if e.URL == "" {
		return fmt.Sprintf("this workspace is now at %q", e.Address)
	}
	return "this workspace has a new address: change server.url in kapi.yaml to " + e.URL
}

func (e *WorkspaceMovedError) Unwrap() error { return e.refused }

// Do sends a request as Transport.Do does. The error for a workspace that has
// moved names the project at its present address.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.Transport.Do(req)
	if moved, ok := errors.AsType[*WorkspaceMovedError](err); ok {
		moved.URL = schema.FormatProjectURL(c.baseURL, moved.Address, c.projectID)
	}
	return resp, err
}

// movedAnswer returns a *WorkspaceMovedError for an answer that says so, and
// the answer as it came otherwise.
func movedAnswer(resp *http.Response, op string) (*http.Response, error) {
	if resp.StatusCode != http.StatusNotFound {
		return resp, nil
	}
	raw := peekBody(resp)
	var body struct {
		Error   string `json:"error"`
		Address string `json:"address"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Error == workspaceMovedCode && isAddress(body.Address) {
		resp.Body.Close()
		return nil, &WorkspaceMovedError{Address: body.Address, refused: NewStatusError(op, resp.StatusCode, raw)}
	}
	return resp, nil
}

// maxPeek is the most of an answer's body that is read to find out what it is.
const maxPeek = 4096

// peekBody returns the start of an answer's body, and leaves the whole body for
// the next reader.
func peekBody(resp *http.Response) []byte {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxPeek))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), resp.Body), resp.Body}
	return raw
}

// isAddress reports whether s has the form of a workspace's address. The value
// is printed, and a server could send anything.
func isAddress(s string) bool {
	return s != "" && len(s) <= 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}
