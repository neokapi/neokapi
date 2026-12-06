package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// The governance document is the recipe's governance part as one versioned
// payload: what a venue that holds no checkout needs to resolve governance as
// a checkout resolves it, through ResolveGovernanceFor, TraceGovernance and
// CoordinatesAt.
//
// It is the recipe minus the fields that govern nothing (GovernancePart),
// rather than a list of the fields that do, so a field added to the recipe, a
// profile, a channel, a collection or a content item travels in the next
// document with no change to the payload or to the wire that carries it.

// GovernanceDocumentVersion is the version of the governance document's
// shape. A reader refuses a document of a version it does not know rather
// than resolve from fields it would misread.
const GovernanceDocumentVersion = 1

// GovernanceDocument is the envelope a governance document travels in.
type GovernanceDocument struct {
	Version int             `json:"version"`
	Recipe  json.RawMessage `json:"recipe"`
}

// GovernancePart returns a copy of the recipe holding its governance part:
// everything but the flows, the plugins and their requirements, the gates,
// the preset, the context backend and the platform keys (Extras). The copy
// shares the maps and slices of p, so a caller must not change it.
func (p *KapiProject) GovernancePart() *KapiProject {
	if p == nil {
		return nil
	}
	g := *p
	g.Plugins = nil
	g.Preset = ""
	g.Flows = nil
	g.FlowsDir = ""
	g.ShipGate = nil
	g.ShipGates = nil
	g.Gates = nil
	g.EstablishedGate = nil
	g.EstablishedGates = nil
	g.SourceGate = nil
	g.Requires = nil
	g.Context = nil
	g.Extras = nil
	g.basis = nil
	g.claims = nil
	return &g
}

// EncodeGovernance writes the recipe's governance part as a governance
// document, and returns the document's digest beside it. The encoding is
// deterministic (encoding/json sorts map keys), so one recipe yields one
// digest.
func EncodeGovernance(p *KapiProject) (doc []byte, digest string, err error) {
	if p == nil {
		return nil, "", errors.New("governance: no recipe")
	}
	recipe, err := json.Marshal(p.GovernancePart())
	if err != nil {
		return nil, "", fmt.Errorf("governance: encode the recipe: %w", err)
	}
	doc, err = json.Marshal(GovernanceDocument{Version: GovernanceDocumentVersion, Recipe: recipe})
	if err != nil {
		return nil, "", fmt.Errorf("governance: encode the document: %w", err)
	}
	return doc, GovernanceDigest(doc), nil
}

// GovernanceDigest is the digest a governance document is compared by.
func GovernanceDigest(doc []byte) string {
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:])
}

// DecodeGovernance reads a governance document into a project that resolves
// governance as the recipe it was written from does. The project is checked
// as a loaded recipe is, less the checks that read files beside it and the
// plugins the loading process has registered.
func DecodeGovernance(doc []byte) (*KapiProject, error) {
	var env GovernanceDocument
	if err := json.Unmarshal(doc, &env); err != nil {
		return nil, fmt.Errorf("governance: read the document: %w", err)
	}
	if env.Version != GovernanceDocumentVersion {
		return nil, fmt.Errorf("governance: document version %d is not one this build reads (it reads %d)", env.Version, GovernanceDocumentVersion)
	}
	var p KapiProject
	if err := json.Unmarshal(env.Recipe, &p); err != nil {
		return nil, fmt.Errorf("governance: read the recipe: %w", err)
	}
	if err := p.validate(LoadOptions{SkipRequiresCheck: true}); err != nil {
		return nil, fmt.Errorf("governance: %w", err)
	}
	return &p, nil
}
