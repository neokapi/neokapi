package host

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A store write that carries out a rule names the rule as its cause, so a
// reader can tell the write belongs with it. Any other apply names none.
func TestApplyOrigin_NamesTheRuleItCarriesOut(t *testing.T) {
	assert.Equal(t, "apply", applyOrigin(context.Background()).By)
	assert.Empty(t, applyOrigin(context.Background()).Cause)

	origin := applyOrigin(carryingOut(context.Background(), "rule-1", true))
	assert.Equal(t, "apply", origin.By)
	assert.Equal(t, "rule-1", origin.Cause)
}
