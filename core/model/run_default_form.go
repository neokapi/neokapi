package model

import (
	"maps"
	"slices"
)

// DefaultForm is the form a projection that shows one form of a plural
// takes: other, or else the first form in sorted order. It is the same choice
// on every call, so two projections of one block agree on it; a reading's
// default (branchKeys) makes the same choice.
func (p *PluralRun) DefaultForm() []Run {
	if form, ok := p.Forms[PluralOther]; ok {
		return form
	}
	keys := slices.Sorted(maps.Keys(p.Forms))
	if len(keys) == 0 {
		return nil
	}
	return p.Forms[keys[0]]
}

// DefaultCase is DefaultForm for a select: other, or else the first case in
// sorted order.
func (s *SelectRun) DefaultCase() []Run {
	if c, ok := s.Cases["other"]; ok {
		return c
	}
	keys := slices.Sorted(maps.Keys(s.Cases))
	if len(keys) == 0 {
		return nil
	}
	return s.Cases[keys[0]]
}
