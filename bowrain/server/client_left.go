package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
)

// statusClientClosed is the status recorded for a request its client ended,
// which no client reads.
const statusClientClosed = apierror.StatusClientClosed

// queryCanceled is the SQLSTATE of a statement that ended with its request: the
// connection pool cancels it in PostgreSQL (storage.OpenPostgres).
const queryCanceled = "57014"

// clientLeft reports whether err comes from a client that ended the request
// before the answer, as when a person leaves a page or stops a command. A
// failure with another cause stays a failure, also when the client is gone.
func clientLeft(c *echo.Context, err error) bool {
	if !errors.Is(c.Request().Context().Err(), context.Canceled) {
		return false
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code == queryCanceled
	}
	// A write of the answer to a closed connection fails with one of these.
	if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	// database/sql rolls the transaction of an ended request back, and a commit
	// after that returns sql.ErrTxDone.
	return errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrTxDone)
}

// answerClientLeft ends such a request with statusClientClosed. The log line
// keeps the error, at INFO: the request is no failure of the server.
func answerClientLeft(c *echo.Context, err error) error {
	slog.InfoContext(c.Request().Context(), "client ended the request",
		"method", c.Request().Method, "path", c.Path(), "reference", requestID(c), "error", err)
	if r, rerr := echo.UnwrapResponse(c.Response()); rerr == nil && r.Committed {
		return nil // a stream keeps the status it began with
	}
	return c.NoContent(statusClientClosed)
}

// endLeftRequests answers a request its client ended, so the error handler does
// not report it to Sentry, and the request log, the metrics and the trace before
// this middleware record one status for it.
func endLeftRequests() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			err := next(c)
			if err != nil && clientLeft(c, err) {
				return answerClientLeft(c, err)
			}
			return err
		}
	}
}
