package host

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
)

// A recipe may be written over the server's change once it holds every field
// that change touched, whatever else it says. A field it lacks is named with
// what the server holds, and a list with what the server added or took out:
// an entry the recipe added on its own is no conflict.
func TestGovernanceNotTaken(t *testing.T) {
	gov := func(recipe string, settings map[string]string) projector.Governance {
		return projector.Governance{Document: json.RawMessage(`{"version":1,"recipe":` + recipe + `}`), Settings: settings}
	}
	const base = `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`
	for name, tc := range map[string]struct {
		head, mine                string
		baseSet, headSet, mineSet string
		baseTgt, headTgt, mineTgt string
		want                      []GovernanceChange
	}{
		"an edit of another field": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de","fr"],"flow":"ai"},"collections":[{"name":"docs"},{"name":"app"}]}`,
		},
		"a list the recipe does not have": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Added: []string{`"fr"`}}},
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
			head: `{"defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"],"flow":"ai"},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "name", Value: `null`}},
		},
		"a list the server removed": {
			head: `{"name":"shop","collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"store","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Removed: []string{`"de"`}}},
		},
		"a language added on each side": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de","es"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Added: []string{`"fr"`}}},
		},
		"a language added on each side, both in the recipe": {
			head:    `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine:    `{"name":"shop","defaults":{"target_languages":["de","es","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			baseTgt: "de", headTgt: "de,fr", mineTgt: "de,es,fr",
		},
		"the same language added on each side": {
			head: `{"name":"shop","defaults":{"target_languages":["de","fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["fr","de"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
		},
		"a language replaced on the server while the recipe added one": {
			head: `{"name":"shop","defaults":{"target_languages":["fr"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de","es"]},"collections":[{"name":"docs"},{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "defaults.target_languages", Added: []string{`"fr"`}, Removed: []string{`"de"`}}},
		},
		"a collection added on each side": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"},{"name":"blog"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"},{"name":"help"}]}`,
			want: []GovernanceChange{{Field: "collections", Added: []string{`"blog"`}}},
		},
		"a collection added on each side, both in the recipe": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"},{"name":"blog"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"blog"},{"name":"help"},{"name":"app"}]}`,
		},
		"the same collection added on each side with another setting": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"},{"name":"blog","priority":"high"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app"},{"name":"blog","priority":"low"}]}`,
			want: []GovernanceChange{{Field: "collections.blog.priority", Value: `"high"`}},
		},
		"a collection the server removed while the recipe added one": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs"},{"name":"app","priority":"low"},{"name":"help"}]}`,
			want: []GovernanceChange{{Field: "collections", Removed: []string{`"app"`}}},
		},
		"a collection the server changed and the recipe removed": {
			head: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"docs","priority":"high"},{"name":"app"}]}`,
			mine: `{"name":"shop","defaults":{"target_languages":["de"]},"collections":[{"name":"app"}]}`,
			want: []GovernanceChange{{Field: "collections.docs", Value: `{"name":"docs","priority":"high"}`}},
		},
		"a language only in the settings": {
			head: base, mine: base, baseTgt: "de", headTgt: "de,fr", mineTgt: "de,es",
			want: []GovernanceChange{{Field: "defaults.target_languages", Added: []string{"fr"}}},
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
			set := func(converge, languages string) map[string]string {
				return map[string]string{venue.SettingConvergePolicy: converge, venue.SettingTargetLanguages: languages}
			}
			got, err := governanceNotTaken(gov(base, set(tc.baseSet, tc.baseTgt)), gov(tc.head, set(tc.headSet, tc.headTgt)), gov(tc.mine, set(tc.mineSet, tc.mineTgt)))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The refusal names the commit the server's change came from, and a few of
// the fields.
func TestGovernanceConflictError(t *testing.T) {
	err := &GovernanceConflictError{Commit: "0123456789abcdef0123", NotTaken: []GovernanceChange{
		{Field: "a", Value: "1"}, {Field: "b", Added: []string{`"fr"`, `"it"`}}, {Field: "c", Added: []string{`"x"`}, Removed: []string{`"y"`}}, {Field: "d", Value: "4"},
	}}
	assert.EqualError(t, err, "kapi.yaml was changed here and on the server, and your kapi.yaml does not hold the server's change yet: "+
		"on the server a is 1, b has \"fr\", \"it\", c has \"x\" and no longer has \"y\", and 1 more. It comes from commit 0123456789ab: merge that commit, then push again")
}
