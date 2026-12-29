package host

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// The log states why no other person is shown to have reviewed what a person
// kept, and adds nothing to a peer's review.
func TestContextOperationLine_AKeepWithoutAPeer(t *testing.T) {
	for basis, want := range map[contextop.ReviewBasis]string{
		contextop.BasisSelfWarned:    "[their own item]",
		contextop.BasisUnknownAuthor: "[no recorded author]",
		contextop.BasisSoloOwner:     "[the only reviewer]",
		contextop.BasisPeer:          "",
		contextop.BasisAgentAuthored: "",
	} {
		line := ContextOperation{
			ID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", Kind: contextop.KindAttest,
			Actor:  optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada"},
			Attest: &contextop.Attestation{Verdict: contextop.VerdictKeep, Basis: basis},
		}.line()
		if want == "" {
			assert.NotContains(t, line, "[", basis)
			continue
		}
		assert.Contains(t, line, want, basis)
	}
}
