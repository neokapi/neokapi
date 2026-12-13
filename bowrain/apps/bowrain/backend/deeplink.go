package backend

import (
	"net"
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/core/version"
)

// devBuild reports whether this binary was built from a working tree. Only a
// development build accepts a deep link to a server on plain http, and then
// only on this machine. Tests replace it.
var devBuild = version.IsDevBuild

// deepLinkServerAllowed reports whether a deep link may name the server it
// points at. A link arrives from outside the app, so the server it names is
// untrusted: it must be https with a host and no credentials, or http on
// localhost in a development build. The sign-in screen asks the person before
// it switches to a server the app does not already know.
func deepLinkServerAllowed(u *url.URL, dev bool) bool {
	if u == nil || u.Host == "" || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		return dev && isLoopbackHost(u.Hostname())
	default:
		return false
	}
}

// isLoopbackHost reports whether host names this machine.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
