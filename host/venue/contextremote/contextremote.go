// Package contextremote keeps a project's shared context on the Bowrain
// project the recipe's `server:` block connects to.
//
// Each object of the context layout (core/workspace) is one context object of
// the project, read and written through the server's context object routes.
// The server creates an object once and refuses other bytes under a name it
// holds, which is all the layout asks of a store. The sign-in is the one
// `kapi auth login` keeps in the OS keychain, or KAPI_SERVER_TOKEN in CI.
//
// The package links no host runtime, so the server's tests drive the remote
// against the real routes without taking on the host's dependencies.
// host/venue/contextbackend registers it as the "server" backend.
package contextremote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
)

// projectURLEnvVar redirects a connected recipe at another project without
// editing it, as it does for `kapi push` (host/venue/schema.ProjectURLEnvVar).
// The schema package registers the platform's recipe keys on import, which a
// binary linking this package must not take on, so the name is spelt here and
// a test holds the two equal.
const projectURLEnvVar = "KAPI_SERVER_PROJECT_URL"

// maxBatchBytes bounds the object bytes of one push request. The server reads
// a request body of at most 50 MB, and base64 grows the bytes by a third.
const maxBatchBytes = 24 << 20

// maxSingleObject is the largest object one request can carry: the 50 MB
// body limit less a third for base64 and room for the JSON around it. A
// larger object would be refused with 413 on every push, so Put refuses it
// before sending anything.
const maxSingleObject = (50<<20)*3/4 - 64<<10

// Options place the remote.
type Options struct {
	// URL is the recipe's compound project URL,
	// <server>/<workspace>/<project>.
	URL string
	// Token, when set, is the bearer token every request carries, in place of
	// the stored sign-in. Tests set it; a recipe never does.
	Token string
}

// Remote is a project's context objects on a Bowrain server.
type Remote struct {
	server, workspace, project string
	token                      string

	once      sync.Once
	client    *apiclient.Client
	clientErr error

	// oneAtATime is set once the server answers that it has no read route,
	// so later reads go straight to one Get each.
	oneAtATime atomic.Bool

	// waiting is what the latest batch left waiting for review: the server
	// answers each batch with every governed term of the pusher's that
	// waits, or with no content when none does, so the latest answer holds
	// them all.
	mu      sync.Mutex
	waiting *venue.PushTermsOutcome
	// left collects the rules the batches answered and left with a reviewer,
	// until LeftToReview reads them, outside the terms they put outside the
	// sender's region, until OutsideRegion does, and inEffect what they changed
	// without a reviewer, until InEffect does: the server names each only in
	// the answer to the batch that carried it.
	left, outside, inEffect []string
}

// InEffect names the terms and rules changed through the remote since the last
// call that took effect without a reviewer, because their sender owns the
// workspace and nobody else could approve them.
func (r *Remote) InEffect() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	inEffect := r.inEffect
	r.inEffect = nil
	return inEffect
}

// OutsideRegion names the terms sent through the remote since the last call
// for a point outside the region their sender manages terms in, whose changes
// the server recorded as suggestions.
func (r *Remote) OutsideRegion() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	outside := r.outside
	r.outside = nil
	return outside
}

// LeftToReview names the rules answered through the remote since the last
// call whose answer the server recorded as a suggestion, because a change
// somebody else sent to them waits for a reviewer.
func (r *Remote) LeftToReview() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	left := r.left
	r.left = nil
	return left
}

// WaitingForReview names the governed terms the latest push through the
// remote left waiting for review, the change-set they wait in, and the page
// that reviews it. It returns nothing when nothing waits.
func (r *Remote) WaitingForReview() (terms []string, changesetID, link string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting == nil || r.waiting.ChangesetID == "" || len(r.waiting.Waiting) == 0 {
		return nil, "", ""
	}
	id := r.waiting.ChangesetID
	return slices.Clone(r.waiting.Waiting), id, fmt.Sprintf("%s/%s/context/changes/%s", strings.TrimRight(r.server, "/"), r.workspace, url.PathEscape(id))
}

// New places a remote on the project the URL names. It reaches nothing: the
// sign-in is read at the first request, so reading a project's sync state
// opens no keychain.
func New(o Options) (*Remote, error) {
	raw := o.URL
	if v := strings.TrimSpace(os.Getenv(projectURLEnvVar)); v != "" {
		raw = v
	}
	server, ws, pid, err := parseProjectURL(raw)
	if err != nil {
		return nil, err
	}
	return &Remote{server: server, workspace: ws, project: pid, token: o.Token}, nil
}

// parseProjectURL splits <server>/<workspace>/<project>. A project with no
// workspace has no context objects: the routes are workspace-scoped.
func parseProjectURL(raw string) (server, ws, pid string, err error) {
	u, perr := url.Parse(strings.TrimSpace(raw))
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", "", fmt.Errorf("bowrain: %q is not a project URL (expected <server>/<workspace>/<project>)", raw)
	}
	// Every request carries a bearer token, so it travels over TLS unless it
	// never leaves this machine.
	if u.Scheme == "http" && !config.IsLoopbackHost(u.Hostname()) {
		return "", "", "", fmt.Errorf("bowrain: %s sends the sign-in unencrypted: give server.url an https:// address (http:// is taken for localhost only)", raw)
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return "", "", "", fmt.Errorf("bowrain: %q does not name a project (expected <server>/<workspace>/<project>)", raw)
	}
	if segments[0] == "projects" {
		return "", "", "", fmt.Errorf("bowrain: %s is not in a workspace, and a project shares its context on Bowrain once it is: claim it into one with `kapi auth claim`", raw)
	}
	return config.NormalizeServerURL(u.Scheme + "://" + u.Host), segments[0], segments[1], nil
}

// api builds the client on first use, with the stored sign-in.
func (r *Remote) api() (*apiclient.Client, error) {
	r.once.Do(func() {
		if r.token != "" {
			r.client = apiclient.NewWorkspaceClient(r.server, r.workspace, r.project, r.token)
			r.client.RefuseRedirectsOffServer()
			return
		}
		// The recipe names the server, and anyone can write a recipe. The
		// stored tokens go only to the server the sign-in itself names
		// (config.SignInFor); a sign-in that names none is refused rather
		// than trusted.
		auth, _, err := config.SignInFor(r.server)
		switch {
		case errors.Is(err, config.ErrServerURLConflict):
			r.clientErr = fmt.Errorf("bowrain: %w", err)
			return
		case errors.Is(err, config.ErrNoSignInForServer):
			r.clientErr = fmt.Errorf("bowrain: the stored sign-in does not name %s: run `kapi auth login` against it (in CI, set KAPI_SERVER_URL beside KAPI_SERVER_TOKEN)", r.server)
			return
		case err != nil:
			r.clientErr = fmt.Errorf("%w: bowrain: no sign-in for %s: run `kapi auth login` (or set KAPI_SERVER_TOKEN in CI)", workspace.ErrRemoteUnreachable, r.server)
			return
		}
		c := apiclient.NewWorkspaceClient(r.server, r.workspace, r.project, auth.AccessToken)
		c.RefuseRedirectsOffServer()
		if auth.RefreshToken != "" {
			c.SetRefreshToken(auth.RefreshToken, func(newAccess, newRefresh string) {
				auth.AccessToken, auth.RefreshToken = newAccess, newRefresh
				_ = config.SaveAuth(*auth)
			})
		}
		r.client = c
	})
	return r.client, r.clientErr
}

// DescriptorKind is the kind the remote describes itself by. The workspace
// keys its sync state by kind and location (workspace.RemoteDescriptor.ID),
// so the value is persisted on every machine that has synced: renaming it
// would forget what each one already pushed and pulled. It names this
// implementation of the remote, not the recipe key.
const DescriptorKind = "bowrain"

// Describe reports the project. The venue judges every operation pushed to
// it and records its own verdicts, so the remote is governed.
func (r *Remote) Describe() workspace.RemoteDescriptor {
	return workspace.RemoteDescriptor{
		Kind: DescriptorKind, Location: r.server + "/" + r.workspace + "/" + r.project, Governed: true,
	}
}

// List reads the names under one directory of the layout.
func (r *Remote) List(ctx context.Context, dir string) ([]string, error) {
	listing, err := r.list(dir, func(c *apiclient.Client) (apiclient.ContextObjectList, error) {
		names, err := c.ListContextObjects(ctx, dir)
		return apiclient.ContextObjectList{Names: names}, err
	})
	return listing.Names, err
}

// ListSince implements workspace.RemoteChanges. A server older than listing
// from a position answers with every name and no position.
func (r *Remote) ListSince(ctx context.Context, dir, since string) (workspace.Listing, error) {
	return r.list(dir, func(c *apiclient.Client) (apiclient.ContextObjectList, error) {
		return c.ListContextObjectsSince(ctx, dir, since)
	})
}

var _ workspace.RemoteChanges = (*Remote)(nil)

// list checks dir, makes the request and keeps the names of the layout.
func (r *Remote) list(dir string, request func(*apiclient.Client) (apiclient.ContextObjectList, error)) (workspace.Listing, error) {
	switch dir {
	case workspace.RemoteLogDir, workspace.RemoteBlobDir, workspace.RemoteCheckpointsDir, workspace.RemoteJudgedDir:
	default:
		return workspace.Listing{}, fmt.Errorf("bowrain: %q is not a directory of the context layout", dir)
	}
	c, err := r.api()
	if err != nil {
		return workspace.Listing{}, err
	}
	answer, err := request(c)
	var refused *apiclient.ContextObjectError
	if dir == workspace.RemoteJudgedDir && errors.As(err, &refused) &&
		refused.StatusCode == http.StatusBadRequest && refused.Code == apiclient.ContextObjectInvalidCode {
		// A server older than the admitted markers refuses the directory.
		return workspace.Listing{}, workspace.ErrNoJudgements
	}
	if err != nil {
		return workspace.Listing{}, r.refusal("list", dir, err)
	}
	out := answer.Names[:0]
	for _, name := range answer.Names {
		if (workspace.ValidObjectName(name) || workspace.ValidJudgementName(name)) && strings.HasPrefix(name, dir) {
			out = append(out, name)
		}
	}
	return workspace.Listing{Names: out, Position: answer.Position, Changes: answer.Changes}, nil
}

// Authors names, by entry id, the members who sent the entries of the
// project's log. An entry the server names nobody for is left out.
func (r *Remote) Authors(ctx context.Context, entries []string) (map[string]string, error) {
	c, err := r.api()
	if err != nil {
		return nil, err
	}
	return c.ContextAuthors(ctx, entries)
}

// Get reads one object, refusing one larger than a blob may be.
func (r *Remote) Get(ctx context.Context, name string) ([]byte, error) {
	if !workspace.ValidObjectName(name) && !workspace.ValidJudgementName(name) {
		return nil, fmt.Errorf("bowrain: %q is not a name in the context layout", name)
	}
	c, err := r.api()
	if err != nil {
		return nil, err
	}
	data, err := c.GetContextObject(ctx, name, workspace.MaxBlobSize)
	if err != nil {
		return nil, r.refusal("read", name, err)
	}
	if len(data) > workspace.MaxBlobSize {
		return nil, fmt.Errorf("bowrain: %s is larger than any object of the context layout", name)
	}
	return data, nil
}

// GetMany reads the named objects in one request each thousand
// (workspace.RemoteReader), refusing one larger than a blob may be. A server
// older than the read route is read one object at a time.
func (r *Remote) GetMany(ctx context.Context, names []string, fn func(name string, data []byte) error) error {
	for _, name := range names {
		if !workspace.ValidObjectName(name) && !workspace.ValidJudgementName(name) {
			return fmt.Errorf("bowrain: %q is not a name in the context layout", name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	if r.oneAtATime.Load() {
		return r.getEach(ctx, names, fn)
	}
	c, err := r.api()
	if err != nil {
		return err
	}
	sorted := slices.Sorted(slices.Values(names))
	next := 0
	err = c.ReadContextObjects(ctx, sorted, workspace.MaxBlobSize, func(name string, data []byte) error {
		i, ok := slices.BinarySearch(sorted, name)
		if !ok || i < next {
			return fmt.Errorf("bowrain: the server sent %s, which the read did not ask for in that order", name)
		}
		if i > next {
			// The names between are ones the project does not hold.
			return fmt.Errorf("%w: %s", workspace.ErrNoObject, sorted[next])
		}
		next = i + 1
		return fn(name, data)
	})
	if errors.Is(err, apiclient.ErrNoContextObjectRead) {
		r.oneAtATime.Store(true)
		return r.getEach(ctx, sorted[next:], fn)
	}
	if err != nil {
		if errors.Is(err, workspace.ErrNoObject) {
			return err
		}
		return r.refusal("read", sorted[next], err)
	}
	if next < len(sorted) {
		return fmt.Errorf("%w: %s", workspace.ErrNoObject, sorted[next])
	}
	return nil
}

var _ workspace.RemoteReader = (*Remote)(nil)

// getEach reads the named objects one Get each.
func (r *Remote) getEach(ctx context.Context, names []string, fn func(string, []byte) error) error {
	for _, name := range names {
		data, err := r.Get(ctx, name)
		if err != nil {
			return err
		}
		if err := fn(name, data); err != nil {
			return err
		}
	}
	return nil
}

// Put writes the objects in batches the server takes in one request each.
// The server writes a batch in one transaction and refuses all of it when it
// holds one of its names with other bytes.
func (r *Remote) Put(ctx context.Context, objs ...workspace.Object) error {
	for _, obj := range objs {
		if !workspace.ValidObjectName(obj.Name) {
			return fmt.Errorf("bowrain: %q is not a name in the context layout", obj.Name)
		}
		if len(obj.Data) > maxSingleObject {
			return fmt.Errorf("bowrain: %s is %d MiB, and one push to Bowrain can contain at most %d MiB per object",
				obj.Name, len(obj.Data)>>20, maxSingleObject>>20)
		}
	}
	if len(objs) == 0 {
		return nil
	}
	c, err := r.api()
	if err != nil {
		return err
	}
	var batch []apiclient.ContextObjectWire
	size := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		pushed, err := c.PutContextObjects(ctx, batch)
		if err != nil {
			return r.refusal("write", batch[0].Name, err)
		}
		r.mu.Lock()
		r.waiting = nil
		if pushed != nil {
			r.waiting = pushed.Terms
			r.left = append(r.left, pushed.LeftToReview...)
			r.outside = append(r.outside, pushed.OutsideRegion...)
			r.inEffect = append(r.inEffect, pushed.InEffect...)
		}
		r.mu.Unlock()
		batch, size = nil, 0
		return nil
	}
	for _, obj := range objs {
		if size > 0 && size+len(obj.Data) > maxBatchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, apiclient.ContextObjectWire{Name: obj.Name, Data: obj.Data})
		size += len(obj.Data)
	}
	return flush()
}

// Close holds nothing open.
func (r *Remote) Close() error { return nil }

// refusal maps what a route answered to the workspace error of the same
// meaning: a missing object, an object held with other bytes, or a server
// that could not be reached or would not take the sign-in.
func (r *Remote) refusal(verb, name string, err error) error {
	if moved, ok := errors.AsType[*apiclient.WorkspaceMovedError](err); ok {
		return moved
	}
	if readOnly, ok := errors.AsType[*apiclient.WorkspaceReadOnlyError](err); ok {
		return readOnly
	}
	var e *apiclient.ContextObjectError
	if !errors.As(err, &e) {
		return fmt.Errorf("%w: bowrain %s %s: %w", workspace.ErrRemoteUnreachable, verb, name, err)
	}
	switch {
	case e.StatusCode == http.StatusNotFound && e.Code == apiclient.ContextObjectMissingCode:
		return fmt.Errorf("%w: %s", workspace.ErrNoObject, name)
	case e.StatusCode == http.StatusConflict && e.Code == apiclient.ContextObjectExistsCode:
		// The details carry the bare name of the refused object.
		return fmt.Errorf("%w: %s", workspace.ErrObjectExists, e.Details)
	case e.StatusCode == http.StatusNotFound && e.Code == apiclient.ContextObjectNoProjectCode:
		return fmt.Errorf("bowrain %s %s: %s has no project %s/%s; check the url in the server: block of kapi.yaml",
			verb, name, r.server, r.workspace, r.project)
	case e.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w: bowrain %s %s: the server did not accept the sign-in: run `kapi auth login`", workspace.ErrRemoteUnreachable, verb, name)
	case e.StatusCode == http.StatusForbidden:
		return fmt.Errorf("bowrain %s %s: the signed-in member may not %s this project's context: %w", verb, name, verb, err)
	case e.StatusCode >= 500 || e.StatusCode == http.StatusTooManyRequests || e.StatusCode == http.StatusRequestTimeout:
		return fmt.Errorf("%w: bowrain %s %s: %w", workspace.ErrRemoteUnreachable, verb, name, err)
	}
	return fmt.Errorf("bowrain %s %s: %w", verb, name, err)
}
