package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/surface"
	"gopkg.in/yaml.v3"
)

// Surfaces.
//
// A recipe holds only coordinates here: a channel's `surface:` and
// `modality:`. A content item may add a slot `kind:` and an exact
// `max_chars`/`max_lines` for a format that cannot carry a limit itself.
// Surface profiles and the allowance per language live in the context store,
// and a host attaches them with UseContextAssets before resolving.

// ContextAssets are the context-store assets constraint resolution reads: the
// surface profiles by id and the allowance per language.
type ContextAssets struct {
	Surfaces  map[string]*surface.Profile
	Allowance map[string]constraint.Percent
}

// UseContextAssets attaches the context store's surface profiles and
// allowance, which every later resolution reads. A project with none
// attached resolves surfaces as coordinates with no guidance and no
// allowance.
func (p *KapiProject) UseContextAssets(a ContextAssets) {
	if p == nil {
		return
	}
	p.assets = &a
}

// WithContextAssets returns a copy of p with the context store's assets
// attached, and leaves p as it is. A venue that shares one decoded project
// between requests (a server decoding a governance document once per digest)
// attaches each request's assets to its own copy.
func (p *KapiProject) WithContextAssets(a ContextAssets) *KapiProject {
	if p == nil {
		return nil
	}
	cp := *p
	cp.assets = &a
	return &cp
}

// RecipeFile returns the absolute path of the recipe p was loaded from,
// empty for a project built in memory.
func (p *KapiProject) RecipeFile() string {
	if p == nil || p.basis == nil {
		return ""
	}
	return p.basis.path
}

// ContextAssetsAttached reports whether a host attached the context store's
// assets.
func (p *KapiProject) ContextAssetsAttached() bool { return p != nil && p.assets != nil }

// SurfaceProfile returns the surface profile the attached context store holds
// under id, nil when it holds none.
func (p *KapiProject) SurfaceProfile(id string) *surface.Profile {
	if p == nil || p.assets == nil {
		return nil
	}
	return p.assets.Surfaces[id]
}

// AllowanceField names the allowance in a resolution's ConstraintFields: it
// comes from the context store rather than from a recipe key.
const AllowanceField = "context store: allowance"

// The fixes the retired keys name.
const (
	fixSurfaces  = "a surface profile now lives in the context store: remove the block and store each profile with `kapi context surface import <file.yaml>`"
	fixBinding   = "a surface is named on a channel, `surface: <id>` beside `modality:`; remove the key and name it on each channel"
	fixAllowance = "the allowance per language now lives in the context store: remove the key and set it with `kapi context surface allowance <lang> <percent>`"
)

// retiredSurfaceKey is the error for a recipe key that held a surface
// profile, a surface binding or an allowance.
func retiredSurfaceKey(field string, node *yaml.Node, fix string) error {
	return fmt.Errorf("line %d: %s: %s", node.Line, field, fix)
}

// validateSurfaces rejects the retired keys and checks the coordinates and
// the content items' slot constraints.
func (p *KapiProject) validateSurfaces() error {
	if p.RetiredSurfaces.Kind != 0 {
		return retiredSurfaceKey("surfaces", &p.RetiredSurfaces, fixSurfaces)
	}
	if p.Defaults.RetiredSurface.Kind != 0 {
		return retiredSurfaceKey("defaults.surface", &p.Defaults.RetiredSurface, fixBinding)
	}
	if p.Defaults.RetiredConstraints.Kind != 0 {
		return retiredSurfaceKey("defaults.constraints", &p.Defaults.RetiredConstraints, fixAllowance)
	}
	for _, name := range sortedKeys(p.Profiles) {
		prof := p.Profiles[name]
		if prof.RetiredSurface.Kind != 0 {
			return retiredSurfaceKey(fmt.Sprintf("profiles.%s.surface", name), &prof.RetiredSurface, fixBinding)
		}
		if prof.RetiredConstraints.Kind != 0 {
			return retiredSurfaceKey(fmt.Sprintf("profiles.%s.constraints", name), &prof.RetiredConstraints, fixAllowance)
		}
		for i, ch := range prof.Channels {
			field := fmt.Sprintf("profiles.%s.channels[%d]", name, i)
			if ch.Surface != "" && !surface.IsSlug(ch.Surface) {
				return fmt.Errorf("%s.surface: %q is not a slug (%s)", field, ch.Surface, slugRule)
			}
			if ch.Modality != "" && !slices.Contains(surface.Modalities(), ch.Modality) {
				return fmt.Errorf("%s.modality: %q is not one of %s", field, ch.Modality, strings.Join(surface.Modalities(), ", "))
			}
		}
	}
	for i := range p.Collections {
		for j := range p.Collections[i].Content {
			if err := p.Collections[i].Content[j].Constraints.ValidateSlot(fmt.Sprintf("collections[%d].content[%d].constraints", i, j)); err != nil {
				return err
			}
			if err := p.validateBlocks(fmt.Sprintf("collections[%d].content[%d].blocks", i, j), p.Collections[i].Content[j].Blocks); err != nil {
				return err
			}
		}
	}
	return nil
}

// constrain resolves what the point's text is held to onto rc: the allowance
// from the context store, the surface and modality the governing channel
// names with the surface profile the store holds for it, then the slot kind
// and hard limits of the content item the point sits in, and the item's
// selectors, which each block applies by its key (constraint.AtBlock). The channel is the
// one that governed, so a profile outside its window lends its channel's
// surface no more than its voice.
func (p *KapiProject) constrain(rc *ResolvedGovernance, pt GovernancePoint) {
	if pt.Comments {
		return
	}
	layer := func(field string, c constraint.Constraint) {
		if c.IsZero() {
			return
		}
		rc.Constraints = c.Over(rc.Constraints)
		rc.ConstraintFields = append(rc.ConstraintFields, field)
	}
	if p.assets != nil && len(p.assets.Allowance) > 0 {
		layer(AllowanceField, constraint.Constraint{Allowance: maps.Clone(p.assets.Allowance)})
	}
	if prof, ok := p.Profiles[rc.Profile]; ok && rc.Profile != "" {
		for i, ch := range prof.Channels {
			if ch.ID != rc.Channel || rc.Channel == "" {
				continue
			}
			if ch.Surface != "" {
				layer(fmt.Sprintf("profiles.%s.channels[%d].surface", rc.Profile, i),
					constraint.Constraint{Surface: ch.Surface, Profile: p.SurfaceProfile(ch.Surface)})
			}
			if ch.Modality != "" {
				layer(fmt.Sprintf("profiles.%s.channels[%d].modality", rc.Profile, i), constraint.Constraint{Modality: ch.Modality})
			}
		}
	}
	item, i := p.pointAt(pt)
	if i < 0 || item == nil {
		return
	}
	coll := &p.Collections[i]
	if coll.IsBareEntry() {
		return
	}
	if j := contentIndex(coll, item); j >= 0 {
		layer(fmt.Sprintf("collections[%d].content[%d].constraints", i, j), item.Constraints)
		layer(fmt.Sprintf("collections[%d].content[%d].blocks", i, j), constraint.Constraint{Blocks: slotRules(item.Blocks)})
	}
}

// contentIndex finds item's position among coll's content items, by path.
func contentIndex(coll *Collection, item *ContentItem) int {
	for j := range coll.Content {
		if coll.effectivePath(j) == item.Path {
			return j
		}
	}
	return -1
}
