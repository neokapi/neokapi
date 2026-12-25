package projector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/workspace"
)

// A project's governance is a chain of governance.write operations. Each
// carries the recipe's governance document (core/project.EncodeGovernance)
// and the recipe-owned project settings, and names as its base the
// governance write that was the head when its author read it. The head, the
// newest such write a reader admits, is the project's governance: a hosted
// venue writes its governance document and the project's settings from it,
// and from nothing else.
//
// No checkout store holds it. A checkout's recipe is its governance, and the
// projector applies the operation to nothing.

// KindGovernance records a project's governance.
const KindGovernance = "governance.write"

// Governance is one governance write: what it holds and what it was written
// over.
type Governance struct {
	// Document is the recipe's governance part, as
	// core/project.EncodeGovernance encodes it.
	Document json.RawMessage `json:"document"`
	// Settings are the recipe-owned project settings by name
	// (core/venue.ProjectSettings).
	Settings map[string]string `json:"settings,omitempty"`
	// Base is the id of the governance write that was the head when the
	// author read it, "" for the first.
	Base string `json:"base,omitempty"`
	// Commit is the git commit the recipe was read from, "" when the write
	// came from no commit: a recipe with changes not yet committed, a
	// checkout outside git, or a write made on the venue. A later checkout
	// whose history holds the commit, with the same governance in the recipe
	// there, takes this write as one it agreed with. It is not part of the
	// digest.
	Commit string `json:"commit,omitempty"`
}

// Digest identifies what a governance write holds, whatever it was written
// over: two writes of the same document and settings have one digest.
func (g Governance) Digest() string {
	return GovernanceDigest(g.Document, g.Settings)
}

// GovernanceDigest identifies a governance document and its settings.
func GovernanceDigest(document json.RawMessage, settings map[string]string) string {
	if len(settings) == 0 {
		settings = nil
	}
	data, err := json.Marshal(struct {
		Document json.RawMessage   `json:"document"`
		Settings map[string]string `json:"settings,omitempty"`
	}{document, settings})
	if err != nil {
		// A RawMessage that is not JSON; digest the bytes as they are.
		data = append([]byte("unencodable:"), document...)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// GovernanceHead is the head of a project's governance: the write and the id
// it carries.
type GovernanceHead struct {
	ID string
	Governance
}

// GovernanceWrite returns the governance.write operation of project key that
// records g, as recorded at at. The operation has no ID; the writer names it
// when recording it.
func GovernanceWrite(key workspace.ProjectKey, at time.Time, origin Origin, g Governance) (workspace.Op, error) {
	if len(g.Document) == 0 || !json.Valid(g.Document) {
		return workspace.Op{}, errors.New("projector: a governance write carries a governance document")
	}
	g.Settings = maps.Clone(g.Settings)
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{{Governance: &g}}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", KindGovernance, err)
	}
	return workspace.Op{Project: key, Kind: KindGovernance, Payload: body, At: at.UTC()}, nil
}

// GovernanceOf reads what a governance.write operation records, reading its
// steps from log when they sit in a blob.
func GovernanceOf(ctx context.Context, log LogReader, op workspace.Op) (Governance, error) {
	if op.Kind != KindGovernance {
		return Governance{}, fmt.Errorf("projector: %s is a %s operation, not %s", workspace.ShortOpID(op.ID), op.Kind, KindGovernance)
	}
	steps, _, err := decodeSteps(ctx, log, op)
	if err != nil {
		return Governance{}, err
	}
	if len(steps) != 1 || steps[0].Governance == nil {
		return Governance{}, fmt.Errorf("projector: governance write %s carries no governance", workspace.ShortOpID(op.ID))
	}
	return *steps[0].Governance, nil
}

// GovernanceAsOf returns the head of a project's governance as a checkout's
// log held it at an instant: the last governance write, in id order, that no
// verdict demotes. The zero instant reads the whole log. Nil when the log
// holds none. A venue reads the head in the order it accepted the writes
// instead; the two agree because admission refuses a write whose id does not
// sort after the head (contextop.RefusedOrder).
func GovernanceAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (*GovernanceHead, error) {
	return lastGovernance(ctx, log, key, at, func(Governance) bool { return true })
}

// lastGovernance returns the last governance write as of at that match
// accepts, nil for none.
func lastGovernance(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time, match func(Governance) bool) (*GovernanceHead, error) {
	ops, err := projectOps(ctx, log, key, KindGovernance, at)
	if err != nil {
		return nil, err
	}
	for _, op := range slices.Backward(ops) {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, err
		}
		// A drop sets a suggestion aside and records no governance.
		if len(steps) != 1 || steps[0].Governance == nil || !match(*steps[0].Governance) {
			continue
		}
		return &GovernanceHead{ID: op.ID, Governance: *steps[0].Governance}, nil
	}
	return nil, nil
}

// Governance returns the head of the project's governance as this
// checkout's log holds it, nil when it holds none.
func (p *Projector) Governance(ctx context.Context) (*GovernanceHead, error) {
	return GovernanceAsOf(ctx, p.log, p.key, time.Time{})
}

// GovernanceHolding returns the last governance write in this checkout's log
// that holds the governance digest names, nil when none does.
func (p *Projector) GovernanceHolding(ctx context.Context, digest string) (*GovernanceHead, error) {
	return lastGovernance(ctx, p.log, p.key, time.Time{}, func(g Governance) bool { return g.Digest() == digest })
}

// GovernanceObjects returns a governance write of project key as the remote
// objects that carry it: a segment under writer holding the one operation,
// named id, and the blob its steps sit in when they are larger than
// BlobThreshold. A push sends them with the context ledger, and nothing is
// recorded in a checkout's log: the venue's log holds the write once
// admission appends it, and a pull brings it back.
func GovernanceObjects(key workspace.ProjectKey, writer, id string, at time.Time, origin Origin, g Governance) (workspace.Op, []workspace.Object, error) {
	op, err := GovernanceWrite(key, at, origin, g)
	if err != nil {
		return workspace.Op{}, nil, err
	}
	op.ID = id
	var objs []workspace.Object
	if len(op.Payload) > BlobThreshold {
		g.Settings = maps.Clone(g.Settings)
		steps, err := json.Marshal([]step{{Governance: &g}})
		if err != nil {
			return workspace.Op{}, nil, fmt.Errorf("projector: encode %s: %w", KindGovernance, err)
		}
		address := workspace.BlobAddress(steps)
		if op.Payload, err = json.Marshal(payload{Origin: origin, Blob: address}); err != nil {
			return workspace.Op{}, nil, fmt.Errorf("projector: encode %s: %w", KindGovernance, err)
		}
		objs = append(objs, workspace.Object{Name: workspace.BlobObjectName(address), Data: steps})
	}
	segment, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return workspace.Op{}, nil, err
	}
	objs = append(objs, workspace.Object{Name: workspace.SegmentName(writer, id), Data: segment})
	return op, objs, nil
}
