package client

import (
	"encoding/json"
	"net/http"
)

// workspaceReadOnlyCode is the code of a 403 for a change in a workspace whose
// trial or subscription has ended.
const workspaceReadOnlyCode = "workspace_read_only"

// WorkspaceReadOnlyError is a change that the server rejected because the trial
// or the subscription of the workspace has ended. Nothing was written, and the
// same request is rejected until the owner subscribes. Its text is the server's
// sentence, which states what to do. It unwraps to the *StatusError of the answer.
type WorkspaceReadOnlyError struct{ rejected *StatusError }

func (e *WorkspaceReadOnlyError) Error() string {
	if e.rejected.Message == "" {
		return "this workspace is read-only"
	}
	return e.rejected.Message
}

func (e *WorkspaceReadOnlyError) Unwrap() error { return e.rejected }

// readOnlyAnswer returns a *WorkspaceReadOnlyError for the answer of a workspace
// that is read-only, and the answer as it came otherwise.
func readOnlyAnswer(resp *http.Response, op string) (*http.Response, error) {
	if resp.StatusCode != http.StatusForbidden {
		return resp, nil
	}
	raw := peekBody(resp)
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Code != workspaceReadOnlyCode {
		return resp, nil
	}
	resp.Body.Close()
	return nil, &WorkspaceReadOnlyError{rejected: NewStatusError(op, resp.StatusCode, raw)}
}
