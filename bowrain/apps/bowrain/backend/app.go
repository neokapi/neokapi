package backend

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/dataroot"

	"github.com/neokapi/neokapi/bowrain/editorclient"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// App is the Bowrain Desktop backend: a shell around the web app. It holds
// the connection to the server the user chose (sign-in, keychain token,
// workspace), forwards the web app's API calls to that server, relays its
// change events, and guards closing the window while saves are waiting. It
// keeps no content of its own.
type App struct {
	app *application.App
	// lifetime is cancelled by ServiceShutdown; every request to the server
	// runs under it (requestContext).
	lifetime     context.Context
	stopLifetime context.CancelFunc
	// remote sends requests to the connected server (client).
	remote *remoteClient

	// Server connection.
	mu              sync.RWMutex
	remoteHTTP      *editorclient.EditorClient // REST/SSE client for the connected server; nil when disconnected
	connState       ConnectionState            // current connection state
	serverURL       string                     // e.g. "http://localhost:8080"
	activeWS        string                     // selected workspace slug
	authInfo        *config.StoredAuth         // cached auth info (shared host/venue/config store)
	pkceVerifier    string                     // PKCE code_verifier
	pkceState       string                     // state the sign-in redirect must return
	pkceResultCh    chan *pkceResult           // result from URL protocol callback
	deepLink        *DeepLink                  // link the window has not taken yet (TakeDeepLink)
	watcher         *ProjectWatcher            // active change-event (SSE) subscription
	watchedProject  string                     // project the watcher subscribes to, kept across an outage so reconnect can restore it
	presence        presenceFocus              // this user's last reported editing focus, re-reported after a reconnect
	reconnectCancel context.CancelFunc         // stops the reconnection goroutine
	// background counts the goroutines the app starts and owns (the
	// reconnect loop, the project watcher), so ServiceShutdown waits for
	// them. They act on sign-in state, which another App in the same process
	// must not see them touch. bgMu guards bgClosed, set when shutdown
	// begins, and bgRunning, each running goroutine's name.
	background sync.WaitGroup
	bgMu       sync.Mutex
	bgClosed   bool
	bgRunning  map[string]int
	// shutdownWait bounds how long ServiceShutdown waits for them; zero is
	// defaultShutdownWait.
	shutdownWait   time.Duration
	reconnectNudge chan struct{} // asks a running reconnect loop to attempt now; nil when no loop runs
	reconnecting   bool          // an attempt to reach the server again is under way
	// reconnectAttempt replaces tryReconnect when set, so a test can hold an
	// attempt open and decide how it ends. Set before the app goes offline.
	reconnectAttempt func(ctx context.Context) error
	autoConnectDone  bool // true after BOWRAIN_TOKEN auto-connect attempted

	// eventSink, when set, receives every backend event in addition to the
	// Wails runtime. The recording wbridge (cmd/wbridge) uses it to stream
	// events to a browser over SSE, since there is no Wails runtime there.
	eventSink func(name string, data any)

	// closing holds a window close or a quit while the page has saves waiting
	// (closeguard.go).
	closing closeState
}

// NewApp creates the desktop backend, disconnected.
func NewApp() *App {
	lifetime, stopLifetime := context.WithCancel(context.Background())
	return &App{
		lifetime:     lifetime,
		stopLifetime: stopLifetime,
		remote:       newRemoteClient(remoteRequestTimeout),
		connState:    StateDisconnected,
	}
}

// SetApplication stores the Wails v3 application reference for dialog and event access.
func (a *App) SetApplication(app *application.App) {
	a.app = app
}

// InjectEventSink registers a function that receives every backend event in
// addition to the Wails runtime. Used by the recording wbridge to forward
// events to a browser over SSE (the Wails runtime is webview-only). Passing nil
// clears it.
//
// A free function, not a method: Wails binds every exported App method as a
// JS-callable RPC endpoint, and a raw func-typed parameter has no JSON
// representation, so wails3 generate bindings warns about it. wbridge is the
// only caller and it's plain Go, so this never needed a JS binding.
func InjectEventSink(a *App, fn func(name string, data any)) {
	a.eventSink = fn
}

// emit delivers a backend event to the Wails runtime (when running as the
// desktop app) and to the event sink (when running under the wbridge). Either
// may be absent; emit is safe to call in both modes.
func (a *App) emit(name string, data any) {
	if a.app != nil {
		a.app.Event.Emit(name, data)
	}
	if a.eventSink != nil {
		a.eventSink(name, data)
	}
}

// VersionInfo describes the application version.
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

// GetVersion returns the application version information.
func (a *App) GetVersion() VersionInfo {
	return VersionInfo{
		Version:   version.Version,
		Commit:    version.Commit,
		BuildDate: version.BuildDate,
	}
}

// defaultShutdownWait is how long ServiceShutdown waits for the app's
// background goroutines before it quits without them.
const defaultShutdownWait = 5 * time.Second

// ServiceShutdown is called by Wails v3 when the application exits.
func (a *App) ServiceShutdown() error {
	// Nothing starts in the background from here on.
	a.bgMu.Lock()
	a.bgClosed = true
	a.bgMu.Unlock()
	// Cancel every request still in flight to the server.
	if a.stopLifetime != nil {
		a.stopLifetime()
	}
	// Stop reconnection goroutine.
	a.stopReconnect()
	// Stop project watcher and close server connection.
	a.StopWatching()
	// Wait for both to return: a reconnect attempt under way stops at the
	// cancelled lifetime.
	if running := a.waitForBackground(); len(running) > 0 {
		slog.Warn("bowrain: quitting while background work has not returned", "running", running)
	}
	// The app's server clients share the default transport; its idle
	// keep-alive connections each hold two goroutines until closed.
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
	return nil
}

// waitForBackground waits for the app's background goroutines to return,
// for at most the shutdown wait, and answers the names of those still
// running when it gave up. A goroutine that ignores its context cannot keep
// the app from quitting.
func (a *App) waitForBackground() []string {
	done := make(chan struct{})
	go func() {
		a.background.Wait()
		close(done)
	}()
	timer := time.NewTimer(cmp.Or(a.shutdownWait, defaultShutdownWait))
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		a.bgMu.Lock()
		defer a.bgMu.Unlock()
		return slices.Sorted(maps.Keys(a.bgRunning))
	}
}

// stopReconnect cancels the reconnection goroutine if running.
func (a *App) stopReconnect() {
	a.mu.Lock()
	cancel := a.reconnectCancel
	a.reconnectCancel = nil
	a.reconnectNudge = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// desktopConfigDir returns the bowrain-desktop config directory.
// Respects BOWRAIN_DESKTOP_CONFIG_DIR env var for testing.
func desktopConfigDir() string {
	if dir := os.Getenv("BOWRAIN_DESKTOP_CONFIG_DIR"); dir != "" {
		return dir
	}
	configDir := dataroot.UserConfigDir()
	return filepath.Join(configDir, "bowrain-desktop")
}
