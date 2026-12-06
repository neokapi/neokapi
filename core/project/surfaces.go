package project

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/surface"
	"gopkg.in/yaml.v3"
)

// Surfaces.
//
// A recipe declares surface profiles (core/surface) under `surfaces:`, by id,
// and a point takes one from its channel's `surface:`, else the governing
// profile's `surface:`, else `defaults.surface`. A channel's `surface:` and
// `modality:` carry no numbers: guidance lives in the surface profile, and a
// hard limit only on the slot (a content item or a format's facts).
//
// An undeclared surface id is still a coordinate with no guidance. Once a
// recipe declares any surface profile, every id it binds must name one.

// SurfaceBinding binds a surface profile at `defaults.surface` or a profile's
// `surface:`. The short form is the id alone, `surface: phone`, which reads
// as `surface: {profile: phone}`, the same forms a voice binding takes.
type SurfaceBinding struct {
	// Profile names a surface profile the recipe declares under `surfaces:`.
	Profile string `yaml:"profile,omitempty" json:"profile,omitempty"`

	// pack and namedFile keep a form the binding does not accept, so
	// validate can reject it with the field it sits under.
	pack, namedFile string
}

// UnmarshalYAML reads the short form and the mapping form.
func (b *SurfaceBinding) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		if namesFile(node.Value) {
			*b = SurfaceBinding{namedFile: node.Value}
		} else {
			*b = SurfaceBinding{Profile: node.Value}
		}
		return nil
	}
	var mapping struct {
		Profile string `yaml:"profile"`
		Pack    string `yaml:"pack"`
	}
	if err := node.Decode(&mapping); err != nil {
		return err
	}
	*b = SurfaceBinding{Profile: mapping.Profile, pack: mapping.Pack}
	return nil
}

// MarshalYAML writes the short form.
func (b SurfaceBinding) MarshalYAML() (any, error) { return b.Profile, nil }

// ID returns the bound surface id, empty for a nil binding.
func (b *SurfaceBinding) ID() string {
	if b == nil {
		return ""
	}
	return b.Profile
}

func (b *SurfaceBinding) validate(p *KapiProject, field string) error {
	if b == nil {
		return nil
	}
	switch {
	case b.namedFile != "":
		return fmt.Errorf("%s: %q names a file; a recipe binds a surface by id. Declare the profile under `surfaces:` and write `surface: <id>`", field, b.namedFile)
	case b.pack != "":
		return fmt.Errorf("%s: no built-in surface profiles ship, so there is no pack %q. Declare the profile under `surfaces:` and write `surface: <id>`", field, b.pack)
	case b.Profile == "":
		return fmt.Errorf("%s: name a surface profile (`surface: <id>`)", field)
	}
	return p.validateSurfaceID(field, b.Profile)
}

// validateSurfaceID checks one surface id a recipe binds.
func (p *KapiProject) validateSurfaceID(field, id string) error {
	if !surface.IsSlug(id) {
		return fmt.Errorf("%s: %q is not a slug (%s)", field, id, slugRule)
	}
	if len(p.Surfaces) == 0 {
		return nil
	}
	if _, ok := p.Surfaces[id]; !ok {
		ids := sortedKeys(p.Surfaces)
		return fmt.Errorf("%s: no surface profile %q is declared under surfaces: (declared: %s)", field, id, strings.Join(ids, ", "))
	}
	return nil
}

// validateSurfaces checks the declared surface profiles and every binding to
// one, and fills each profile's ID from its key.
func (p *KapiProject) validateSurfaces() error {
	for _, id := range sortedKeys(p.Surfaces) {
		sp := p.Surfaces[id]
		if !surface.IsSlug(id) {
			return fmt.Errorf("surfaces: %q is not a slug (%s)", id, slugRule)
		}
		if sp == nil {
			sp = &surface.Profile{}
			p.Surfaces[id] = sp
		}
		sp.ID = id
		if err := sp.Validate("surfaces." + id); err != nil {
			return err
		}
	}
	if err := p.Defaults.Surface.validate(p, "defaults.surface"); err != nil {
		return err
	}
	if err := p.Defaults.Constraints.ValidateAllowance("defaults.constraints"); err != nil {
		return err
	}
	for _, name := range sortedKeys(p.Profiles) {
		prof := p.Profiles[name]
		if err := prof.Surface.validate(p, fmt.Sprintf("profiles.%s.surface", name)); err != nil {
			return err
		}
		if err := prof.Constraints.ValidateAllowance(fmt.Sprintf("profiles.%s.constraints", name)); err != nil {
			return err
		}
		for i, ch := range prof.Channels {
			field := fmt.Sprintf("profiles.%s.channels[%d]", name, i)
			if ch.Surface != "" {
				if err := p.validateSurfaceID(field+".surface", ch.Surface); err != nil {
					return err
				}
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
		}
	}
	return nil
}

// constrain resolves what the point's text is held to onto rc, coarsest
// first: the allowance under defaults and the governing profile, the surface
// and modality the channel, the profile or the defaults name, then the slot
// kind and hard limits of the content item the point sits in. The profile
// and channel are the ones that governed, so a profile outside its window
// lends its surface no more than its voice.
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
	layer("defaults.constraints", p.Defaults.Constraints)
	surfaceID, surfaceField := p.Defaults.Surface.ID(), "defaults.surface"
	var modality, modalityField string
	if prof, ok := p.Profiles[rc.Profile]; ok && rc.Profile != "" {
		layer(fmt.Sprintf("profiles.%s.constraints", rc.Profile), prof.Constraints)
		if id := prof.Surface.ID(); id != "" {
			surfaceID, surfaceField = id, fmt.Sprintf("profiles.%s.surface", rc.Profile)
		}
		for i, ch := range prof.Channels {
			if ch.ID != rc.Channel || rc.Channel == "" {
				continue
			}
			if ch.Surface != "" {
				surfaceID, surfaceField = ch.Surface, fmt.Sprintf("profiles.%s.channels[%d].surface", rc.Profile, i)
			}
			if ch.Modality != "" {
				modality, modalityField = ch.Modality, fmt.Sprintf("profiles.%s.channels[%d].modality", rc.Profile, i)
			}
		}
	}
	if surfaceID != "" {
		layer(surfaceField, constraint.Constraint{Surface: surfaceID, Profile: p.Surfaces[surfaceID]})
	}
	if modality != "" {
		layer(modalityField, constraint.Constraint{Modality: modality})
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

// SurfaceProfile returns the surface profile the recipe declares under id,
// nil when it declares none.
func (p *KapiProject) SurfaceProfile(id string) *surface.Profile {
	if p == nil {
		return nil
	}
	return p.Surfaces[id]
}
