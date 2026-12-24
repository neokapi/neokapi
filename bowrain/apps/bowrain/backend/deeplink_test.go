package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openLink hands link to an app that is or is not a dev build, and returns
// what waits for the window. The event says only that a link waits.
func openLink(t *testing.T, link string, dev bool) *DeepLink {
	t.Helper()
	saved := devBuild
	devBuild = func() bool { return dev }
	t.Cleanup(func() { devBuild = saved })

	app := newTestApp(t)
	events := 0
	InjectEventSink(app, func(name string, data any) {
		if name == "deep-link" {
			assert.Nil(t, data)
			events++
		}
	})
	app.HandleDeepLink(link)
	waiting := app.TakeDeepLink()
	assert.Equal(t, waiting != nil, events == 1)
	assert.Nil(t, app.TakeDeepLink(), "a link opens once")
	return waiting
}

// A link opens any page of the server it names, with its query and fragment.
func TestHandleDeepLinkKeepsThePage(t *testing.T) {
	for link, want := range map[string]DeepLink{
		"https://bowrain.example.com/acme/p/p1/s/main/at/docs/a%20b.md?block=u-1&edition=fr#words=over%20%2425&occurrence=2": {
			ServerURL: "https://bowrain.example.com",
			Path:      "/acme/p/p1/s/main/at/docs/a%20b.md?block=u-1&edition=fr#words=over%20%2425&occurrence=2",
		},
		"https://bowrain.example.com":                {ServerURL: "https://bowrain.example.com", Path: "/"},
		"https://bowrain.example.com:8443//acme/hub": {ServerURL: "https://bowrain.example.com:8443", Path: "/acme/hub"},
	} {
		got := openLink(t, link, false)
		require.NotNil(t, got, link)
		assert.Equal(t, want, *got, link)
	}
}

// The last link wins: the person clicked it after the others.
func TestHandleDeepLinkKeepsTheLastLink(t *testing.T) {
	app := newTestApp(t)
	app.HandleDeepLink("https://bowrain.example.com/first")
	app.HandleDeepLink("https://bowrain.example.com/second")
	assert.Equal(t, "/second", app.TakeDeepLink().Path)
}

func TestHandleDeepLinkAcceptsLocalHTTPOnlyInADevBuild(t *testing.T) {
	for _, server := range []string{"http://localhost:8080", "http://127.0.0.1:8080"} {
		got := openLink(t, server+"/acme", true)
		require.NotNil(t, got, server)
		assert.Equal(t, server, got.ServerURL)
		assert.Nil(t, openLink(t, server+"/acme", false), server)
	}
}

func TestHandleDeepLinkIgnoresOtherAddresses(t *testing.T) {
	for _, link := range []string{
		"http://bowrain.example.com/acme",
		"http://10.0.0.5:8080/acme",
		"https://user:pw@bowrain.example.com/acme",
		"ftp://bowrain.example.com/acme",
		"//project/p1?server=https%3A%2F%2Fbowrain.example.com",
		"://invalid",
		"",
	} {
		assert.Nil(t, openLink(t, link, true), link)
	}
}
