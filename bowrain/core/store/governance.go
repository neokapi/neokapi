package store

import (
	"context"
	"log/slog"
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
	Stream    string
	// Digest is core/project.GovernanceDigest of Document.
	Digest   string
	Document []byte
	PushedBy string
	PushedAt time.Time
}

// GovernanceReader reads the governance document a stream holds. It returns
// nil and no error when the stream holds none: no push has carried one yet.
type GovernanceReader interface {
	GetProjectGovernance(ctx context.Context, projectID, stream string) (*ProjectGovernance, error)
}

// GovernanceWriter replaces a stream's governance document, on a push's
// transaction.
type GovernanceWriter interface {
	PutProjectGovernance(ctx context.Context, g *ProjectGovernance) error
}

// decoded holds the projects decoded from governance documents, by digest. A
// document is immutable under its digest, so a decoded project is read-only and
// shared by every caller.
var decoded sync.Map // digest → *project.KapiProject

// Governance returns the governance reader of a content store, looking
// through the stores that wrap another (Unwrap), as ContextObjects does.
func Governance(s any) (GovernanceReader, bool) {
	for s != nil {
		if r, ok := s.(GovernanceReader); ok {
			return r, true
		}
		inner, ok := s.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		s = inner.Unwrap()
	}
	return nil, false
}

// GovernanceProject returns the project a stream's governance document
// resolves governance through, decoded once per document. It returns nil and
// no error when the store reads no governance or the stream holds no document.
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

// DecodeGovernance decodes a held governance document, once per digest.
func DecodeGovernance(g *ProjectGovernance) (*project.KapiProject, error) {
	if p, ok := decoded.Load(g.Digest); ok {
		return p.(*project.KapiProject), nil
	}
	p, err := project.DecodeGovernance(g.Document)
	if err != nil {
		return nil, err
	}
	decoded.Store(g.Digest, p)
	return p, nil
}

// ItemConstraints is the constraint the stream's governance document binds at
// an item's point, in its collection, now. A stream with no document, or one
// that cannot be read, constrains nothing; the failure is logged, since the
// constraint is advisory to a draft and a check alike.
func ItemConstraints(ctx context.Context, s any, projectID, stream string, col *Collection, item string) constraint.Constraint {
	p, err := GovernanceProject(ctx, s, projectID, stream)
	if err != nil {
		slog.Warn("governance: read the stream's document", "project_id", projectID, "stream", stream, "error", err)
		return constraint.Constraint{}
	}
	collection := ""
	if col != nil {
		collection = col.Name
	}
	return GovernanceConstraints(p, collection, item, time.Now().UTC())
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
