package project

// RungState is what became of one binding when governance was resolved at a
// point.
type RungState string

// The states a rung of the governance ladder ends in.
const (
	// RungGoverns is the binding that won.
	RungGoverns RungState = "governs"
	// RungOutOfWindow is a binding the resolution skipped because the instant
	// sits outside its profile's validity window.
	RungOutOfWindow RungState = "out_of_window"
	// RungNotReached is a binding coarser than the one that won.
	RungNotReached RungState = "not_reached"
)

// GovernanceRung is one binding resolution checked for a point: the point it
// names, the recipe key that declared it, what it binds there, and what became
// of it.
type GovernanceRung struct {
	// Ref is the point the binding names. The zero ref is the project's
	// default point, the last rung of every ladder.
	Ref ChannelRef
	// Field is the recipe key that declared the binding:
	// `collections[0].channel`, `collections[0].content[docs/**].channel`,
	// `defaults.comments.channel`, `profiles.<name>` for a point that names a
	// profile, and `defaults` for the project's default point.
	Field string
	// Governance is what the binding carries: its voice and the key it came
	// from, its terms store and its profile's window, unfiltered.
	Governance *ResolvedGovernance
	// State is what became of the binding.
	State RungState
}

// GovernanceTrace is the resolution of governance at one point, rung by rung:
// every binding the point declares, finest first, then the project's default
// point, each with what became of it. Resolved is the governance in force,
// exactly what ResolveGovernanceFor returns for the same point, because
// ResolveGovernanceFor reads it from here.
type GovernanceTrace struct {
	Point    GovernancePoint
	Rungs    []GovernanceRung
	Resolved *ResolvedGovernance
}

// DefaultRungField is the Field of the project's default point in a trace.
const DefaultRungField = "defaults"

// TraceGovernance resolves the governance in force at one point and reports the
// walk: the bindings checked from the finest to the coarsest, which won, which
// were skipped because pt.At fell outside their window, and which were never
// reached. It is the one resolution; ResolveGovernanceFor is its result.
//
// Resolution walks the declared bindings from the finest to the coarsest: a
// content item's own `channel:`, then its collection's, then the project's
// default point. A binding whose profile is outside its validity window at
// pt.At is skipped exactly as if the recipe did not declare it, and the
// transition is recorded on the result's Fallback so the caller can say so.
func (p *KapiProject) TraceGovernance(pt GovernancePoint) (*GovernanceTrace, error) {
	ladder, err := p.governanceLadder(pt)
	if err != nil {
		return nil, err
	}
	trace := &GovernanceTrace{Point: pt, Rungs: make([]GovernanceRung, 0, len(ladder)+1)}
	var skipped *GovernanceFallback
	for _, rung := range ladder {
		rc := p.governanceAt(rung.ref)
		r := GovernanceRung{Ref: rung.ref, Field: rung.field, Governance: rc}
		switch {
		case trace.Resolved != nil:
			r.State = RungNotReached
		case pt.At.IsZero() || rc.ActiveAt(pt.At):
			r.State = RungGoverns
			won := *rc
			if skipped != nil {
				skipped.Governing = rc.Profile
				won.Fallback = skipped
			}
			p.constrain(&won, pt)
			trace.Resolved = &won
		default:
			r.State = RungOutOfWindow
			if skipped == nil {
				skipped = newGovernanceFallback(rc, pt.At)
			}
		}
		trace.Rungs = append(trace.Rungs, r)
	}
	def := GovernanceRung{Field: DefaultRungField, Governance: p.governanceAt(ChannelRef{}), State: RungNotReached}
	if trace.Resolved == nil {
		def.State = RungGoverns
		won := *def.Governance
		won.Fallback = skipped
		p.constrain(&won, pt)
		trace.Resolved = &won
	}
	trace.Rungs = append(trace.Rungs, def)
	return trace, nil
}
