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

	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
)

// Fetching the venue's tree.
//
// The sync cache mirrors what the venue holds, a hash for each block. It can't
// be relied on alone: it isn't committed, so a fresh clone has none, and another
// machine may have pushed since. A push therefore fetches the tree in one
// request, compares it with the scan here and sends one pack. A checkout keeps
// the tree it fetched, and the next request gets it only if it changed
// (KeepTrees). The commit asserts the ref this checkout observed last
// (AssertRef), which can be an earlier one than the tree's.

// errNotConnected is the same guard the push carries: callers build the client
// from the recipe's server: block, which is absent until the project is
// connected, and a nil-pointer panic in streamPrefix says nothing useful.
func errNotConnected() error {
	return errors.New("bowrain: project is not connected to a server. Run 'kapi init --server <url>' to connect")
}

// TreeResponse is the venue's content for a scope, reduced to hashes.
type TreeResponse struct {
	// Ref is the stream's freshness ref at the time of the answer. It is the
	// present one also when the tree is a kept one.
	Ref *ref.Ref `json:"ref,omitempty"`
	// RootHash folds the whole tree, so a caller holding a warm mirror can ask
	// whether anything moved without reading it back.
	RootHash string           `json:"root_hash"`
	Items    []venue.TreeItem `json:"items"`
	// Languages are the languages the venue says of which texts have no
	// translation in them (venue.TreeItem.Lacks). It is empty where none was
	// asked for, and where the venue cannot say.
	Languages []string `json:"languages,omitempty"`
	// RefusedLanguages are those of Languages the signed-in member may not
	// translate into, so the venue takes no translation from them.
	RefusedLanguages []string `json:"refused_languages,omitempty"`
	// Tag names this tree. The client sends it with the same request the next
	// time. It means something to the server alone, and is empty from a server
	// that has no tags.
	Tag string `json:"tag,omitempty"`
	// Unchanged is set in the answer to a request with a tag when the tree is
	// still that one. The answer then has no items, and the client returns the
	// tree it kept.
	Unchanged bool `json:"unchanged,omitempty"`
}

// Tree returns the venue's tree for the stream, optionally narrowed to a scope.
//
// An empty scope asks for everything the stream holds. A push that declares no
// scope needs that: it compares with the venue's whole content, and removes
// none of it.
//
// A scope travels in the body of a POST. A push's scope excludes every file its
// patterns match that no format reads, and as a query string that passes the
// 8 KB URL limit of the CDN in front of a hosted server. A server that predates
// the POST route answers 404 or 405, and the scope is then sent as a query.
func (c *Client) Tree(ctx context.Context, scope venue.Scope) (*TreeResponse, error) {
	return c.tree(ctx, scope, nil, "")
}

// TreeLacking is Tree, asking also which texts have no translation in each of
// languages (TreeResponse.Languages).
func (c *Client) TreeLacking(ctx context.Context, scope venue.Scope, languages []string) (*TreeResponse, error) {
	return c.tree(ctx, scope, languages, "")
}

// OverlayTree fetches the tree a preview into an overlay is diffed against:
// main's tree with the overlay's own items over it. An overlay that no preview
// has created yet reads as main, so a first preview sends only what main
// lacks.
func (c *Client) OverlayTree(ctx context.Context, scope venue.Scope) (*TreeResponse, error) {
	return c.tree(ctx, scope, nil, "overlay=1")
}

func (c *Client) tree(ctx context.Context, scope venue.Scope, languages []string, query string) (*TreeResponse, error) {
	if c == nil {
		return nil, errNotConnected()
	}
	patterns := make([]string, 0, len(scope))
	for _, pat := range scope {
		if pat != "" {
			patterns = append(patterns, pat)
		}
	}
	endpoint := c.streamPrefix() + "/tree"
	if query != "" {
		endpoint += "?" + query
	}
	var path string
	var kept keptTree
	if c.trees != nil {
		path = c.trees.path(endpoint, patterns, languages)
		kept = c.trees.load(path)
	}
	tree, body, err := c.askTree(ctx, endpoint, query, patterns, languages, kept.tag)
	if err != nil {
		return nil, err
	}
	if tree.Unchanged {
		if held, err := decodeTree(kept.body); err == nil {
			// The ref is the present one. The tag can be another one for the
			// same tree.
			held.Ref, held.Tag = tree.Ref, tree.Tag
			if tree.Tag == kept.tag {
				c.trees.used(path)
			} else {
				c.trees.save(path, keptTree{tag: tree.Tag, body: kept.body})
			}
			return held, nil
		}
		if tree, body, err = c.askTree(ctx, endpoint, query, patterns, languages, ""); err != nil {
			return nil, err
		}
		if tree.Unchanged {
			return nil, errors.New("fetch tree: the server sent no tree for a request without a tag")
		}
	}
	c.trees.save(path, keptTree{tag: tree.Tag, body: body})
	return tree, nil
}

// askTree sends the request for a tree, with the tag of the one the client has
// when there is one, and returns the answer with its body.
func (c *Client) askTree(ctx context.Context, endpoint, query string, patterns, languages []string, have string) (*TreeResponse, []byte, error) {
	if len(patterns) == 0 && len(languages) == 0 && have == "" {
		return c.fetchTree(ctx, http.MethodGet, endpoint, nil)
	}
	request := map[string]any{"scope": patterns}
	if len(languages) > 0 {
		request["languages"] = languages
	}
	if have != "" {
		request["have"] = have
	}
	sent, err := json.Marshal(request)
	if err != nil {
		return nil, nil, err
	}
	tree, body, err := c.fetchTree(ctx, http.MethodPost, endpoint, sent)
	var se *StatusError
	if err == nil || !errors.As(err, &se) ||
		(se.StatusCode != http.StatusNotFound && se.StatusCode != http.StatusMethodNotAllowed) {
		return tree, body, err
	}
	q, _ := url.ParseQuery(query)
	for _, pat := range patterns {
		q.Add("scope", pat)
	}
	return c.fetchTree(ctx, http.MethodGet, c.streamPrefix()+"/tree?"+q.Encode(), nil)
}

func (c *Client) fetchTree(ctx context.Context, method, endpoint string, sent []byte) (*TreeResponse, []byte, error) {
	var reader io.Reader
	if sent != nil {
		reader = bytes.NewReader(sent)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, nil, err
	}
	if sent != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	// A read, also by POST.
	resp, err := c.Do(sameEffect(httpReq))
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, nil, NewStatusError("fetch tree", resp.StatusCode, b)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("read tree: %w", err)
	}
	tree, err := decodeTree(body)
	return tree, body, err
}

func decodeTree(body []byte) (*TreeResponse, error) {
	var out TreeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode tree: %w", err)
	}
	return &out, nil
}

// Tree renders the response as the shared tree shape.
func (t *TreeResponse) Tree() venue.Tree {
	out := venue.Tree{}
	if t == nil {
		return out
	}
	for _, item := range t.Items {
		out[item.Path] = item
	}
	return out
}
