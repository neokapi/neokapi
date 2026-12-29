package knowledge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/terms/termtypes"
)

// An edit leaves a change-set with the release that changes the same concept or
// relation, and stays while the release that takes its place changes it too.
func TestStillProposed(t *testing.T) {
	op := func(seq int64, typ OpType, payload any) ChangeSetOp {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		return ChangeSetOp{Seq: seq, Op: typ, Payload: raw}
	}
	releases := func(changes ...LogReleaseChange) LogReleasePayload {
		return LogReleasePayload{ProjectID: "p1", Ops: []string{"op"}, Changes: changes}
	}
	concept := func(id string) LogReleaseChange { return LogReleaseChange{Kind: "term", ID: id} }
	relation := func(id string) LogReleaseChange { return LogReleaseChange{Kind: changeReplacedBy, ID: id} }
	ops := []ChangeSetOp{
		op(1, OpConceptCreate, ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-answered"}}),
		op(2, OpConceptCreate, ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-left"}}),
		op(3, OpConceptCreate, ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-alone"}}),
		op(4, OpRelationAdd, RelationAddPayload{Relation: termtypes.ConceptRelation{ID: "r-answered", SourceID: "c-alone", TargetID: "c-left"}}),
		op(5, OpRelationAdd, RelationAddPayload{Relation: termtypes.ConceptRelation{ID: "c-left", SourceID: "c-alone", TargetID: "c-left"}}),
		op(6, OpLogRelease, releases(concept("c-answered"), concept("c-left"), relation("r-answered"), concept(""))),
	}
	now := releases(concept("c-left"), concept("c-new"))
	for name, tc := range map[string]struct {
		now  *LogReleasePayload
		want []int64
	}{
		"some of it waits": {&now, []int64{2, 3, 5}},
		"nothing waits":    {nil, []int64{3, 5}},
	} {
		t.Run(name, func(t *testing.T) {
			left, err := StillProposed(ops, tc.now)
			require.NoError(t, err)
			var got []int64
			for _, op := range left {
				got = append(got, op.Seq)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}
