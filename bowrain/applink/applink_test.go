package applink

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func at(doc, block string) passage.Address { return passage.At(doc, block, model.EditionKey{}) }

func TestPages(t *testing.T) {
	words := passage.At("a.json", "u-1", model.EditionKey{Locale: "nb"})
	words.Words, words.Occurrence = "not in a stored link", 2
	for want, got := range map[string]string{
		"/acme":                                Workspace("acme"),
		"/join/c0de":                           Join("c0de"),
		"/claim/clm_0123":                      Claim("clm_0123"),
		"/account/confirm-email?token=ec_0123": ConfirmEmail("ec_0123"),
		"/acme/review?item=change%3Acs1":       ChangeSet("acme", "cs1"),
		"/acme/context/voice/compliance":       Voice("acme"),
		"/acme/settings/billing":               Billing("acme"),
		"/acme/content?project=p1":             Project("acme", "p1", ""),
		"/acme/content?project=p1&locale=zh-Hant&show=untranslated": ToTranslate("acme", "p1", "main", "zh-Hant"),
		"/acme/content?project=p2":                                  ToTranslate("acme", "p2", "", ""),
		"/acme?project=p1&stream=pr%2F12":                           Home("acme", "p1", "pr/12"),
		"/acme/content?project=p1&stream=spring&locale=nb":          Language("acme", "p1", "spring", "nb"),
		"/acme?project=p1&stream=spring":                            Language("acme", "p1", "spring", ""),
		"/acme/review":                                              Review("acme", "", ""),
		"/acme/review?project=p1":                                   Review("acme", "p1", "main"),
		"/acme/review?project=p1&kind=source&item=source%3Ap_1":     SourceProposal("acme", "p1", "main", "p_1"),
		"/acme/p/p1/s/main/at/a%20b/c.json?block=u-1%2F2":           Passage("acme", "p1", "", at("a b/c.json", "u-1/2")),
		"/acme/p/p1/s/main/at/a.json":                               Passage("acme", "p1", "main", at("a.json", "")),
		"/acme/p/p1/s/pr%2F12/at/a.json?block=u-1&edition=nb":       Passage("acme", "p1", "pr/12", words),
	} {
		assert.Equal(t, want, got)
	}
}

// Every page this package links is a page the web app serves. The app's route
// table is the authority, so the test reads it: a route renamed there breaks
// this test and not the reader's click. The CLI builds one of these addresses
// too, and bowrain/plugin/commands.TestChangesetURLMatchesTheWebRoute makes the
// same assertion for it.
func TestPagesAreRoutes(t *testing.T) {
	routes := filepath.Join("..", "packages", "app", "src", "routes", "index.tsx")
	src, err := os.ReadFile(routes)
	require.NoError(t, err, "the web app's route table moved; point this test at it")
	table := string(src)
	for page, route := range map[string]string{
		Join("$code"):                                           "join/$code",
		Claim("$token"):                                         "claim/$token",
		ConfirmEmail("$token"):                                  "account/confirm-email",
		ChangeSet("$workspace", "$id"):                          "review",
		Voice("$workspace"):                                     "compliance",
		Billing("$workspace"):                                   "billing",
		EmailSettings("$workspace"):                             "user-settings",
		Project("$workspace", "$projectId", "$s"):               "content",
		Review("$workspace", "$projectId", "$s"):                "review",
		Passage("$workspace", "$projectId", "$s", at("a", "b")): "p/$projectId/s/$stream/at/$",
	} {
		// A bool keeps the route table out of the failure message.
		assert.True(t, strings.Contains(table, `path: "`+route+`"`),
			"%s declares no path %q, which %s links", routes, route, page)
	}
}

// A link with no workspace would open somebody else's page or none, and a
// project link with no project falls back to the workspace.
func TestPagesWithoutTheirParts(t *testing.T) {
	for page, link := range map[string]string{
		"Workspace":      Workspace(""),
		"Home":           Home("", "p1", "spring"),
		"ChangeSet":      ChangeSet("", "cs1"),
		"EmailSettings":  EmailSettings(""),
		"Voice":          Voice(""),
		"Project":        Project("", "p1", "spring"),
		"ToTranslate":    ToTranslate("", "p1", "spring", "nb"),
		"Language":       Language("", "p1", "spring", "nb"),
		"Review":         Review("", "p1", "spring"),
		"SourceProposal": SourceProposal("", "p1", "spring", "p_1"),
		"Passage":        Passage("", "p1", "spring", at("a.json", "u-1")),
	} {
		assert.Empty(t, link, "%s without a workspace", page)
	}
	assert.Equal(t, "/acme", Home("acme", "", "main"))
	assert.Equal(t, "/acme", SourceProposal("acme", "", "main", "p_1"))
	assert.Equal(t, "/acme/content?project=p1", Passage("acme", "p1", "main", at("", "u-1")))
}

func TestAbsolute(t *testing.T) {
	tests := []struct{ name, origin, link, want string }{
		{"path", "https://app.example.test", "/acme/review", "https://app.example.test/acme/review"},
		{"origin with a trailing slash", "https://app.example.test/", "/acme/review", "https://app.example.test/acme/review"},
		{"another site", "https://app.example.test", "https://github.com/acme/web/pull/7", "https://github.com/acme/web/pull/7"},
		{"another site without an origin", "", "https://github.com/acme/web/pull/7", "https://github.com/acme/web/pull/7"},
		{"path without an origin", "", "/acme/review", ""},
		{"no link", "https://app.example.test", "", ""},
		{"a host without a scheme", "https://app.example.test", "//evil.example.test/x", ""},
		{"a scheme that is no site", "https://app.example.test", "javascript:alert(1)", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { assert.Equal(t, tt.want, Absolute(tt.origin, tt.link)) })
	}
}
