package contextnav

import "github.com/neokapi/neokapi/core/project"

// RecipePlacements resolves where each collection a recipe declares sits: the
// point its content resolves to and the voice bound there. A collection that
// declares no channel sits at the project default, as resolution puts it. A
// checkout passes its recipe and a hosted venue the recipe's governance
// document (project.DecodeGovernance), so both place a collection alike.
func RecipePlacements(proj *project.KapiProject) []Placement {
	if proj == nil {
		return nil
	}
	out := make([]Placement, 0, len(proj.Collections))
	for _, c := range proj.Collections {
		rc, err := proj.ResolveGovernance(c.Name)
		if err != nil {
			// A channel that does not resolve is a recipe error the loader
			// reports; the collection is left unplaced rather than misplaced.
			continue
		}
		ref := rc.Ref()
		out = append(out, Placement{
			Collection: project.CollectionLabel(c.Name),
			Profile:    ref.Profile,
			Channel:    ref.Channel,
			Voice:      VoiceName(rc.Voice),
		})
	}
	return out
}

// VoiceName is how a binding names its voice profile: the profile's name, or
// `pack:<name>` for a starter pack.
func VoiceName(v *project.VoiceBinding) string {
	switch {
	case v == nil:
		return ""
	case v.Profile != "":
		return v.Profile
	case v.Pack != "":
		return "pack:" + v.Pack
	}
	return ""
}
