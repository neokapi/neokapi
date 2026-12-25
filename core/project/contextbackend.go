package project

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Where a project's context is shared. A recipe with a `server:` block shares
// it through the server project that block connects to; a recipe without one
// keeps it on this machine. The recipe declares nothing else about it.
const (
	// ContextBackendLocal keeps the project's context on this machine only.
	ContextBackendLocal = "local"
	// ContextBackendVenue shares it with the server project that the
	// recipe's top-level block of the same name connects to. The value is
	// the recipe key that block is written under.
	ContextBackendVenue = "server"
)

// ContextBackend is where a project's context is shared, as the host derives
// it from the recipe's `server:` block.
type ContextBackend struct {
	// Backend names the kind: local or server. Empty means local.
	Backend string `json:"backend,omitempty"`

	// Venue is the project a server backend shares the context with, read
	// from the recipe's `server:` block (ReadContextVenue).
	Venue *ContextVenue `json:"-"`
}

// Kind returns the backend kind, local when none is named.
func (c *ContextBackend) Kind() string {
	if c == nil || c.Backend == "" {
		return ContextBackendLocal
	}
	return c.Backend
}

// Shared reports whether the backend shares the context beyond this machine.
func (c *ContextBackend) Shared() bool { return c.Kind() != ContextBackendLocal }

// ErrContextBlock refuses a recipe that still carries a `context:` block.
var ErrContextBlock = errors.New("context: is no longer a key of kapi.yaml. Remove the context: block; the server: block decides where the project's context is shared")

// ContextVenue is the Bowrain project a server backend shares a project's
// context with, as the recipe's `server:` block names it.
type ContextVenue struct {
	// URL is the block's compound project URL: <server>/<workspace>/<project>
	// or <server>/projects/<project>.
	URL string `yaml:"url"`
	// Stream is the block's content stream. A project has one context, which
	// every stream of it reads, so the stream does not place the backend.
	Stream string `yaml:"stream"`
}

// RecipeVenue reads the recipe's top-level `server:` block: the Bowrain
// project the recipe connects to. ok is false for a recipe with no such block,
// or a block with no url, since neither connects the project to anything.
func RecipeVenue(recipePath string) (v ContextVenue, ok bool, err error) {
	data, err := os.ReadFile(recipePath)
	if err != nil {
		return ContextVenue{}, false, err
	}
	var head map[string]yaml.Node
	if err := yaml.Unmarshal(data, &head); err != nil {
		return ContextVenue{}, false, fmt.Errorf("%s: %w", recipePath, RecipeYAMLError(err))
	}
	node, found := head[ContextBackendVenue]
	if !found {
		return ContextVenue{}, false, nil
	}
	if err := node.Decode(&v); err != nil {
		return ContextVenue{}, false, fmt.Errorf("%s: %s: %w", recipePath, ContextBackendVenue, err)
	}
	if strings.TrimSpace(v.URL) == "" {
		return ContextVenue{}, false, nil
	}
	return v, true, nil
}

// ReadContextVenue reads the project a server backend shares the context
// with from the recipe's top-level `server:` block. A recipe with no such
// block, or a block with no url, is refused with the key to add.
func ReadContextVenue(recipePath string) (ContextVenue, error) {
	data, err := os.ReadFile(recipePath)
	if err != nil {
		return ContextVenue{}, err
	}
	var head map[string]yaml.Node
	if err := yaml.Unmarshal(data, &head); err != nil {
		return ContextVenue{}, fmt.Errorf("%s: %w", recipePath, RecipeYAMLError(err))
	}
	node, ok := head[ContextBackendVenue]
	if !ok {
		return ContextVenue{}, fmt.Errorf(
			"the context is shared with the project the `%s:` block of kapi.yaml connects to, and %s has no `%s:` block; connect the project with `kapi init --server`",
			ContextBackendVenue, recipePath, ContextBackendVenue)
	}
	var v ContextVenue
	if err := node.Decode(&v); err != nil {
		return ContextVenue{}, fmt.Errorf("%s: %s: %w", recipePath, ContextBackendVenue, err)
	}
	if strings.TrimSpace(v.URL) == "" {
		return ContextVenue{}, fmt.Errorf(
			"the context is shared with the project `%s.url` names, and the `%s:` block in %s has no url",
			ContextBackendVenue, ContextBackendVenue, recipePath)
	}
	return v, nil
}
