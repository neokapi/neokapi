package project

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// A recipe declares a redaction policy in three places: `defaults.redaction`
// for the project, `redaction:` on a collection for the files its items claim,
// and `redaction:` on a content item for the files that item claims. The most
// specific declaration governs a file, and it replaces the others as a whole:
// rule lists, detectors and placeholders are never merged across levels, so a
// collection that names its own rules file redacts with that file alone.

// ResolvedRedaction is the redaction policy that governs one file, with the
// recipe key that declares it.
type ResolvedRedaction struct {
	// Spec is the policy, or nil when the file is not redacted: nothing
	// declares a policy for it, or the declaration that governs it is
	// switched off (`enabled: false`).
	Spec *RedactionSpec
	// At is the recipe key of the governing declaration, such as
	// `defaults.redaction` or `collections[1].content[0].redaction`, and ""
	// when nothing declares one.
	At string
}

// RedactionForPath resolves the redaction policy for the file at relPath, a
// project-relative, slash-separated path: the redaction of the item that
// claims the file (ItemForPath's claim), else the redaction of that item's
// collection, else `defaults.redaction`. An empty relPath names content that
// sits in no file, which the defaults govern. Spec is a copy, so a caller
// cannot rewrite the recipe's policy through it.
func (p *KapiProject) RedactionForPath(relPath string) ResolvedRedaction {
	if p == nil {
		return ResolvedRedaction{}
	}
	if relPath != "" {
		if claim := p.claimsForPath(relPath, fixedNoReader(false)).item(); claim.ok {
			if claim.item.Redaction != nil {
				return resolvedRedaction(claim.item.Redaction, fmt.Sprintf("collections[%d].content[%d].redaction", claim.coll, claim.index))
			}
			if c := p.Collections[claim.coll]; c.Redaction != nil {
				return resolvedRedaction(c.Redaction, fmt.Sprintf("collections[%d].redaction", claim.coll))
			}
		}
	}
	if p.Defaults.Redaction != nil {
		return resolvedRedaction(p.Defaults.Redaction, "defaults.redaction")
	}
	return ResolvedRedaction{}
}

// DeclaresRedaction reports whether any declaration in the recipe switches a
// redaction policy on, for any file. A check that cannot name the file it
// guards, such as a flow built once for every file of a run, requires
// redaction when this is true.
func (p *KapiProject) DeclaresRedaction() bool {
	return len(p.DeclaredRedactions()) > 0
}

// DeclaredRedactions returns every policy the recipe switches on, in recipe
// order: `defaults.redaction`, then each collection's redaction followed by
// its items'. Content whose file is unknown is redacted under all of them.
func (p *KapiProject) DeclaredRedactions() []ResolvedRedaction {
	if p == nil {
		return nil
	}
	var out []ResolvedRedaction
	add := func(spec *RedactionSpec, at string) {
		if spec != nil && spec.Enabled {
			out = append(out, resolvedRedaction(spec, at))
		}
	}
	add(p.Defaults.Redaction, "defaults.redaction")
	for i, c := range p.Collections {
		add(c.Redaction, fmt.Sprintf("collections[%d].redaction", i))
		for j, item := range c.Content {
			add(item.Redaction, fmt.Sprintf("collections[%d].content[%d].redaction", i, j))
		}
	}
	return out
}

// validateRedaction checks every redaction declaration of the recipe, in recipe
// order.
func (p *KapiProject) validateRedaction() error {
	if err := p.Defaults.Redaction.validateAt("defaults.redaction"); err != nil {
		return err
	}
	for i, c := range p.Collections {
		if err := c.Redaction.validateAt(fmt.Sprintf("collections[%d].redaction", i)); err != nil {
			return err
		}
		for j, item := range c.Content {
			if err := item.Redaction.validateAt(fmt.Sprintf("collections[%d].content[%d].redaction", i, j)); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolvedRedaction(spec *RedactionSpec, at string) ResolvedRedaction {
	if !spec.Enabled {
		return ResolvedRedaction{At: at}
	}
	cp := *spec
	cp.Detectors = append([]string(nil), spec.Detectors...)
	return ResolvedRedaction{Spec: &cp, At: at}
}

// RedactedPushError refuses to send a project's content or context to a
// server while kapi.yaml turns a redaction policy on.
type RedactedPushError struct {
	// At is the recipe key of the first policy that is on.
	At string
}

func (e *RedactedPushError) Error() string {
	return "nothing was sent. " + RecipeFileName + " withholds values with a redaction rule (" + e.At + "), and kapi can't keep them out of everything it sends to a server yet. " +
		"If the server may store them, turn the rule off. If not, take the `server:` block out of " + RecipeFileName + " and work on this machine"
}

// RefuseRedactedPush returns a *RedactedPushError when any declaration in the
// recipe turns a redaction policy on, and nil otherwise. Everything that sends
// a project's content or context to a server asks it before the first request.
//
// One policy anywhere refuses the whole push, for named files too: beside the
// files, a push carries the project's decisions and context, which name content
// of every collection. The rules file is not read, so a policy whose rules
// cannot be read refuses as well.
func (p *KapiProject) RefuseRedactedPush() error {
	if declared := p.DeclaredRedactions(); len(declared) > 0 {
		return &RedactedPushError{At: declared[0].At}
	}
	return nil
}

// RedactionUnreadError reports a manifest whose redaction setting cannot be
// read: the manifest does not parse, or a declaration is not valid.
type RedactionUnreadError struct{ Err error }

func (e *RedactionUnreadError) Error() string {
	return "the redaction setting in " + RecipeFileName + " cannot be read: " + e.Err.Error()
}

func (e *RedactionUnreadError) Unwrap() error { return e.Err }

// CheckManifestRedaction applies the rule of RefuseRedactedPush to a manifest
// read as bytes, for a server that reads a project's files itself. It returns a
// *RedactedPushError when a declaration turns a redaction policy on, and a
// *RedactionUnreadError when the setting cannot be read. A fault elsewhere in a
// manifest that parses is not reported: it leaves the setting readable.
func CheckManifestRedaction(data []byte) error {
	var p KapiProject
	if err := yaml.Unmarshal(data, &p); err != nil {
		return &RedactionUnreadError{Err: RecipeYAMLError(err)}
	}
	if err := p.validateRedaction(); err != nil {
		return &RedactionUnreadError{Err: err}
	}
	return p.RefuseRedactedPush()
}
