package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
)

// An assistant reads the error of a call and acts on it, and often shows it to
// the person it works for. So an error reaches it in one of two forms. A
// refusal (bowrain/core/refusal) says in its own words why the call cannot be
// done. Every other error is a read or a write that failed: the caller reads a
// fixed sentence with a reference, and the cause goes to the log.

// callFailed is the sentence for a call that failed on the server's side.
const callFailed = "something went wrong on the server; try again"

// stoppedPartway is a call that failed after it had written some of what it was
// asked to. says tells the caller what stands, and next what to do about the
// rest when it was a failure that stopped the call and not a refusal.
type stoppedPartway struct {
	says, next string
	err        error
}

func (e *stoppedPartway) Error() string { return e.says + ": " + e.err.Error() }
func (e *stoppedPartway) Unwrap() error { return e.err }

// shown is err as the caller of the named tool or method reads it.
func shown(ctx context.Context, call string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*jsonrpc.Error](err); ok {
		// The protocol's own answers: an unknown tool, a resource that is none.
		return err
	}
	partway, stopped := errors.AsType[*stoppedPartway](err)
	if why, ok := refusal.Of(err); ok {
		if stopped {
			return refusal.New(partway.says + ": " + why.Error())
		}
		return why
	}
	says := failureText(err)
	if stopped {
		says = partway.says + "; " + partway.next
	}
	ref, _ := observe.RequestIDFromContext(ctx)
	slog.ErrorContext(ctx, "mcp: a call failed", "call", call, "reference", ref, "error", err)
	if ref != "" {
		says += " (reference " + ref + ")"
	}
	return refusal.New(says)
}

// failureText says what kind of failure err is, where that helps the caller to
// decide when to try again.
func failureText(err error) string {
	if errors.Is(err, store.ErrStreamBusy) {
		return apierror.MessageFor(apierror.CodePushInProgress, nil)
	}
	if u, ok := resilience.AsUnavailable(err); ok && u.Kind != resilience.KindAI {
		// A dependency is named for its kind and itself, as in "connector:figma".
		_, name, _ := strings.Cut(u.Dependency, ":")
		return fmt.Sprintf("the %s service is not available right now; try again in %d seconds", cmp.Or(name, u.Dependency), u.RetryAfterSeconds())
	}
	if class := resilience.ClassifyFailure(err, true); class != resilience.FailureOwn {
		return resilience.PublicReason(class, "")
	}
	return callFailed
}

// notFoundOr says that what is not found when err says that no such row exists,
// and is err otherwise. The stores wrap sql.ErrNoRows for a missing row.
func notFoundOr(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return refusal.New(what + " not found")
	}
	return err
}

// addTool registers a tool whose errors its caller reads as shown words them.
// Every tool is registered through it, or answers through shown itself.
func addTool[In, Out any](s *MCPServer, t *mcp.Tool, handle mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(s.server, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := handle(ctx, req, in)
		return res, out, shown(ctx, t.Name, err)
	})
}

// answerErrors words the errors of every method that is no tool call, and of
// the middleware behind it. A tool's own error is in its result.
//
// The SDK runs every call of a session under the context of the request that
// opened it, so each call is given the ID of its own request here. Without it
// every reference and log record of a session would name the first request.
func answerErrors() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if extra := req.GetExtra(); extra != nil {
				if id := extra.Header.Get(observe.RequestIDHeader); id != "" {
					ctx = observe.WithRequestID(ctx, id)
				}
			}
			res, err := next(ctx, method, req)
			if err != nil {
				return nil, shown(ctx, method, err)
			}
			return res, nil
		}
	}
}

// withRequestID passes the ID the request was given on in its header, where
// answerErrors reads it. The header a client sent holds any text.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		given := r.Clone(ctx)
		given.Header.Del(observe.RequestIDHeader)
		if id, ok := observe.RequestIDFromContext(ctx); ok {
			given.Header.Set(observe.RequestIDHeader, id)
		}
		next.ServeHTTP(w, given)
	})
}

// tokenError is what the endpoint answers for a token it could not verify: 401
// and the reason for one that does not stand, and a 500 when that could not be
// read, so that a client does not take a failed read for the end of its token.
func tokenError(ctx context.Context, err error) error {
	if why, ok := refusal.Of(err); ok {
		return &tokenRefusal{why.Error()}
	}
	return shown(ctx, "sign-in", err)
}

// tokenRefusal is an auth.ErrInvalidToken that says why.
type tokenRefusal struct{ says string }

func (e *tokenRefusal) Error() string        { return e.says }
func (e *tokenRefusal) Is(target error) bool { return target == auth.ErrInvalidToken }
