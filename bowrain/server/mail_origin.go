package server

import (
	"context"
	"log/slog"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/applink"
)

// mailOrigin is the address that the links of an email start with, which is
// this app's own. An email is read apart from the request that led to it, so
// the address comes from the configuration. ownOrigin and mailOrigin are the
// only functions that make one.
type mailOrigin struct{ address string }

// ownOrigin is the address this server was told it has (Config.AppPublicURL).
func (s *Server) ownOrigin() mailOrigin { return mailOrigin{s.Config.AppPublicURL} }

// mailOrigin is ownOrigin for an email sent from a request. In development, a
// server that was told no address uses the one the request came to.
func (s *Server) mailOrigin(c *echo.Context) mailOrigin {
	if s.Config.AppPublicURL == "" && s.Config.DevMode {
		return mailOrigin{requestBaseURL(c)}
	}
	return s.ownOrigin()
}

// sendsEmail reports whether this server sends emails at all: it has a sender,
// and it knows the address their links start with.
func (s *Server) sendsEmail(c *echo.Context) bool {
	return s.Mailer != nil && s.mailOrigin(c).link("/") != ""
}

// link is the full address of a page of the app, or "" when this server does
// not know its own.
func (o mailOrigin) link(page string) string { return applink.Absolute(o.address, page) }

// linkFor is link for the named email. The email is not sent without its link,
// so an empty one is logged with the setting that is missing. attrs say which
// email it was, and never the link, which can hold a token.
func (o mailOrigin) linkFor(ctx context.Context, email, page string, attrs ...any) string {
	link := o.link(page)
	if link == "" {
		slog.WarnContext(ctx, email+" not sent: this server does not know its own address; set BOWRAIN_APP_PUBLIC_URL", attrs...)
	}
	return link
}
