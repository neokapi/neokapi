package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/venue"
)

func TestVerdictReplaces(t *testing.T) {
	early := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	approval := venue.UnitDecision{ReviewState: venue.ReviewStateApproved, Status: "established", Revision: "r1", Basis: "s1"}
	rejection := venue.UnitDecision{ReviewState: venue.ReviewStateRejected, Status: "translated", Revision: "r1", Basis: "s1"}
	otherWording := venue.UnitDecision{ReviewState: venue.ReviewStateRejected, Status: "translated", Revision: "r2", Basis: "s1"}
	bareRejection := venue.UnitDecision{ReviewState: venue.ReviewStateRejected, Status: "translated", Revision: "r1"}
	basis := venue.UnitDecision{Status: "translated", Revision: "r1", Basis: "s1"}

	cases := []struct {
		name       string
		next, held Verdict
		want       bool
	}{
		{"a later verdict replaces an earlier one", Verdict{Decision: approval, At: late}, Verdict{Decision: rejection, At: early}, true},
		{"an earlier verdict leaves a later one", Verdict{Decision: rejection, At: early}, Verdict{Decision: approval, At: late}, false},
		{"of two at one time, a rejection replaces an approval", Verdict{Decision: rejection, At: early}, Verdict{Decision: approval, At: early}, true},
		{"of two at one time, an approval leaves a rejection", Verdict{Decision: approval, At: early}, Verdict{Decision: rejection, At: early}, false},
		{"with no time, a rejection replaces an approval of its wording", Verdict{Decision: rejection, At: early}, Verdict{Decision: approval, Written: late}, true},
		{"a rejection naming no source judges the translation", Verdict{Decision: bareRejection, At: early}, Verdict{Decision: approval, Written: late}, true},
		{"with no time, an approval leaves a rejection of its wording", Verdict{Decision: approval, At: late}, Verdict{Decision: rejection, Written: early}, false},
		{"with no time, a rejection of other wording goes by the write", Verdict{Decision: otherWording, At: early}, Verdict{Decision: approval, Written: late}, false},
		{"with no time, a verdict given after the last write replaces it", Verdict{Decision: approval, At: late}, Verdict{Decision: basis, Written: early}, true},
		{"with nothing to compare, the held record stands", Verdict{Decision: approval}, Verdict{Decision: basis}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.next.Replaces(tc.held))
		})
	}
}
