package client

import (
	"context"
	"encoding/json"
	"log/slog"
)

// KeptTree is the answer to a request for a tree: its tag, and the body as the
// server sent it, so a kapi that knows more fields finds them there.
type KeptTree struct {
	Tag  string
	Body []byte
}

// TreeKeeper keeps the last answer to each request for a tree. Nothing in it is
// needed: a request without a kept answer gets the whole tree.
type TreeKeeper interface {
	// Load returns the answer kept for a request.
	Load(ctx context.Context, request string) (KeptTree, error)
	// Save keeps an answer in place of the one kept for the request.
	Save(ctx context.Context, request string, t KeptTree) error
	// Retag marks the answer that was kept with the tag had as the one used
	// last, and gives it the tag the server sent for it now. Another push can
	// have kept another answer in between. That one has a tag of its own and
	// stays as it is.
	Retag(ctx context.Context, request, had, tag string) error
}

// keptTrees is the keeper of a client, or none.
type keptTrees struct {
	keeper TreeKeeper
	// refresh is set when each request asks for the whole tree.
	refresh bool
}

// KeepTrees has the client keep the trees it fetches and ask for a tree again
// only if it changed (TreeResponse.Tag).
func (c *Client) KeepTrees(keeper TreeKeeper) {
	c.trees = &keptTrees{keeper: keeper}
}

// RefreshTrees has the client fetch each tree whole from now on, whatever it
// kept. It keeps what it fetches.
func (c *Client) RefreshTrees() {
	if c.trees != nil {
		c.trees.refresh = true
	}
}

// treeRequest is what a tree is kept under: the server, workspace, project,
// stream and reading that endpoint has, and the scope and languages asked for.
func treeRequest(endpoint string, scope, languages []string) string {
	request, _ := json.Marshal([]any{endpoint, append([]string{}, scope...), append([]string{}, languages...)})
	return string(request)
}

func (k *keptTrees) load(ctx context.Context, request string) KeptTree {
	if k == nil || k.refresh {
		return KeptTree{}
	}
	t, err := k.keeper.Load(ctx, request)
	if err != nil {
		return KeptTree{}
	}
	return t
}

// save keeps an answer. One without a tag, from a server that sends none, is not
// kept.
func (k *keptTrees) save(ctx context.Context, request string, t KeptTree) {
	if k == nil || t.Tag == "" {
		return
	}
	if err := k.keeper.Save(ctx, request, t); err != nil {
		slog.Debug("the tree is not kept, so the next push fetches all of it", "error", err)
	}
}

func (k *keptTrees) retag(ctx context.Context, request, had, tag string) {
	if err := k.keeper.Retag(ctx, request, had, tag); err != nil {
		slog.Debug("the tag of the kept tree stays as it was", "error", err)
	}
}
