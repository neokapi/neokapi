package project

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Context backends a recipe can declare under `context.backend`.
const (
	// ContextBackendLocal keeps the project's context on this machine only.
	// It is the default.
	ContextBackendLocal = "local"
	// ContextBackendVenue shares it with the venue project that the
	// recipe's top-level block of the same name connects to. The `context:`
	// block names no location of its own. The value is the recipe key that
	// block is written under, so recipes keep spelling it "bowrain".
	ContextBackendVenue = "bowrain"
)

// ContextBackendKinds lists every backend a recipe can declare.
var ContextBackendKinds = []string{ContextBackendLocal, ContextBackendVenue}

// retiredContextBackends are the backend names a recipe can no longer
// declare. A recipe that names one fails to load, with the replacement.
var retiredContextBackends = []string{"file", "git", "s3"}

// ContextBackend is where a project's context is shared: the `context:`
// block of a recipe.
//
//	context:
//	  backend: bowrain   # local (default) or bowrain
//
// A bowrain backend names no location here: the project is the one the
// recipe's `bowrain: {url: ...}` block connects to, and the sign-in is the
// one `kapi auth login` stores. `kapi context sync` shares the context
// through it.
type ContextBackend struct {
	// Backend names the kind: local or bowrain. Empty means local.
	Backend string `yaml:"backend,omitempty" json:"backend,omitempty"`

	// Venue is the project a bowrain backend shares the context with. The
	// `context:` block never carries it: the host fills it from the recipe's
	// `bowrain:` block (ReadContextVenue) when it resolves the backend, and
	// the backend's opener reads it from here.
	Venue *ContextVenue `yaml:"-" json:"-"`

	// unknown names the first key the block holds other than backend, which
	// Validate refuses. UnmarshalYAML keeps it rather than failing, so an
	// edit can still read the recipe and replace the block.
	unknown string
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

// UnmarshalYAML reads the block, and notes a key other than backend, such as
// a location a retired backend read, for Validate to refuse.
func (c *ContextBackend) UnmarshalYAML(node *yaml.Node) error {
	var raw map[string]yaml.Node
	if err := node.Decode(&raw); err != nil {
		return err
	}
	type plain ContextBackend
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*c = ContextBackend(p)
	for _, key := range sortedKeys(raw) {
		if key != "backend" {
			c.unknown = key
			break
		}
	}
	return nil
}

// Validate checks that the block names a known backend. A retired backend
// is refused with the two that replace it.
func (c *ContextBackend) Validate() error {
	if c == nil {
		return nil
	}
	switch c.Kind() {
	case ContextBackendLocal, ContextBackendVenue:
		if c.unknown != "" {
			return fmt.Errorf("context.%s: is not a key of the context block, which takes backend (local or bowrain) alone", c.unknown)
		}
		return nil
	}
	for _, retired := range retiredContextBackends {
		if c.Backend == retired {
			return fmt.Errorf("context.backend: the %s backend is retired. Use local to keep the context on this machine, "+
				"or bowrain to share it through a Bowrain server (kapi share --via bowrain <server-url>)", retired)
		}
	}
	return fmt.Errorf("context.backend: %q is not a backend; use local or bowrain", c.Backend)
}

// ContextVenue is the Bowrain project a bowrain backend shares a project's
// context with, as the recipe's `bowrain:` block names it.
type ContextVenue struct {
	// URL is the block's compound project URL: <server>/<workspace>/<project>
	// or <server>/projects/<project>.
	URL string `yaml:"url"`
	// Stream is the block's content stream. A project has one context, which
	// every stream of it reads, so the stream does not place the backend.
	Stream string `yaml:"stream"`
}

// RecipeVenue reads the recipe's top-level `bowrain:` block: the Bowrain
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

// ReadContextVenue reads the project a bowrain backend shares the context
// with from the recipe's top-level `bowrain:` block. A recipe with no such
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
			"context.backend: a bowrain backend shares the context with the project the recipe's `%s:` block connects to, and %s has no `%s:` block; connect the project with `kapi share --via bowrain <server-url>`",
			ContextBackendVenue, recipePath, ContextBackendVenue)
	}
	var v ContextVenue
	if err := node.Decode(&v); err != nil {
		return ContextVenue{}, fmt.Errorf("%s: %s: %w", recipePath, ContextBackendVenue, err)
	}
	if strings.TrimSpace(v.URL) == "" {
		return ContextVenue{}, fmt.Errorf(
			"context.backend: a bowrain backend shares the context with the project `%s.url` names, and the `%s:` block in %s has no url",
			ContextBackendVenue, ContextBackendVenue, recipePath)
	}
	return v, nil
}
