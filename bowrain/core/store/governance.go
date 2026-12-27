package store

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/project"
)

// ProjectGovernance is the recipe's governance document a push carried for one
// stream of a project (core/project.EncodeGovernance): the recipe's governance
// part, which the server resolves governance from through the framework's
// resolver, as a checkout of the project resolves it. Each push that carries a
// document replaces the stream's.
type ProjectGovernance struct {
	ProjectID string
	// Stream is the stream that holds the document.
	Stream string
	// Digest is core/project.GovernanceDigest of Document.
	Digest   string
	Document []byte
	PushedBy string
	PushedAt time.Time
}

// GovernanceReader reads the governance document in force on a stream: its own,
// or main's where it holds none. It returns nil and no error when neither does:
// no push has carried one yet.
type GovernanceReader interface {
	GetProjectGovernance(ctx context.Context, projectID, stream string) (*ProjectGovernance, error)
}

// GovernanceWriter replaces a stream's governance document, on a push's
// transaction.
type GovernanceWriter interface {
	// LockProjectGovernance returns the digest of the document the stream
	// holds, empty for none, and holds the stream's governance until the
	// transaction ends, so a replacement decided against it cannot race
	// another.
	LockProjectGovernance(ctx context.Context, projectID, stream string) (string, error)
	PutProjectGovernance(ctx context.Context, g *ProjectGovernance) error
	// EditGovernedProject edits the project's row on the same transaction,
	// for the recipe settings the head of its governance holds
	// (RecipeSettingsOf).
	EditGovernedProject(ctx context.Context, projectID string, edit ProjectEdit) (*Project, bool, error)
}

// MaxGovernanceDocument is the largest governance document a push may carry,
// in bytes. A recipe's governance part is a few kilobytes; the bound keeps a
// push from storing, and every reader from decoding, an arbitrarily large one.
const MaxGovernanceDocument = 1 << 20

// governanceCacheSize bounds how many streams' decoded documents the process
// keeps.
const governanceCacheSize = 256

// decoded holds the project decoded from each stream's governance document,
// keyed by project and stream, least recently used first out. A push that
// replaces a stream's document replaces its entry, so a replaced document is
// never held. A decoded project is read-only and shared by every caller.
var decoded = newGovernanceCache(governanceCacheSize)

// governanceCache is a bounded least-recently-used cache of decoded
// governance documents.
type governanceCache struct {
	mu      sync.Mutex
	max     int
	order   *list.List // front is the most recently used
	entries map[streamKey]*list.Element
}

// streamKey names one stream of one project.
type streamKey struct{ project, stream string }

type governanceEntry struct {
	key     streamKey
	digest  string
	project *project.KapiProject
}

func newGovernanceCache(maxEntries int) *governanceCache {
	return &governanceCache{max: maxEntries, order: list.New(), entries: map[streamKey]*list.Element{}}
}

// get returns the project decoded for a stream's document, when the cache
// holds the document of that digest.
func (c *governanceCache) get(key streamKey, digest string) (*project.KapiProject, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok || el.Value.(*governanceEntry).digest != digest {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*governanceEntry).project, true
}

// put holds a stream's decoded document, replacing the one it held, and
// drops the least recently used stream past the bound.
func (c *governanceCache) put(key streamKey, digest string, p *project.KapiProject) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		el.Value = &governanceEntry{key: key, digest: digest, project: p}
		c.order.MoveToFront(el)
		return
	}
	c.entries[key] = c.order.PushFront(&governanceEntry{key: key, digest: digest, project: p})
	for c.order.Len() > c.max {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.entries, last.Value.(*governanceEntry).key)
	}
}

// len is how many streams the cache holds.
func (c *governanceCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// Governance returns the governance reader of a content store, looking
// through the stores that wrap another (Unwrap), as ContextObjects does.
func Governance(s any) (GovernanceReader, bool) {
	return Capability[GovernanceReader](s)
}

// GovernanceProject returns the project the governance document in force on a
// stream resolves governance through, decoded once per document. It returns nil
// and no error when the store reads no governance or no document is in force.
func GovernanceProject(ctx context.Context, s any, projectID, stream string) (*project.KapiProject, error) {
	r, ok := Governance(s)
	if !ok {
		return nil, nil
	}
	if stream == "" {
		stream = "main"
	}
	g, err := r.GetProjectGovernance(ctx, projectID, stream)
	if err != nil || g == nil {
		return nil, err
	}
	return DecodeGovernance(g)
}

// DecodeGovernance decodes a stream's governance document, once per document
// the stream holds.
func DecodeGovernance(g *ProjectGovernance) (*project.KapiProject, error) {
	key := streamKey{project: g.ProjectID, stream: g.Stream}
	if p, ok := decoded.get(key, g.Digest); ok {
		return p, nil
	}
	if len(g.Document) > MaxGovernanceDocument {
		return nil, fmt.Errorf("governance: the document is %d bytes, more than the limit of %d for a push", len(g.Document), MaxGovernanceDocument)
	}
	p, err := project.DecodeGovernance(g.Document)
	if err != nil {
		return nil, err
	}
	decoded.put(key, g.Digest, p)
	return p, nil
}

// ItemConstraints is the constraint the governance document in force on a stream
// binds at an item's point, in its collection, now, with the surface profiles
// and the allowance the project's operation log holds (ItemGovernance). With no
// document in force nothing is constrained.
func ItemConstraints(ctx context.Context, s any, projectID, stream string, col *Collection, item string) (constraint.Constraint, error) {
	p, err := ItemGovernance(ctx, s, projectID, stream)
	if err != nil {
		return constraint.Constraint{}, err
	}
	collection := ""
	if col != nil {
		collection = col.Name
	}
	return GovernanceConstraints(p, collection, item, time.Now().UTC()), nil
}

// ItemGovernance is the project the governance document in force on a stream
// holds, with the project's context assets attached (WithProjectContextAssets),
// or nil when no document is in force. A document or assets that cannot be read
// are an error: the content sits under limits, and an answer without them would
// say that there are none.
func ItemGovernance(ctx context.Context, s any, projectID, stream string) (*project.KapiProject, error) {
	p, err := GovernanceProject(ctx, s, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the stream's kapi.yaml: %w", err)
	}
	if p, err = WithProjectContextAssets(ctx, s, projectID, p); err != nil {
		return nil, fmt.Errorf("read the project's surface profiles: %w", err)
	}
	return p, nil
}

// GovernanceConstraints is the length and modality constraint the recipe binds
// at a document's point, resolved at an instant: the content item that claims
// the document, its collection, the governing profile and channel, and the
// project defaults, finest over coarsest (project.ResolvedGovernance). A
// project with no governance document, or a point that does not resolve,
// constrains nothing.
func GovernanceConstraints(p *project.KapiProject, collection, document string, at time.Time) constraint.Constraint {
	if p == nil {
		return constraint.Constraint{}
	}
	rc, err := p.ResolveGovernanceFor(project.GovernancePoint{Collection: collection, Path: document, At: at})
	if err != nil || rc == nil {
		return constraint.Constraint{}
	}
	return rc.Constraints
}
