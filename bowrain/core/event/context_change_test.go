package event

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A context change survives the round trip through an event's Data map, and
// names its item kind and operation when every count shares them.
func TestContextChange_RoundTrip(t *testing.T) {
	counts := ContextCounts{}
	counts.Add(ContextItemNote, ContextOpAdd, 2)
	counts.Add(ContextItemNote, ContextOpAdd, 0)
	c := ContextChange{
		WorkspaceSlug: "acme", ActorKind: ContextActorPerson, ActorName: "Ada",
		Source: "push", Counts: counts, Extra: map[string]string{"segment": "log/x"},
	}
	data := c.Data()
	assert.Equal(t, map[string]string{
		"workspace_slug": "acme", "actor_kind": "person", "actor_name": "Ada", "source": "push",
		"item_kind": "note", "operation": "add", "count": "2", "counts": `{"note":{"add":2}}`,
		"segment": "log/x",
	}, data)

	back := ParseContextChange(data)
	assert.Equal(t, counts, back.Counts)
	assert.Equal(t, ContextItemNote, back.ItemKind)
	assert.Equal(t, ContextOpAdd, back.Operation)

	counts.Add(ContextItemTermRule, ContextOpKeep, 1)
	data = ContextChange{Counts: counts}.Data()
	assert.NotContains(t, data, "item_kind")
	assert.NotContains(t, data, "operation")
	assert.Equal(t, "3", data["count"])
	assert.Equal(t, "added 2 notes · kept 1 term rule", counts.Describe())
	counts.Add(ContextItemTermRule, ContextOpPropose, 2)
	assert.Equal(t, "added 2 notes · kept 1 term rule · proposed 2 term rules", counts.Describe())

	proposed := ContextChange{Counts: counts, ProposedBy: []string{"u-1", "u-2"}}.Data()
	assert.Equal(t, `["u-1","u-2"]`, proposed["proposed_by"])
	assert.Equal(t, []string{"u-1", "u-2"}, ParseContextChange(proposed).ProposedBy)

	assert.Empty(t, ParseContextChange(map[string]string{"counts": "not json"}).Counts)
}

// The signed-in member's name goes on a person's change. An agent or a tool
// keeps its own, and one without a name has an empty actor_name in the data, so
// a publisher does not fill in the member's.
func TestContextChange_BySignedIn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change ContextChange
		want   string
		held   bool
	}{
		{"a person", ContextChange{ActorKind: ContextActorPerson}, "Ada", true},
		{"no kind", ContextChange{}, "Ada", true},
		{"a person who is named", ContextChange{ActorKind: ContextActorPerson, ActorName: "Bo"}, "Bo", true},
		{"an agent", ContextChange{ActorKind: ContextActorAgent, ActorName: "claude-code"}, "claude-code", true},
		{"an agent without a name", ContextChange{ActorKind: ContextActorAgent}, "", true},
		{"a tool without a name", ContextChange{ActorKind: ContextActorTool}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change.BySignedIn("Ada")
			name, held := tc.change.Data()["actor_name"]
			assert.Equal(t, tc.want, name)
			assert.Equal(t, tc.held, held)
		})
	}
	_, held := ContextChange{ActorKind: ContextActorPerson}.Data()["actor_name"]
	assert.False(t, held, "a person without a name leaves it to the publisher")
}
