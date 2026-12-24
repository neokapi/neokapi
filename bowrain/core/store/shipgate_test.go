package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestShipGateRollupCount pins how one judged pair is tallied, which the SQL
// rollup mirrors for the pairs it counts itself. A dimension that governs the
// locale but holds no result leaves a clean pair not checked, and a dimension
// that governs nothing there leaves it alone.
func TestShipGateRollupCount(t *testing.T) {
	cases := []struct {
		name string
		v    ShipGateVerdict
		want ShipGateCounts
	}{
		{
			name: "a failing pair is failing whatever else holds",
			v:    ShipGateVerdict{Fails: true, Terms: TermComplianceViolation, Voice: VoiceComplianceBelowBar},
			want: ShipGateCounts{Failing: 1},
		},
		{
			name: "a checked clean pair with a passing score is clean",
			v:    ShipGateVerdict{Terms: TermComplianceCompliant, Voice: VoiceCompliancePassing},
			want: ShipGateCounts{Clean: 1},
		},
		{
			name: "terminology with no verdict leaves a clean pair not checked",
			v:    ShipGateVerdict{Terms: TermComplianceUnchecked, Voice: VoiceComplianceNotGoverned},
			want: ShipGateCounts{Clean: 1, TermsNotChecked: 1, NotChecked: 1},
		},
		{
			name: "a voice that could not score a clean pair leaves it not checked",
			v:    ShipGateVerdict{Terms: TermComplianceCompliant, Voice: VoiceComplianceUnchecked},
			want: ShipGateCounts{Clean: 1, NotChecked: 1},
		},
		{
			name: "a pair two dimensions left unchecked is not checked once",
			v:    ShipGateVerdict{Terms: TermComplianceUnchecked, Voice: VoiceComplianceUnchecked},
			want: ShipGateCounts{Clean: 1, TermsNotChecked: 1, NotChecked: 1},
		},
		{
			name: "what nothing governs owes no verdict",
			v:    ShipGateVerdict{Terms: TermComplianceNotGoverned, Voice: VoiceComplianceNotGoverned},
			want: ShipGateCounts{Clean: 1},
		},
		{
			name: "a score below the bar is a verdict rather than a missing result",
			v:    ShipGateVerdict{Terms: TermComplianceUnchecked, Voice: VoiceComplianceBelowBar},
			want: ShipGateCounts{Clean: 1, CleanBelowBar: 1, TermsNotChecked: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r ShipGateRollup
			r.Count("col", "fr", tc.v)
			assert.Equal(t, tc.want, r.CountsFor("col", "fr"))
			assert.Zero(t, r.Pending(), "a judged pair waits for nothing")
		})
	}
}

func TestShipGateRollupPending(t *testing.T) {
	var r ShipGateRollup
	r.Put("col", "fr", ShipGateCounts{Clean: 3, VoicePending: 2, NotJudged: 4})
	r.Put("", "de", ShipGateCounts{NotJudged: 1})
	r.Put("col", "fr", ShipGateCounts{NotJudged: 1})
	assert.Equal(t, 8, r.Pending())
	assert.Equal(t, ShipGateCounts{Clean: 3, VoicePending: 2, NotJudged: 5}, r.CountsFor("col", "fr"))
}

func TestShipGateQueryGateFor(t *testing.T) {
	q := ShipGateQuery{Gate: "stream", CollectionGates: map[string]string{"own": "collection"}}
	assert.Equal(t, "collection", q.GateFor("own"))
	assert.Equal(t, "stream", q.GateFor("other"))
	assert.Equal(t, "stream", q.GateFor(""))
}
