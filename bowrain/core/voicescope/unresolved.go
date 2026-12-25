package voicescope

import (
	"errors"
	"fmt"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// LeftOut says why the voice bound at a point cannot be used, from an error of
// Resolve or ResolveRows: the workspace does not hold it, or a rule of its own
// is invalid. Each stays so until somebody changes the binding or the voice
// (Remedy), so a surface goes on without a voice and says this sentence.
//
// It is empty for every other error. The store could not answer then, and
// another try may resolve the voice: a surface answers that it could not be read
// and never goes on as if none were bound.
//
// collection is the name of the point's collection, empty for none.
func LeftOut(err error, collection string) string {
	if unresolved, ok := errors.AsType[*coreprofile.UnresolvedBindingError](err); ok && unresolved.NotHeld() {
		return Named(err, collection) + " is not held in this workspace"
	}
	if errors.Is(err, coreprofile.ErrInvalidConstraint) {
		return "the voice in force here holds a rule that cannot be used"
	}
	return ""
}

// Remedy is what makes a voice that was left out (LeftOut) usable again.
func Remedy(err error, collection string) string {
	unresolved, ok := errors.AsType[*coreprofile.UnresolvedBindingError](err)
	switch {
	case !ok:
		return fmt.Sprintf("correct the voice (%v)", err)
	case unresolved.Tier == coreprofile.TierCollection:
		return "the next push from the project's kapi.yaml binds the collection again"
	default:
		return "bind a voice profile the workspace holds at " + bindingPoint(unresolved.Tier, collection)
	}
}

// Named names the voice an error of Resolve or ResolveRows is about, as a
// sentence names it: the profile and where it is bound, or only "the voice" when
// the binding itself was not read.
func Named(err error, collection string) string {
	if unresolved, ok := errors.AsType[*coreprofile.UnresolvedBindingError](err); ok {
		return fmt.Sprintf("the voice profile %q bound at %s", unresolved.ID, bindingPoint(unresolved.Tier, collection))
	}
	return "the voice"
}

// bindingPoint names the tier a binding sits at, with the collection's name at
// the collection tier.
func bindingPoint(tier coreprofile.BindingTier, collection string) string {
	switch tier {
	case coreprofile.TierCollection:
		if collection != "" {
			return fmt.Sprintf("the collection %q", collection)
		}
		return "the collection"
	case coreprofile.TierStream:
		return "the stream"
	case coreprofile.TierProject:
		return "the project"
	case coreprofile.TierRoot:
		return "the workspace"
	}
	return "this point"
}
