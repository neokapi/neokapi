package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"
)

const (
	// reconnectInitialBackoff is the first wait after the connection drops.
	reconnectInitialBackoff = 2 * time.Second
	// reconnectMaxBackoff caps the wait between attempts. An outage that lasts
	// an afternoon still gets an attempt a minute, so the app comes back within
	// a minute of the network doing so.
	reconnectMaxBackoff = 60 * time.Second
	// reconnectMinInterval is the floor between two attempts, however many
	// nudges arrive, so a burst of them never becomes a burst of round trips.
	reconnectMinInterval = 2 * time.Second
)

// nextBackoff doubles cur, stopping at limit.
func nextBackoff(cur, limit time.Duration) time.Duration {
	next := cur * 2
	if next <= 0 || next > limit {
		return limit
	}
	return next
}

// jittered spreads a backoff over [d/2, d], picking a point with frac in [0,1).
// Clients that lost the same server share a schedule without it, and each time
// the backoff fires the server takes the whole fleet at once.
func jittered(d time.Duration, frac float64) time.Duration {
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + time.Duration(frac*float64(half))
}

// goOffline transitions the app to offline state and starts the reconnection goroutine.
// It is called when a server call fails due to a network error while connected.
func (a *App) goOffline() {
	a.mu.Lock()
	alreadyOffline := a.connState == StateOffline
	a.connState = StateOffline
	a.mu.Unlock()

	if alreadyOffline {
		return
	}

	slog.Info("bowrain: connection lost, switching to offline mode")
	// The change-event stream died with the connection, and it holds a client
	// the reconnect replaces. Close it here; resubscribe opens a fresh one
	// against the project the watcher is still remembered to have been on.
	a.stopWatcher()
	a.emitConnectionState()
	a.startReconnect()
}

// startReconnect launches a background goroutine that periodically attempts to
// restore the server connection.
func (a *App) startReconnect() {
	a.stopReconnect()

	nudge := make(chan struct{}, 1)
	a.mu.Lock()
	defer a.mu.Unlock()
	cancel := a.startBackground("reconnect loop", func(ctx context.Context) { a.reconnectLoop(ctx, nudge) })
	if cancel == nil {
		return // shutting down
	}
	a.reconnectCancel = cancel
	a.reconnectNudge = nudge
}

// nudgeReconnect asks a running reconnect loop to attempt now instead of waiting
// out its backoff. It never blocks: the channel holds one pending nudge, and a
// second one arriving before the first is read is the same request.
func (a *App) nudgeReconnect() {
	a.mu.RLock()
	nudge := a.reconnectNudge
	a.mu.RUnlock()
	if nudge == nil {
		return
	}
	select {
	case nudge <- struct{}{}:
	default:
	}
}

// RetryConnection attempts to restore the server connection now rather than at
// the end of the current backoff. The frontend calls it when the webview reports
// the network is back and when the user presses Retry on the offline indicator.
//
// The attempt runs in the background; the returned state is the one that holds
// as the call returns, and the outcome arrives as a connection-state-changed
// event.
func (a *App) RetryConnection() ConnectionInfo {
	if a.isOffline() {
		a.mu.RLock()
		running := a.reconnectNudge != nil
		a.mu.RUnlock()
		if !running {
			a.startReconnect()
		}
		a.nudgeReconnect()
	}
	return a.GetConnectionState()
}

func (a *App) reconnectLoop(ctx context.Context, nudge <-chan struct{}) {
	backoff := reconnectInitialBackoff
	var lastAttempt time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(jittered(backoff, rand.Float64())):
		case <-nudge:
			// A nudge is new information about the network, so the schedule
			// starts again from the bottom. The floor keeps a burst of them
			// from becoming a burst of round trips.
			backoff = reconnectInitialBackoff
			if since := time.Since(lastAttempt); since < reconnectMinInterval {
				select {
				case <-ctx.Done():
					return
				case <-time.After(reconnectMinInterval - since):
				}
			}
		}

		lastAttempt = time.Now()
		err := a.attemptReconnect(ctx)
		switch {
		case err == nil:
			slog.Info("bowrain: reconnected to server")
			a.emitConnectionState()
			a.resubscribe() //nolint:contextcheck // the restored subscription must outlive this loop, which returns next
			// Signal the frontend to force a full refresh of every open view.
			// While the server was unreachable the page may have missed any
			// number of external changes (other users, kapi push, connector
			// sync, automations), so it pulls fresh state.
			a.emit("reconnected", a.GetConnectionState())
			return

		case errors.Is(err, errAuthRequired):
			// No credentials the server will take. Backing off against that
			// forever leaves the app in a state only a sign-in can leave, with
			// no sign-in offered, so end the loop and show the connect screen.
			slog.Warn("bowrain: reconnect needs a new sign-in", "error", err)
			a.markDisconnected()
			return

		default:
			backoff = nextBackoff(backoff, reconnectMaxBackoff)
			slog.Warn("bowrain: reconnect attempt failed", "error", err, "next_backoff", backoff)
		}
	}
}

// attemptReconnect is one reconnect attempt, reported to the frontend while it
// runs so the person sees the app trying rather than a Retry that seems to do
// nothing. A failed attempt reports the app offline again.
func (a *App) attemptReconnect(ctx context.Context) error {
	attempt := a.tryReconnect
	if a.reconnectAttempt != nil {
		attempt = a.reconnectAttempt
	}
	a.setReconnecting(true)
	err := attempt(ctx)
	a.setReconnecting(false)
	if err != nil && !errors.Is(err, errAuthRequired) {
		a.emitConnectionState()
	}
	return err
}

// setReconnecting records whether an attempt is under way, and tells the
// frontend when one starts.
func (a *App) setReconnecting(on bool) {
	a.mu.Lock()
	a.reconnecting = on
	a.mu.Unlock()
	if on {
		a.emitConnectionState()
	}
}

// tryReconnect attempts to re-establish the connection to the server, returning
// why it could not.
func (a *App) tryReconnect(ctx context.Context) error {
	a.mu.RLock()
	serverURL := a.serverURL
	a.mu.RUnlock()

	if serverURL == "" {
		return fmt.Errorf("%w: no server to reconnect to", errAuthRequired)
	}
	return a.connect(ctx, serverURL)
}

// markDisconnected drops the app to the disconnected state, which the frontend
// gate reads as "show the sign-in screen".
func (a *App) markDisconnected() {
	a.mu.Lock()
	a.connState = StateDisconnected
	a.remoteHTTP = nil
	a.mu.Unlock()
	a.emitConnectionState()
}

// resubscribe restores what the outage took down but the reconnect did not:
// the project change-event stream, which needs the new client, and this user's
// editing focus, which every other watcher stopped seeing when the stream ended.
func (a *App) resubscribe() {
	a.mu.RLock()
	projectID := a.watchedProject
	focus := a.presence
	a.mu.RUnlock()

	if projectID == "" {
		return
	}
	// StartWatching roots the subscription in its own context on purpose: the
	// watcher outlives the reconnect loop, which returns as soon as this does.
	a.StartWatching(projectID)
	if focus.ProjectID != "" {
		a.UpdatePresence(focus.ProjectID, focus.ItemName, focus.BlockID)
	}
}

// emitConnectionState sends the current connection state to the frontend (Wails
// runtime and/or the recording event sink).
func (a *App) emitConnectionState() {
	a.emit("connection-state-changed", a.GetConnectionState())
}
