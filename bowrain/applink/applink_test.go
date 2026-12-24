package applink

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPages(t *testing.T) {
	for want, got := range map[string]string{
		"/acme":                                   Workspace("acme"),
		"/acme/tasks":                             Tasks("acme"),
		"/acme/context/changes/cs1":               ChangeSet("acme", "cs1"),
		"/acme/context/dashboard":                 Voice("acme"),
		"/acme/p/p1/s/main":                       Project("acme", "p1", ""),
		"/acme/p/p1/s/spring/languages":           Languages("acme", "p1", "spring"),
		"/acme/p/p1/s/main/review":                Review("acme", "p1", "main"),
		"/acme/p/p1/s/main/review?proposals=true": SourceProposals("acme", "p1", "main"),
		"/acme/p/p1/s/pr%2F12/runs":               Runs("acme", "p1", "pr/12"),
		"/acme/p/p1/s/main/translate/a%20b/c.json?block=u-1%2F2": Block("acme", "p1", "main", "a b/c.json", "u-1/2"),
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
		Tasks("$workspace"):                               "tasks",
		ChangeSet("$workspace", "$id"):                    "changes/$id",
		Voice("$workspace"):                               "dashboard",
		Project("$workspace", "$projectId", "$s"):         "p/$projectId/s/$stream",
		Languages("$workspace", "$projectId", "$s"):       "p/$projectId/s/$stream/languages",
		Review("$workspace", "$projectId", "$s"):          "p/$projectId/s/$stream/review",
		Runs("$workspace", "$projectId", "$s"):            "p/$projectId/s/$stream/runs",
		Block("$workspace", "$projectId", "$s", "a", "b"): "p/$projectId/s/$stream/translate/$",
	} {
		// A bool keeps the route table out of the failure message.
		assert.True(t, strings.Contains(table, `path: "`+route+`"`),
			"%s declares no path %q, which %s links", routes, route, page)
	}
}

// A link with no workspace would open somebody else's page or none, and a
// project link with no project falls back to the workspace.
func TestPagesWithoutTheirParts(t *testing.T) {
	assert.Empty(t, Workspace(""))
	assert.Empty(t, Tasks(""))
	assert.Empty(t, Runs("", "p1", "main"))
	assert.Equal(t, "/acme", Runs("acme", "", "main"))
	assert.Equal(t, "/acme/p/p1/s/main", Block("acme", "p1", "main", "", "u-1"))
}

func TestAbsolute(t *testing.T) {
	tests := []struct{ name, origin, link, want string }{
		{"path", "https://app.example.test", "/acme/tasks", "https://app.example.test/acme/tasks"},
		{"origin with a trailing slash", "https://app.example.test/", "/acme/tasks", "https://app.example.test/acme/tasks"},
		{"another site", "https://app.example.test", "https://github.com/acme/web/pull/7", "https://github.com/acme/web/pull/7"},
		{"another site without an origin", "", "https://github.com/acme/web/pull/7", "https://github.com/acme/web/pull/7"},
		{"path without an origin", "", "/acme/tasks", ""},
		{"no link", "https://app.example.test", "", ""},
		{"a host without a scheme", "https://app.example.test", "//evil.example.test/x", ""},
		{"a scheme that is no site", "https://app.example.test", "javascript:alert(1)", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { assert.Equal(t, tt.want, Absolute(tt.origin, tt.link)) })
	}
}
