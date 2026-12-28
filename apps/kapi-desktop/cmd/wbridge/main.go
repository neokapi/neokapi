// Command wbridge exposes the REAL Kapi Desktop backend (backend.App) over HTTP
// so the genuine frontend can run in a browser for walkthrough recording.
//
// On macOS the Wails runtime is served through the native WKWebView's custom
// scheme handler (not TCP), so a plain browser can't reach it. wbridge hosts the
// same backend.App and dispatches calls by method name via reflection, reading
// the same SQLite terms stores and memories the app reads. Point it at an isolated config
// root for testing:
//
//	KAPI_CONFIG_DIR=/tmp/iso/kapi KAPI_SERVER_CONFIG_DIR=/tmp/iso/kapi-server \
//	  WBRIDGE_PORT=5175 go run -tags fts5 ./cmd/wbridge
//
// The frontend installs a custom Wails transport (see src/demo/real-main.tsx)
// that forwards binding calls to /wbridge. Nothing here is mocked: same backend
// code, same packages, same on-disk databases; only the transport differs (as
// it already does between Wails' macOS and Windows/Linux runtimes).
//
// SECURITY: this is a RECORDING/DEV-ONLY tool, never part of a shipped build
// (it is not imported by the app's main.go). It exposes the whole backend over
// HTTP, so it deliberately refuses to run unless:
//   - KAPI_CONFIG_DIR and KAPI_SERVER_CONFIG_DIR are set to ISOLATED dirs (never
//     the user's real config or server sign-in), so it can only ever operate on
//     throwaway data;
//   - a token in the environment (KAPI_SERVER_TOKEN) is for a server on this
//     machine, so it never serves a real account; and
//   - it binds to 127.0.0.1 only, with CORS limited to the local dev origin.
//
// Its keychain is in memory, so a provider key saved through the bridge never
// reaches the person's keychain and is gone when the bridge stops.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/keychain"
	// Parity with the desktop app: register bowrain recipe schema extensions.
	"github.com/neokapi/neokapi/host/desktopclose"
	"github.com/neokapi/neokapi/host/venue/config"
	_ "github.com/neokapi/neokapi/host/venue/schema"
	"github.com/neokapi/neokapi/kapi-desktop/backend"
)

// eventHub fans out backend events to all connected SSE clients. The desktop
// app delivers events to the frontend over the Wails runtime; in the browser
// there is no such channel, so the recorder subscribes here and re-dispatches
// each event into the Wails runtime client-side (see real-main.tsx).
type eventHub struct {
	mu          sync.Mutex
	subscribers map[chan []byte]struct{}
}

func newEventHub() *eventHub {
	return &eventHub{subscribers: make(map[chan []byte]struct{})}
}

func (h *eventHub) subscribe() chan []byte {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.subscribers[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *eventHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.subscribers[ch]; ok {
		delete(h.subscribers, ch)
		close(ch)
	}
	h.mu.Unlock()
}

// publish marshals one event and fans it out to every subscriber. Slow
// subscribers are skipped (non-blocking send) so a stalled client can't wedge
// the backend goroutine that emitted the event.
func (h *eventHub) publish(name string, data any) {
	payload, err := json.Marshal(map[string]any{"name": name, "data": data})
	if err != nil {
		return
	}
	h.mu.Lock()
	for ch := range h.subscribers {
		select {
		case ch <- payload:
		default:
		}
	}
	h.mu.Unlock()
}

var errType = reflect.TypeFor[error]()

type callRequest struct {
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

// requireIsolatedConfig refuses to run unless the configuration and the server
// sign-in each have a dir that is NOT the user's default, so wbridge can never
// expose the real backend/credentials, even if launched by mistake.
func requireIsolatedConfig() {
	requireIsolatedDir("KAPI_CONFIG_DIR", "kapi")
	requireIsolatedDir("KAPI_SERVER_CONFIG_DIR", "kapi-server")
}

// requireIsolatedDir refuses to run unless the variable env names a directory
// other than app's default one under the user's configuration directory.
func requireIsolatedDir(env, app string) {
	dir := os.Getenv(env)
	if dir == "" {
		log.Fatalf("wbridge refuses to run: set %s to an isolated directory. "+
			"This tool exposes the backend over HTTP for recording only and must never serve your real config.", env)
	}
	if cfg, err := os.UserConfigDir(); err == nil {
		def := filepath.Join(cfg, app)
		abs, _ := filepath.Abs(dir)
		same := abs == def
		// Resolve symlinks too, so a link that ultimately points at the real
		// config dir can't slip past the literal-path comparison.
		if dr, e1 := filepath.EvalSymlinks(dir); e1 == nil {
			if df, e2 := filepath.EvalSymlinks(def); e2 == nil && dr == df {
				same = true
			}
		}
		if same {
			log.Fatalf("wbridge refuses to run: %s (%s) resolves to your default %s config. Use an isolated directory.", env, dir, app)
		}
	}
}

// remoteTokenRefusal is the reason not to start when the environment holds a
// token for a server that is not on this machine: whoever reaches the bridge
// would work on that server as the person who exported it. A recording against
// the local stack names a server here.
func remoteTokenRefusal() error {
	if os.Getenv(config.TokenEnvVar) != "" {
		auth, err := config.LoadAuth()
		if err != nil {
			return fmt.Errorf("%s is set: %w", config.TokenEnvVar, err)
		}
		if err := config.CheckTokenStaysLocal(config.TokenEnvVar, auth.ServerURL); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	requireIsolatedConfig()
	if err := remoteTokenRefusal(); err != nil {
		log.Fatalf("wbridge refuses to run: %v", err)
	}
	keychain.KeepInMemory()
	// CORS origin limited to the local dev server (overridable for other ports).
	allowOrigin := os.Getenv("WBRIDGE_ORIGIN")
	if allowOrigin == "" {
		allowOrigin = "http://localhost:5174"
	}

	app := backend.NewApp()
	// Wails runs the service's startup hook before the window opens; the
	// bridge is that lifecycle for a recording, so it runs the same hook, which
	// starts the workspace watcher. Without it an assistant's note recorded
	// from a terminal never reaches the page, because nothing emits
	// workspace:changed.
	if err := app.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		log.Fatalf("wbridge: service startup: %v", err)
	}
	appVal := reflect.ValueOf(app)

	// Stream backend events (plugin install, flow:event, …) to connected
	// browsers over SSE; real-main.tsx re-dispatches them into the Wails runtime.
	hub := newEventHub()
	backend.InjectEventSink(app, hub.publish)

	mux := http.NewServeMux()

	// /close stands in for the native window-close and quit hooks, which a
	// browser cannot fire. POST /close?route=window or ?route=quit asks
	// backend.GuardClose exactly as main.go's hooks do and answers
	// "allowed=true" or "allowed=false"; a held close shows the page's
	// unsaved-changes dialog. A confirmed close logs "closer ran: <route>"
	// where the app would close the window or quit.
	backend.SetClosers(app,
		func() { log.Printf("wbridge: closer ran: %s", desktopclose.RouteWindow) },
		func() { log.Printf("wbridge: closer ran: %s", desktopclose.RouteQuit) })
	mux.HandleFunc("/close", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		route := desktopclose.Route(r.URL.Query().Get("route"))
		if route != desktopclose.RouteWindow && route != desktopclose.RouteQuit {
			http.Error(w, "route must be window or quit", http.StatusBadRequest)
			return
		}
		allowed := backend.GuardClose(app, route)
		log.Printf("wbridge: close route=%s allowed=%v", route, allowed)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		answer := "allowed=false\n"
		if allowed {
			answer = "allowed=true\n"
		}
		_, _ = w.Write([]byte(answer))
	})
	mux.HandleFunc("/wbridge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		defer func() {
			if rec := recover(); rec != nil {
				http.Error(w, fmt.Sprintf("panic in %v", rec), http.StatusInternalServerError)
			}
		}()

		var req callRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}

		m := appVal.MethodByName(req.Method)
		if !m.IsValid() {
			http.Error(w, "unknown method: "+req.Method, http.StatusNotFound)
			return
		}
		mt := m.Type()
		if mt.IsVariadic() {
			http.Error(w, "variadic methods unsupported: "+req.Method, http.StatusBadRequest)
			return
		}

		in := make([]reflect.Value, mt.NumIn())
		for i := range mt.NumIn() {
			pv := reflect.New(mt.In(i))
			if i < len(req.Args) && len(req.Args[i]) > 0 {
				if err := json.Unmarshal(req.Args[i], pv.Interface()); err != nil {
					http.Error(w, fmt.Sprintf("arg %d for %s: %v", i, req.Method, err), http.StatusBadRequest)
					return
				}
			}
			in[i] = pv.Elem()
		}

		var result any
		var callErr error
		for _, o := range m.Call(in) {
			if o.Type().Implements(errType) {
				if !o.IsNil() {
					callErr = o.Interface().(error)
				}
				continue
			}
			result = o.Interface()
		}
		if callErr != nil {
			http.Error(w, callErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})

	// SSE: stream backend events to the browser. The frontend re-dispatches each
	// into the Wails runtime so useWailsEvent() fires exactly as it does natively.
	mux.HandleFunc("/wevents", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		ch := hub.subscribe()
		defer hub.unsubscribe(ch)
		// Open the stream immediately so the client's EventSource fires `onopen`.
		fmt.Fprint(w, ": connected\n\n")
		flusher.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case payload, open := <-ch:
				if !open {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", payload)
				flusher.Flush()
			}
		}
	})

	port := os.Getenv("WBRIDGE_PORT")
	if port == "" {
		port = "5175"
	}
	addr := "127.0.0.1:" + port
	log.Printf("wbridge listening on http://%s/wbridge (config=%s)", addr, kapiConfigInfo())
	// /wevents holds a stream open for the life of the page, so a write
	// deadline would cut it; the header read is what needs a bound (G114).
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	err := srv.ListenAndServe()
	// The recorder stops the bridge with a signal, so this runs only when the
	// listener itself fails; it still releases the stores the way the desktop
	// does on quit.
	_ = app.ServiceShutdown()
	log.Fatal(err)
}

func kapiConfigInfo() string {
	if d := os.Getenv("KAPI_CONFIG_DIR"); d != "" {
		return d
	}
	return "<default>"
}
