package backend

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"go.uber.org/goleak"

	"github.com/neokapi/neokapi/core/keychain"
)

func TestMain(m *testing.M) {
	// Replace the OS keychain with an in-memory mock for the whole package, so
	// no test can ever read or write the developer's real bowrain tokens, even
	// one that forgets to call keychain.Reset() itself. Defense in depth on
	// top of the per-test mocks.
	keychain.Reset()

	// Isolate auth from the developer's real ~/.config/kapi-server/auth.json.
	// Desktop credentials persist through the shared host/venue/config store,
	// which resolves its metadata file via KAPI_SERVER_CONFIG_DIR; pin it to a
	// throwaway dir so no test reads or clobbers a real login. Individual auth
	// tests override this with their own temp dir.
	authDir, err := os.MkdirTemp("", "bowrain-test-auth")
	if err != nil {
		panic(err)
	}
	os.Setenv("KAPI_SERVER_CONFIG_DIR", authDir)

	// Isolate the legacy desktop config directory the sign-in migration reads.
	desktopDir, err := os.MkdirTemp("", "bowrain-test-desktop")
	if err != nil {
		panic(err)
	}
	os.Setenv("BOWRAIN_DESKTOP_CONFIG_DIR", desktopDir)

	code := m.Run()
	os.RemoveAll(authDir)
	os.RemoveAll(desktopDir)
	os.Exit(code)
}

// newTestApp creates a disconnected desktop backend that shuts down, and is
// checked for leaked goroutines, at the end of the test.
func newTestApp(t *testing.T) *App {
	t.Helper()
	// What runs before the app exists is not the app's to stop.
	running := goleak.IgnoreCurrent()
	app := NewApp()
	t.Cleanup(func() {
		if err := app.ServiceShutdown(); err != nil {
			t.Errorf("shutdown app: %v", err)
		}
		// The test's servers close next, with their connections, so what
		// remains after them is the app's.
		closeTestServers(t)
		// Every goroutine the app started has returned by the end of its
		// test, so none of them acts on the next test's sign-in state.
		goleak.VerifyNone(t, running)
	})
	return app
}

// testServers holds each test's servers (newTestServer), which newTestApp
// closes after its app shuts down and before it checks for leaks.
var testServers sync.Map // *testing.T -> *[]*httptest.Server

var testServersMu sync.Mutex

// newTestServer starts a test server for h and registers it with the test,
// so newTestApp closes it, with its connections, after the app shuts down. A
// test without an app closes it at the end.
func newTestServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	testServersMu.Lock()
	v, _ := testServers.LoadOrStore(t, &[]*httptest.Server{})
	list := v.(*[]*httptest.Server)
	*list = append(*list, srv)
	testServersMu.Unlock()
	t.Cleanup(func() { closeTestServers(t) })
	return srv
}

// closeTestServers closes the test's servers: their open connections first,
// then the servers, which wait for their handlers to return.
func closeTestServers(t *testing.T) {
	v, ok := testServers.LoadAndDelete(t)
	if !ok {
		return
	}
	testServersMu.Lock()
	list := *v.(*[]*httptest.Server)
	testServersMu.Unlock()
	for _, srv := range list {
		srv.CloseClientConnections()
		srv.Close()
	}
}
