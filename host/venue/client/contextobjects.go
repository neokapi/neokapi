package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/core/venue"
)

// The context object routes, /api/v1/:ws/:id/context/objects, hold the
// objects a project's context is shared through, in the core/workspace
// layout (log/, blobs/, checkpoints/). The server and this client both read
// the wire shapes and error codes below.

// Error codes the context object routes answer with, in the `code` field of
// the error body.
const (
	// ContextObjectExistsCode answers a put of a name the project holds with
	// other bytes, with status 409.
	ContextObjectExistsCode = "object_exists"
	// ContextObjectMissingCode answers a get of a name the project does not
	// hold, with status 404.
	ContextObjectMissingCode = "no_object"
	// ContextObjectInvalidCode answers a name or a directory outside the
	// context layout, or a blob whose name is not the address of its bytes,
	// with status 400.
	ContextObjectInvalidCode = "invalid_name"
	// ContextObjectNoProjectCode answers a push to a project the server does
	// not hold, with status 404.
	ContextObjectNoProjectCode = "no_project"
	// ContextKeyMismatchCode answers a push whose segments name a project key
	// other than the one the project's context is bound to, or two keys,
	// with status 409.
	ContextKeyMismatchCode = "project_key_mismatch"
	// ContextCheckoutKeyCode answers a push whose segments name a key derived
	// from one checkout (workspace.KeyForCheckout), with status 422.
	ContextCheckoutKeyCode = "checkout_key"
	// ContextOutsideReachCode answers a push carrying a governing operation
	// at a point outside the pusher's coordinates, or one the pusher's
	// permissions do not cover, with status 403.
	ContextOutsideReachCode = "outside_reach"
	// ContextInvalidSegmentCode answers a push with an object under log/
	// that is not a segment of operations of the project, with status 400.
	ContextInvalidSegmentCode = "invalid_segment"
	// ContextOperationConflictCode answers a push carrying an operation id
	// the project holds with other content, with status 409.
	ContextOperationConflictCode = "operation_conflict"
	// ContextGovernanceMovedCode answers, with status 409, a governance write
	// made over governance the project has since replaced: the head it was
	// written over is no longer the head (contextop.RefusedStale).
	ContextGovernanceMovedCode = "governance_moved"
	// ContextPinnedNamespaceCode answers a push carrying a settings write to
	// pinned collections, with status 403.
	ContextPinnedNamespaceCode = "context_pinned_namespace"
	// ContextVerdictCode answers a push carrying a review gate verdict,
	// which only the server records, with status 403.
	ContextVerdictCode = "context_verdict"
	// ContextReservedWriterCode answers a push carrying a segment named
	// under the server's writer name, with status 403.
	ContextReservedWriterCode = "context_reserved_writer"
	// ContextWriterAccountCode answers, with status 403, a push carrying a
	// segment under a writer id whose segments another account pushed. A
	// writer id is one workspace's, and the account that first pushes under
	// it holds it.
	ContextWriterAccountCode = "context_writer_account"
	// ContextOperationOrderCode answers, with status 400, a chained write
	// whose id does not follow the head of its kind or runs ahead of the
	// server's clock (contextop.RefusedOrder).
	ContextOperationOrderCode = "operation_order"
	// ContextForeignActorCode answers, with status 403, a pushed operation
	// recorded as another account's work (contextop.RefusedActor).
	ContextForeignActorCode = "context_foreign_actor"
	// ContextNoWriteCode answers a write by a principal that may not write
	// to the project's context, or by none, with status 403.
	ContextNoWriteCode = "context_no_write"
)

// ContextObjectList is the body of GET /:ws/:id/context/objects?dir=.
//
// A request that carries since, empty or not, is also answered with the
// position to ask from next time, and Names then holds only the names created
// since the position it carried when Changes is set. A server older than
// since ignores it and answers with every name and no position. A position is
// opaque.
type ContextObjectList struct {
	Names    []string `json:"names"`
	Position string   `json:"position,omitempty"`
	Changes  bool     `json:"changes,omitempty"`
}

// ContextObjectBatch is the body of POST /:ws/:id/context/objects. Data
// travels as base64, as encoding/json writes a byte slice.
type ContextObjectBatch struct {
	Objects []ContextObjectWire `json:"objects"`
}

// ContextObjectWire is one object of a batch.
type ContextObjectWire struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// ContextObjectError is a refusal from a context object route: the status and
// the code and details of the error body.
type ContextObjectError struct {
	StatusCode int
	Code       string
	Message    string
	Details    string
}

func (e *ContextObjectError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Details != "" {
		msg += ": " + e.Details
	}
	return fmt.Sprintf("context objects (HTTP %d): %s", e.StatusCode, msg)
}

// Is reports a refusal because another member changed one of the same fields.
func (e *ContextObjectError) Is(target error) bool {
	return target == venue.ErrBothChanged && e.Code == venue.CodeBothChanged
}

// ContextAuthorsMax is the most entries one request asks the authors of.
const ContextAuthorsMax = 200

// ContextAuthorList answers GET /:ws/:id/context/authors?entries=a,b: the
// display name of the member who sent each entry of the project's log, by
// entry id. An entry the project does not hold, and one whose sender has no
// name to show, is left out.
type ContextAuthorList struct {
	Authors map[string]string `json:"authors"`
}

// ContextAuthors names the members who sent entries of the bound project's log.
func (c *Client) ContextAuthors(ctx context.Context, entries []string) (map[string]string, error) {
	if c.workspace == "" {
		return nil, errors.New("a context log is workspace-scoped (use NewWorkspaceClient)")
	}
	target := fmt.Sprintf("%s/api/v1/%s/%s/context/authors?%s", c.baseURL, url.PathEscape(c.workspace), url.PathEscape(c.projectID),
		url.Values{"entries": {strings.Join(entries[:min(len(entries), ContextAuthorsMax)], ",")}}.Encode())
	resp, err := c.contextObjectsDo(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, contextObjectError(resp)
	}
	var out ContextAuthorList
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode the authors of the context log: %w", err)
	}
	return out.Authors, nil
}

// contextObjectsPath is the route prefix of the bound project's context
// objects. The routes are workspace-scoped and take no stream: a project has
// one context, whichever stream a push names.
func (c *Client) contextObjectsPath() (string, error) {
	if c.workspace == "" {
		return "", errors.New("context objects are workspace-scoped (use NewWorkspaceClient)")
	}
	return fmt.Sprintf("%s/api/v1/%s/%s/context/objects", c.baseURL, url.PathEscape(c.workspace), url.PathEscape(c.projectID)), nil
}

// ContextObjectsLocation is where the bound project's context objects are
// served: <server>/<workspace>/<project>.
func (c *Client) ContextObjectsLocation() string {
	return c.baseURL + "/" + c.workspace + "/" + c.projectID
}

// ListContextObjects returns the names under one directory of the context
// layout, sorted.
func (c *Client) ListContextObjects(ctx context.Context, dir string) ([]string, error) {
	out, err := c.listContextObjects(ctx, url.Values{"dir": {dir}})
	return out.Names, err
}

// ListContextObjectsSince returns the names created under dir since a
// position an earlier answer gave, with the position to ask from next time.
// An empty since lists every name, and so does a server that does not
// recognise the position or is older than it (ContextObjectList.Changes).
func (c *Client) ListContextObjectsSince(ctx context.Context, dir, since string) (ContextObjectList, error) {
	return c.listContextObjects(ctx, url.Values{"dir": {dir}, "since": {since}})
}

func (c *Client) listContextObjects(ctx context.Context, query url.Values) (ContextObjectList, error) {
	base, err := c.contextObjectsPath()
	if err != nil {
		return ContextObjectList{}, err
	}
	resp, err := c.contextObjectsDo(ctx, http.MethodGet, base+"?"+query.Encode(), nil)
	if err != nil {
		return ContextObjectList{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ContextObjectList{}, contextObjectError(resp)
	}
	var out ContextObjectList
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ContextObjectList{}, fmt.Errorf("decode the context object list: %w", err)
	}
	return out, nil
}

// GetContextObject returns one object's bytes, reading at most limit+1 bytes
// so a caller can refuse an object larger than it takes.
func (c *Client) GetContextObject(ctx context.Context, name string, limit int64) ([]byte, error) {
	base, err := c.contextObjectsPath()
	if err != nil {
		return nil, err
	}
	resp, err := c.contextObjectsDo(ctx, http.MethodGet, base+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, contextObjectError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read context object %s: %w", name, err)
	}
	return data, nil
}

// ContextObjectsPushed is what the server answers a batch with when the
// batch left something to a reviewer, or changed a governed rule without one.
type ContextObjectsPushed struct {
	// Terms is set when governed terms wait for review: the change-set they
	// wait in, and the terms (its ChangesetID and Waiting).
	Terms *venue.PushTermsOutcome `json:"terms"`
	// LeftToReview, OutsideRegion and InEffect are venue.PushLedgerOutcome's,
	// for this batch.
	LeftToReview  []string `json:"left_to_review,omitempty"`
	OutsideRegion []string `json:"outside_region,omitempty"`
	InEffect      []string `json:"in_effect,omitempty"`
}

// PutContextObjects writes one batch of objects, which the server writes in
// one transaction. It returns what waits for review because of the batch,
// nil when nothing does.
func (c *Client) PutContextObjects(ctx context.Context, objs []ContextObjectWire) (*ContextObjectsPushed, error) {
	base, err := c.contextObjectsPath()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(ContextObjectBatch{Objects: objs})
	if err != nil {
		return nil, fmt.Errorf("encode the context object batch: %w", err)
	}
	resp, err := c.contextObjectsDo(ctx, http.MethodPost, base, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		var out ContextObjectsPushed
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return nil, fmt.Errorf("read what the server answered the context object batch: %w", err)
		}
		return &out, nil
	default:
		return nil, contextObjectError(resp)
	}
}

// contextObjectsDo sends one request through the transport, which refreshes
// an expired access token and replays the request once. The one write on these
// routes is a batch of objects. A second one changes nothing, because each
// operation in it has an id.
func (c *Client) contextObjectsDo(ctx context.Context, method, target string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.Do(sameEffect(req))
}

// contextObjectError reads a refusal's error body.
func contextObjectError(resp *http.Response) error { return contextObjectRefusal(resp) }

// contextObjectRefusal reads a refusal's error body.
func contextObjectRefusal(resp *http.Response) *ContextObjectError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var env struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Details string `json:"details"`
		Code    string `json:"code"`
	}
	e := &ContextObjectError{StatusCode: resp.StatusCode}
	if json.Unmarshal(raw, &env) == nil {
		e.Code, e.Details = env.Code, env.Details
		e.Message = env.Message
		if e.Message == "" {
			e.Message = env.Error
		}
	} else {
		e.Message = strings.TrimSpace(string(raw))
	}
	return e
}
