package auth

import "slices"

// GrantPart names the part of a grant that reaches beyond another grant.
type GrantPart string

const (
	// GrantWithin is a grant that lies within the other in every part.
	GrantWithin GrantPart = ""
	// GrantPermissions, GrantLanguages and GrantRegion are the part that
	// does not.
	GrantPermissions GrantPart = "permissions"
	GrantLanguages   GrantPart = "languages"
	GrantRegion      GrantPart = "region"
)

// Beyond reports the first part of p that have does not hold, GrantWithin
// when have holds all of p.
//
// No languages is every language and no region is the whole space, so either
// lies only within a grant that names none itself. That holds for a role no
// language or region narrows as well: the languages and regions of one
// person's grants add up (ResolvedPermission), so such a grant would widen the
// others they hold.
func (p ResolvedPermission) Beyond(have ResolvedPermission) GrantPart {
	if !have.Permissions.Has(p.Permissions) {
		return GrantPermissions
	}
	if len(have.Languages) > 0 {
		if len(p.Languages) == 0 {
			return GrantLanguages
		}
		for _, l := range p.Languages {
			if !slices.Contains(have.Languages, l) {
				return GrantLanguages
			}
		}
	}
	if !have.Coordinates.Unconstrained() {
		if p.Coordinates.Unconstrained() {
			return GrantRegion
		}
		for _, region := range p.Coordinates {
			if !have.Coordinates.Reaches(region) {
				return GrantRegion
			}
		}
	}
	return GrantWithin
}

// BeyondAlone is Beyond for p as everything somebody holds on a project,
// rather than one grant that joins others. Languages count only when p holds a
// permission they narrow, and a region likewise: to view reaches as far with a
// list of languages as without one.
func (p ResolvedPermission) BeyondAlone(have ResolvedPermission) GrantPart {
	if !p.Permissions.any(Permission.LanguageScoped) {
		p.Languages = have.Languages
	}
	if !p.Permissions.any(Permission.CoordinateScoped) {
		p.Coordinates = have.Coordinates
	}
	return p.Beyond(have)
}

// any reports whether one of the permissions in p is what is says.
func (p Permission) any(is func(Permission) bool) bool {
	for i := range permCount {
		if one := Permission(1) << i; p.Has(one) && is(one) {
			return true
		}
	}
	return false
}

// GrantJudge decides whether a membership may be changed or removed, from
// what the membership grants. A store calls it inside the transaction that
// makes the change, on the membership as that transaction locked it. The
// error it returns stops the change and is the store's answer.
type GrantJudge func(present ResolvedPermission) error
