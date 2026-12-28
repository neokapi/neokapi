package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/apierror"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// apiErr writes the standard API error envelope (see bowrain/apierror):
// the stable code in "error" (unchanged wire contract), a human sentence in
// "message", the request correlation ID in "reference", and any structured
// detail fields merged at the top level.
//
// Handlers adopt this in place of ad-hoc c.JSON(status, ErrorResponse{…}) /
// map writes; the central httpErrorHandler remains the backstop for errors
// returned up the Echo chain (echo.NewHTTPError, panics).
func apiErr(c *echo.Context, status int, code string, details ...map[string]any) error {
	return apierror.Write(c, status, code, details...)
}

// serverErr reports a failure that is ours rather than the caller's.
//
// It returns the error instead of writing a response. The central
// httpErrorHandler renders it: it logs the raw text against the request's
// reference ID and reports it to Sentry, and the client receives only the
// generic 5xx envelope. A handler that writes its own 500 with c.JSON skips
// that step and ships a database error, column list or absolute path to the
// caller.
//
// Wrap with %w to add context. It reaches the log and nothing else, so it can
// be as specific as the operator needs:
//
//	return serverErr(c, fmt.Errorf("store block %s: %w", blockID, err))
//
// An open-circuit rejection renders as the typed 503 with its Retry-After. A
// nil error becomes a 500, never a silent 200: the handler believed it had
// failed.
//
// TestNo5xxResponseCarriesInternalDetail holds the whole package to this.
func serverErr(c *echo.Context, err error) error {
	if err == nil {
		return errors.New("serverErr called with a nil error")
	}
	if resp, ok := unavailableErr(c, err); ok {
		return resp
	}
	return err
}

// projectErr answers a 404 when err says the project the request names does
// not exist, and serverErr otherwise. A request for a deleted project, or for
// an id that never named one, is the caller's mistake and not a failure.
func projectErr(c *echo.Context, err error) error {
	if errors.Is(err, errNoProject) || errors.Is(err, platstore.ErrNoContextProject) {
		return notFound(c, errNoProject.Error())
	}
	return serverErr(c, err)
}

// noSuchProject turns a project read's sql.ErrNoRows into errNoProject, so a
// caller can tell a missing project from a failed read.
func noSuchProject(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errNoProject
	}
	return err
}

// serverErrStatus is serverErr for a 5xx the handler means specifically: a 502
// because an upstream connector answered badly, a 503 because a store this
// workspace needs is not configured. A bare error would render as 500 and lose
// that distinction, so the status travels as an echo.HTTPError and the cause
// travels wrapped inside it, where httpErrorHandler logs it and strips it from
// the body.
//
// Use serverErr for the ordinary case; reach for this only when the status is a
// deliberate statement about *where* the failure was, not merely that it
// happened.
func serverErrStatus(c *echo.Context, status int, err error) error {
	if err == nil {
		return errors.New("serverErrStatus called with a nil error")
	}
	if resp, ok := unavailableErr(c, err); ok {
		return resp
	}
	return echo.NewHTTPError(status, http.StatusText(status)).Wrap(err)
}

// streamRetryAfter is the Retry-After, in seconds, of a write refused because a
// push is being applied to its stream.
const streamRetryAfter = "5"

// unavailableErr renders an open-circuit rejection, a write that waited as long
// as it may for a push (store.ErrStreamBusy), or a governing context that could
// not be read (jobs.ContextUnreadError), as a typed 503 and reports whether it
// applied. Once it has written the 503 it returns errAnswered, never
// nil, so a guard that answers a failed read with serverErr stops its caller
// rather than letting the handler carry on past the 503. It returns
// (nil, false) for every other error, so a handler's own error handling stays
// exactly as it was:
//
//	if err != nil {
//	    if resp, ok := unavailableErr(c, err); ok {
//	        return resp
//	    }
//	    …existing handling…
//	}
//
// This is deliberately not a 500. Nothing broke: a dependency is known to be
// down, we declined to call it, and the work is recoverable by waiting. The
// client gets a distinct code, a Retry-After, and enough detail to say so
// plainly instead of showing a failure the user cannot act on.
func unavailableErr(c *echo.Context, err error) (error, bool) {
	if errors.Is(err, platstore.ErrStreamBusy) {
		c.Response().Header().Set("Retry-After", streamRetryAfter)
		_ = apiErr(c, http.StatusServiceUnavailable, apierror.CodePushInProgress, nil)
		return errAnswered, true
	}
	if unread := jobs.ContextUnread(err); unread != nil {
		_ = apiErr(c, http.StatusServiceUnavailable, apierror.CodeContextUnread, map[string]any{"part": unread.Part})
		return errAnswered, true
	}
	if _, ok := errors.AsType[*jobs.ProviderUnreadError](err); ok {
		_ = apiErr(c, http.StatusServiceUnavailable, apierror.CodeContextUnread, map[string]any{"part": "the AI provider of this workspace"})
		return errAnswered, true
	}
	u, ok := resilience.AsUnavailable(err)
	if !ok {
		return nil, false
	}
	retry := u.RetryAfterSeconds()
	c.Response().Header().Set("Retry-After", strconv.Itoa(retry))

	code := apierror.CodeDependencyUnavailable
	if u.Kind == resilience.KindAI {
		code = apierror.CodeAIUnavailable
	}
	_ = apiErr(c, http.StatusServiceUnavailable, code, map[string]any{
		"dependency":          u.Dependency,
		"retry_after_seconds": retry,
	})
	return errAnswered, true
}

// The stable codes for a read a request turns on that failed. Each has a
// sentence that asks for another try.
const (
	codeStreamLookupFailed = "stream_lookup_failed"
	codeOwnerLookupFailed  = "source_owner_lookup_failed"
	codeClaimLookupFailed  = "claim_lookup_failed"
	// codeClaimFailed is a claim that did not finish and still works.
	codeClaimFailed = "project_claim_failed"
)

// codeClaimedByAnother refuses the claim of a project somebody else claimed.
const codeClaimedByAnother = "project_claimed_by_another"

// streamUnavailable answers a request whose stream could not be read.
func streamUnavailable(c *echo.Context, err error) error {
	return lookupFailed(c, codeStreamLookupFailed, err)
}

// ownerUnavailable answers a request when it could not be read who owns the
// source it is about (sourceSyncedFrom).
func ownerUnavailable(c *echo.Context, err error) error {
	return lookupFailed(c, codeOwnerLookupFailed, err)
}

// lookupFailed answers a 503 with code and logs the cause. The read may work a
// moment later, so the response says when to send the request again.
func lookupFailed(c *echo.Context, code string, err error) error {
	if resp, ok := unavailableErr(c, err); ok {
		return resp
	}
	slog.ErrorContext(c.Request().Context(), "a read the request turns on failed",
		"code", code, "path", c.Path(), "reference", apierror.RequestID(c), "error", err)
	c.Response().Header().Set("Retry-After", streamRetryAfter)
	return apiErr(c, http.StatusServiceUnavailable, code)
}

// notFoundOr answers 404 "<what> not found" when err says the row the request
// names does not exist, and serverErr otherwise. The stores wrap sql.ErrNoRows
// for a missing row; missing names any other sentinel that means the same. The
// store's own wording, SQL text included, never reaches the body.
func notFoundOr(c *echo.Context, err error, what string, missing ...error) error {
	if noSuch(err, missing...) {
		return notFound(c, what+" not found")
	}
	return serverErr(c, err)
}

// notFound answers a 404. A thing the caller may not see is answered by the same
// function as one that does not exist, so the two cannot be told apart.
func notFound(c *echo.Context, sentence string) error {
	return c.JSON(http.StatusNotFound, ErrorResponse{Error: sentence})
}

// noSuch reports whether err says that a row does not exist, rather than that
// it could not be read.
func noSuch(err error, missing ...error) bool {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errNoProject) || errors.Is(err, platstore.ErrNoContextProject) {
		return true
	}
	return slices.ContainsFunc(missing, func(m error) bool { return errors.Is(err, m) })
}

// refusedOr answers status with the refusal err carries (refusal.Error), and
// serverErr when it carries none, so what a store or a service words for the
// caller reaches the caller and a failed read or write does not.
func refusedOr(c *echo.Context, status int, err error) error {
	if r, ok := refusal.Of(err); ok {
		return apiErr(c, status, r.Error())
	}
	return serverErr(c, err)
}

// answered is what a guard returns after it wrote a refusal with err's writer:
// err itself, or errAnswered for the nil a written response gives.
func answered(err error) error {
	if err == nil {
		return errAnswered
	}
	return err
}

// requestProject reads the project a request's path names. It answers the
// request itself when it cannot, and the caller returns its error.
func (s *Server) requestProject(c *echo.Context) (*platstore.Project, error) {
	p, err := s.ContentStore.GetProject(c.Request().Context(), projectParam(c))
	if err != nil {
		return nil, answered(notFoundOr(c, err, "project"))
	}
	return p, nil
}

// requestWorkspace reads the workspace a request's path names, and answers the
// request itself when it cannot.
func (s *Server) requestWorkspace(c *echo.Context) (*platauth.Workspace, error) {
	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return nil, answered(notFoundOr(c, err, "workspace"))
	}
	return w, nil
}

// requestProfile reads the voice profile id of the request's workspace, and
// answers the request itself when it cannot. A profile of another workspace is
// not found.
func (s *Server) requestProfile(c *echo.Context, id string) (*coreprofile.VoiceProfile, error) {
	p, err := s.requestVoice(c).GetProfile(c.Request().Context(), id)
	if err != nil {
		return nil, answered(notFoundOr(c, err, "voice profile", platvoice.ErrProfileNotFound))
	}
	if !profileInRequestWorkspace(c, p) {
		return nil, answered(notFound(c, "voice profile not found"))
	}
	return p, nil
}

// projectRefusal is the change contract's answer to a project that could not
// be read.
func projectRefusal(ctx context.Context, projectID string, err error) *change.Error {
	if noSuch(err) {
		return &change.Error{Code: change.CodeNotFound, Message: "project not found"}
	}
	return unreachable(ctx, err, "the project could not be read; try again", "project", projectID)
}

// unreachable is a refusal of the change contract for a read or a write that
// failed: message says what to do, and the cause goes to the log.
func unreachable(ctx context.Context, err error, message string, attrs ...any) *change.Error {
	slog.ErrorContext(ctx, "change contract: "+message, append(attrs, "error", err)...)
	return &change.Error{Code: change.CodeUnreachable, Message: message}
}

// unreadNote is the note an answer carries in place of one of its parts that
// could not be read. A refusal says why in its own words; every other cause goes
// to the log.
func unreadNote(ctx context.Context, what string, err error, attrs ...any) string {
	if why, ok := refusal.Of(err); ok {
		return what + " cannot be used: " + why.Error()
	}
	slog.ErrorContext(ctx, what+" could not be read, and the answer says so", append(attrs, "error", err)...)
	return what + " could not be read; try again"
}
