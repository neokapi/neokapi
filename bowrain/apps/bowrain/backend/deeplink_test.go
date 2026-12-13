package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deepLinkEvents returns the server URL of every deep-link-project event that
// HandleDeepLink emits for link, in a build that is or is not a dev build.
func deepLinkEvents(t *testing.T, link string, dev bool) []string {
	t.Helper()
	saved := devBuild
	devBuild = func() bool { return dev }
	t.Cleanup(func() { devBuild = saved })

	app := newTestApp(t)
	var servers []string
	InjectEventSink(app, func(name string, data any) {
		if name != "deep-link-project" {
			return
		}
		m, ok := data.(map[string]string)
		require.True(t, ok)
		servers = append(servers, m["server_url"])
	})
	app.HandleDeepLink(link)
	return servers
}

func TestHandleDeepLinkPassesAnHTTPSServer(t *testing.T) {
	got := deepLinkEvents(t, "https://bowrain.example.com/ws/acme/projects/p1", false)
	assert.Equal(t, []string{"https://bowrain.example.com"}, got)
}

func TestHandleDeepLinkRefusesPlainHTTPForAnotherHost(t *testing.T) {
	assert.Empty(t, deepLinkEvents(t, "http://bowrain.example.com/ws/acme/projects/p1", true))
	assert.Empty(t, deepLinkEvents(t, "http://10.0.0.5:8080/ws/acme/projects/p1", true))
}

func TestHandleDeepLinkAcceptsLocalHTTPOnlyInADevBuild(t *testing.T) {
	assert.Equal(t, []string{"http://localhost:8080"},
		deepLinkEvents(t, "http://localhost:8080/ws/acme/projects/p1", true))
	assert.Equal(t, []string{"http://127.0.0.1:8080"},
		deepLinkEvents(t, "http://127.0.0.1:8080/ws/acme/projects/p1", true))
	assert.Empty(t, deepLinkEvents(t, "http://localhost:8080/ws/acme/projects/p1", false))
}

func TestHandleDeepLinkRefusesCredentialsAndOtherSchemes(t *testing.T) {
	assert.Empty(t, deepLinkEvents(t, "https://user:pw@bowrain.example.com/ws/a/projects/p1", true))
	assert.Empty(t, deepLinkEvents(t, "ftp://bowrain.example.com/ws/a/projects/p1", true))
}
