package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolvedPermission_Beyond(t *testing.T) {
	t.Parallel()
	region := func(filters ...CoordinateFilter) CoordinateReach { return filters }
	acme := CoordinateFilter{"brand": "acme"}
	acmeSupport := CoordinateFilter{"brand": "acme", "channel": "support"}
	other := CoordinateFilter{"brand": "other"}
	view, manage := PermViewContent, PermViewContent|PermManageMembers

	for _, tc := range []struct {
		name string
		give ResolvedPermission
		have ResolvedPermission
		want GrantPart
	}{
		{"the same grant", ResolvedPermission{Permissions: manage}, ResolvedPermission{Permissions: manage}, GrantWithin},
		{"a permission more", ResolvedPermission{Permissions: PermAll}, ResolvedPermission{Permissions: manage}, GrantPermissions},
		{"nothing held", ResolvedPermission{Permissions: view}, ResolvedPermission{}, GrantPermissions},

		{"one of the languages", ResolvedPermission{Permissions: view, Languages: []string{"nb"}},
			ResolvedPermission{Permissions: view, Languages: []string{"nb", "nn"}}, GrantWithin},
		{"a language of a holder of all", ResolvedPermission{Permissions: view, Languages: []string{"nb"}},
			ResolvedPermission{Permissions: view}, GrantWithin},
		{"another language", ResolvedPermission{Permissions: view, Languages: []string{"nb", "fr"}},
			ResolvedPermission{Permissions: view, Languages: []string{"nb"}}, GrantLanguages},
		{"every language", ResolvedPermission{Permissions: view},
			ResolvedPermission{Permissions: view, Languages: []string{"nb"}}, GrantLanguages},

		{"the same region", ResolvedPermission{Permissions: view, Coordinates: region(acme)},
			ResolvedPermission{Permissions: view, Coordinates: region(acme)}, GrantWithin},
		{"a part of the region", ResolvedPermission{Permissions: view, Coordinates: region(acmeSupport)},
			ResolvedPermission{Permissions: view, Coordinates: region(acme)}, GrantWithin},
		{"a wider region", ResolvedPermission{Permissions: view, Coordinates: region(acme)},
			ResolvedPermission{Permissions: view, Coordinates: region(acmeSupport)}, GrantRegion},
		{"one region of two", ResolvedPermission{Permissions: view, Coordinates: region(acme, other)},
			ResolvedPermission{Permissions: view, Coordinates: region(acme)}, GrantRegion},
		{"the whole space", ResolvedPermission{Permissions: view},
			ResolvedPermission{Permissions: view, Coordinates: region(acme)}, GrantRegion},
		{"the whole space, named empty", ResolvedPermission{Permissions: view, Coordinates: region(nil)},
			ResolvedPermission{Permissions: view, Coordinates: region(acme)}, GrantRegion},
	} {
		assert.Equal(t, tc.want, tc.give.Beyond(tc.have), tc.name)
	}
}

// Everything somebody holds is judged by what its permissions reach: a list of
// languages narrows only translating and reviewing, a region only what decides
// about content.
func TestResolvedPermission_BeyondAlone(t *testing.T) {
	narrow := ResolvedPermission{
		Permissions: PermViewContent | PermTranslate | PermManageTerms | PermManageMembers,
		Languages:   []string{"nb"}, Coordinates: CoordinateReach{{"brand": "acme"}},
	}
	for _, tc := range []struct {
		name  string
		holds ResolvedPermission
		want  GrantPart
	}{
		{"to view, everywhere", ResolvedPermission{Permissions: PermViewContent}, GrantWithin},
		{"nothing", ResolvedPermission{}, GrantWithin},
		{"to translate into every language", ResolvedPermission{Permissions: PermTranslate}, GrantLanguages},
		{"to translate into that language, everywhere", ResolvedPermission{Permissions: PermTranslate, Languages: []string{"nb"}}, GrantWithin},
		{"terms everywhere", ResolvedPermission{Permissions: PermManageTerms}, GrantRegion},
		{"terms in that region", ResolvedPermission{Permissions: PermManageTerms, Coordinates: narrow.Coordinates}, GrantWithin},
		{"to run flows", ResolvedPermission{Permissions: PermRunFlows}, GrantPermissions},
	} {
		assert.Equal(t, tc.want, tc.holds.BeyondAlone(narrow), tc.name)
	}
}
