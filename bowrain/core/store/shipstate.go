package store

// ShipState classifies what a locale (or a collection's locale slice) can ship
// as, in the words of the unit ladder. It is derived from block counts, never
// stored.
type ShipState string

const (
	// ShipStateEstablished: fully translated, no failing checks, a terminology
	// result wherever terms govern, and a person established every block's
	// target. Whether terms govern the locale at all is the compliance basis's
	// to say (LocaleTranslationStats.ComplianceBasis).
	ShipStateEstablished ShipState = "established"
	// ShipStateTranslated: fully translated with no failing checks and a
	// terminology result wherever terms govern, but not every block
	// established. The scope ships as AI translation.
	ShipStateTranslated ShipState = "translated"
	// ShipStatePending: anything less: partial coverage, failing checks, a
	// governed block with no terminology result, or nothing to ship yet.
	ShipStatePending ShipState = "pending"
)

// ShipStateInputs are the counts one locale scope's ship state is derived from.
type ShipStateInputs struct {
	TranslatedBlocks int
	TotalBlocks      int
	ApprovedBlocks   int
	FailingChecks    int
	StaleBlocks      int
	// RejectedBlocks counts the translations that still have a wording a
	// reviewer rejected (DecisionBasisTally.Rejected).
	RejectedBlocks int
	// TermsNotCheckedBlocks counts translated blocks in a locale terms govern
	// that have no terminology result.
	TermsNotCheckedBlocks int
	// NotJudgedBlocks counts translated blocks whose present words nothing has
	// judged under the present rules yet.
	NotJudgedBlocks int
	// TermsGoverned reports whether terms or voice profile rules govern the
	// locale's terminology.
	TermsGoverned bool
}

// DeriveShipState derives the ship state for one locale scope from its block
// counts:
//
//   - pending when the scope is empty (TotalBlocks == 0), coverage is under
//     100%, or any block fails the checks, is stale, holds wording a reviewer
//     turned down, waits to be judged, or has no terminology result in a locale
//     terms govern;
//   - otherwise translated while establishing is incomplete;
//   - otherwise established.
//
// A block with no terminology result withholds the scope as a failing check
// does, since the check did not run. Terminology that governs nothing withholds
// nothing.
//
// A voice score below the bar changes no state. It withholds the block from the
// compliance rate and from approve-passing.
//
// RejectedBlocks clears when somebody or the loop writes another wording, or a
// person approves this one. A delivery leaves out the same translations
// (venue.RejectsWording).
func DeriveShipState(in ShipStateInputs) ShipState {
	state, _ := EvaluateShipState(in)
	return state
}

// EvaluateShipState derives a locale scope's ship state and the gates the state
// was decided on, from one set of counts, so the state a surface serves and the
// quality gate events announced for it cannot disagree. The scope is pending
// exactly when one of the gates is unmet.
//
// Review is not among the gates: a scope that is not fully established ships
// as translated. The checks and terms gates are evaluated only at full coverage,
// which is where applyShipStates counts them, and terms only where terminology
// governs the locale or a block has no terminology result. A scope below full
// coverage has no result for either, so both are left out.
func EvaluateShipState(in ShipStateInputs) (ShipState, []ShipGateResult) {
	covered := in.TotalBlocks > 0 && in.TranslatedBlocks >= in.TotalBlocks
	gates := []ShipGateResult{{
		Gate:       ShipGateNameTranslated,
		Met:        covered,
		NotChecked: in.TotalBlocks == 0,
		Actual:     in.TranslatedBlocks,
		Required:   in.TotalBlocks,
	}}
	if covered {
		gates = append(gates, ShipGateResult{
			Gate:       ShipGateNameChecks,
			Met:        in.FailingChecks == 0 && in.NotJudgedBlocks == 0,
			NotChecked: in.NotJudgedBlocks > 0,
			Actual:     in.FailingChecks,
		})
		if in.TermsGoverned || in.TermsNotCheckedBlocks > 0 {
			gates = append(gates, ShipGateResult{
				Gate:       ShipGateNameTerms,
				Met:        in.TermsNotCheckedBlocks == 0,
				NotChecked: in.TermsNotCheckedBlocks > 0,
				Actual:     in.TermsNotCheckedBlocks,
			})
		}
	}
	gates = append(gates,
		ShipGateResult{Gate: ShipGateNameStale, Met: in.StaleBlocks == 0, Actual: in.StaleBlocks},
		ShipGateResult{Gate: ShipGateNameRejected, Met: in.RejectedBlocks == 0, Actual: in.RejectedBlocks},
	)
	for _, g := range gates {
		if !g.Met {
			return ShipStatePending, gates
		}
	}
	if in.ApprovedBlocks < in.TotalBlocks {
		return ShipStateTranslated, gates
	}
	return ShipStateEstablished, gates
}
