package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// An event stream and a socket outlive the request that opened them, by hours.
// So whoever opened one is judged again for as long as it is open, by one rule
// (mayKeepOpen), and it ends when the answer is no. It also ends when the
// server stops: the HTTP server waits for its connections to end, and would
// wait for an open stream until the time of the shutdown is over.

// stopSignal ends the open connections of a server that stops. The zero value
// is ready to use.
type stopSignal struct {
	once sync.Once
	ctx  context.Context
	stop context.CancelCauseFunc
}

func (s *stopSignal) init() {
	s.once.Do(func() { s.ctx, s.stop = context.WithCancelCause(context.Background()) })
}

// send ends every connection that is open, and every one opened from now on,
// with errServerStopping as the cause.
func (s *stopSignal) send() {
	s.init()
	s.stop(errServerStopping)
}

// after calls f once the signal is sent. The caller calls release when it no
// longer waits.
func (s *stopSignal) after(f func()) (release func() bool) {
	s.init()
	return context.AfterFunc(s.ctx, f)
}

// sleep waits for d, and returns false as soon as the signal is sent.
func (s *stopSignal) sleep(d time.Duration) bool {
	s.init()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// connectionCheckEvery is how often the caller of an open connection is judged
// again: access that is taken away ends the connection within it.
const connectionCheckEvery = 30 * time.Second

// connectionCheckFailures is how many times in a row the answer may be
// unreadable before the connection ends. A database that does not answer for a
// moment has taken nobody's access away.
const connectionCheckFailures = 4

// connectionCheckTimeout bounds one judgement. One that takes longer counts as
// unreadable.
const connectionCheckTimeout = 10 * time.Second

var (
	// errAccessEnded ends a connection whose caller may no longer have it.
	// The client is told, so it does not try again.
	errAccessEnded = errors.New("the caller may no longer have the connection")
	// errAccessUnread ends a connection whose caller could not be judged
	// connectionCheckFailures times in a row. The client may try again.
	errAccessUnread = errors.New("what the caller may do could not be read")
	// errSignInExpired ends a connection opened with a JWT that belongs to no
	// sign-in and has expired. The client may try again with a fresh one.
	errSignInExpired = errors.New("the jwt that opened the connection expired")
)

// holdRequest is holdOpen for the caller of a request, on projectID, or on the
// workspace of the route for an empty projectID.
func (s *Server) holdRequest(c *echo.Context, projectID string, need principal.Need) (held context.Context, release func()) {
	workspaceID, _ := c.Get("workspace_id").(string)
	if p, ok := principalOf(c); ok && workspaceID == "" {
		// A route under /projects names no workspace. It is the project's.
		workspaceID = p.WorkspaceID
	}
	return s.holdOpen(c.Request().Context(), callerOf(c), workspaceID, projectID, need)
}

// holdOpen returns the context of a connection who opened on projectID of
// workspaceID, or on the workspace for an empty projectID, or on whatever they
// may view when both are empty. It ends with ctx, once the server stops, with
// errServerStopping as its cause, and once who may not keep the connection, with
// errAccessEnded, errAccessUnread or errSignInExpired. The caller releases it
// when the connection is over. With no auth store it enforces no access.
func (s *Server) holdOpen(ctx context.Context, who caller, workspaceID, projectID string, need principal.Need) (held context.Context, release func()) {
	held, end := context.WithCancelCause(ctx)
	forget := s.stopping.after(func() { end(errServerStopping) })
	if s.AuthStore != nil {
		go judgeOpen(held, end, who.path, cmp.Or(s.connectionCheckEvery, connectionCheckEvery), func(ctx context.Context) (bool, error) {
			return s.mayKeepOpen(ctx, who, workspaceID, projectID, need)
		})
	}
	return held, func() { forget(); end(nil) }
}

// judgeOpen asks judge about a held connection at once and then again and again,
// until the connection is over or judge ends it.
func judgeOpen(held context.Context, end context.CancelCauseFunc, path string, every time.Duration, judge func(context.Context) (bool, error)) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for failed := 0; ; {
		ctx, cancel := context.WithTimeout(held, connectionCheckTimeout)
		keep, err := judge(ctx)
		cancel()
		switch {
		case held.Err() != nil:
			return
		case errors.Is(err, errSignInExpired):
			end(errSignInExpired)
			return
		case err != nil:
			failed++
			slog.WarnContext(held, "open connection: what its caller may do could not be read",
				"path", path, "failed", failed, "error", err)
			if failed == connectionCheckFailures {
				end(errAccessUnread)
				return
			}
		case !keep:
			slog.InfoContext(held, "open connection ended: its caller may no longer have it", "path", path)
			end(errAccessEnded)
			return
		default:
			failed = 0
		}
		select {
		case <-held.Done():
			return
		case <-ticker.C:
		}
	}
}

// mayKeepOpen reports whether who, who opened a connection, would be let in
// again now: the sign-in, the API token or the claim token that opened it
// still stands, and who holds need where they opened it. An error is
// errSignInExpired, or says that the answer could not be read.
func (s *Server) mayKeepOpen(ctx context.Context, who caller, workspaceID, projectID string, need principal.Need) (bool, error) {
	if who.claim != "" {
		unclaimed, err := s.openClaim(ctx, who.claim)
		if errors.Is(err, errClaimRefused) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return unclaimed.ProjectID == projectID && principal.ClaimOf(projectID).Holds(need), nil
	}
	switch {
	case who.tokenID != "":
		claims := &platauth.Claims{TokenID: who.tokenID, Subject: who.userID}
		if _, err := exchangedToken(ctx, claims, s.AuthStore); errors.Is(err, errExchangedToken) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	case who.sessionID != "":
		if stands, err := s.AuthStore.SessionStands(ctx, who.sessionID); err != nil || !stands {
			return false, err
		}
	case !who.until.IsZero() && time.Now().After(who.until):
		return false, errSignInExpired
	}
	if workspaceID == "" && projectID == "" {
		return true, nil
	}
	p, err := s.resolveCaller(ctx, who, workspaceID, projectID)
	if principal.Unresolved(err) {
		return false, err
	}
	return err == nil && p.Holds(need) && (projectID == "" || p.Project.Has(platauth.PermViewContent)), nil
}

// endStream closes the event stream of a held connection. A stream that ended
// because the caller may no longer have it says so with a `closed` event, and
// its client does not open another. The event carries no data, so a client that
// does not know it reads nothing.
func endStream(held context.Context, c *echo.Context) {
	if errors.Is(context.Cause(held), errAccessEnded) {
		_, _ = fmt.Fprint(c.Response(), "event: closed\n\n")
		flushResponse(c)
	}
}

// The close codes of a socket the server ends. The first digit is the range for
// private use, and the rest reads as an HTTP status: a client does not open a
// socket again after a 44xx, and does after a 45xx. y-websocket, which the web
// app uses, reads them the same way.
const (
	closeAccessEnded websocket.StatusCode = 4403
	closeTryAgain    websocket.StatusCode = 4503
)

// closeWithHeld closes the socket of a held connection when it ends, with the
// code that says whether to try again.
func closeWithHeld(held context.Context, conn *websocket.Conn) {
	context.AfterFunc(held, func() {
		switch cause := context.Cause(held); {
		case errors.Is(cause, errAccessEnded):
			_ = conn.Close(closeAccessEnded, "access ended")
		case errors.Is(cause, errAccessUnread), errors.Is(cause, errSignInExpired), errors.Is(cause, errServerStopping):
			_ = conn.Close(closeTryAgain, "try again later")
		}
	})
}
