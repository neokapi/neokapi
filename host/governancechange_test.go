package host

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
)

// A recipe may be written over the server's change once it holds every field
// that change touched, whatever else it says. A field it lacks is named with
// what the server holds.
func TestGovernanceNotTaken(t *testing.T) {
	gov := func(recipe string, settings map[string]string) projector.Governance {
		return projector.Governance{Document: json.RawMessage(`{"version":1,"recipe":` + recipe + `}`), Settings: settings}
	}
	const base = `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`
	for name, tc := range map[string]struct {
		head, mine                string
		baseSet, headSet, mineSet string
		want                      []GovernanceChange
	}{
		"an edit of another field": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de","fr"],"flow":"ai"},"collections":[{"name":"docs"},{"name":"app"}]}`,
		},
		"a list the recipe does not have": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Value: `["de","fr"]`}},
		},
		"a field of one collection, beside an edit of the other": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs","priority":"high"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs","priority":"high"},{"name":"app","priority":"low"}]}`,
		},
		"a field of one collection the recipe says otherwise": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs","priority":"high"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs","priority":"low"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "collections.docs.priority", Value: `"high"`}},
		},
		"another order of the collections": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"app"},{"name":"docs"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "collections", Value: `["app","docs"]`}},
		},
		"a field the server removed": {
			head: `{"name":"shop","collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Value: `null`}},
		},
		"a setting beside the document": {
			head: base, mine: base, baseSet: "manual", headSet: "on-push", mineSet: "manual",
			want: []GovernanceChange{{Field: "server.converge", Value: "on-push"}},
		},
		"a setting the recipe took": {
			head: base, mine: base, baseSet: "manual", headSet: "on-push", mineSet: "on-push",
		},
	} {
		t.Run(name, func(t *testing.T) {
			set := func(v string) map[string]string { return map[string]string{"converge_policy": v} }
			got, err := governanceNotTaken(gov(base, set(tc.baseSet)), gov(tc.head, set(tc.headSet)), gov(tc.mine, set(tc.mineSet)))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The refusal names the commit the server's change came from, and a few of
// the fields.
func TestGovernanceConflictError(t *testing.T) {
	err := &GovernanceConflictError{Commit: "0123456789abcdef0123", NotTaken: []GovernanceChange{
		{Field: "a", Value: "1"}, {Field: "b", Value: "2"}, {Field: "c", Value: "3"}, {Field: "d", Value: "4"},
	}}
	assert.EqualError(t, err, "kapi.yaml was changed here and on the server, and your kapi.yaml does not hold the server's change yet: "+
		"on the server a is 1, b is 2, c is 3, and 1 more. It comes from commit 0123456789ab: merge that commit, then push again")
}
