package observe

import (
	"log/slog"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

const RequestIDHeader = "X-Request-ID"

// maxRequestID is the longest id a client can give its request.
const maxRequestID = 64

// validRequestID reports whether id is one a client may give its request:
// letters, digits, '.', '_' and '-'. The id goes into the logs, the audit log
// and the events every member of the workspace is sent.
func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestID {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// RequestIDMiddleware gives each request an ID: the one its client sent, when
// that is a valid one, and a new one otherwise. The ID is set in the response
// header and stored in the context as a child slog logger with "request_id"
// pre-attached.
func RequestIDMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			reqID := c.Request().Header.Get(RequestIDHeader)
			if !validRequestID(reqID) {
				reqID = uuid.New().String()
			}
			c.Response().Header().Set(RequestIDHeader, reqID)
			c.Set("request_id", reqID)

			// Store the ID as a plain context value so ContextHandler stamps it
			// onto every *Context log record, and keep the child logger for
			// callers that use observe.Logger(ctx) directly.
			ctx := WithRequestID(c.Request().Context(), reqID)
			childLogger := slog.Default().With("request_id", reqID)
			ctx = WithLogger(ctx, childLogger)
			c.SetRequest(c.Request().WithContext(ctx))

			return next(c)
		}
	}
}
