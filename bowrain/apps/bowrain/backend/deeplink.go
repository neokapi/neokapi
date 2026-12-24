package backend

import (
	"log/slog"
	"net"
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/core/version"
)

// devBuild reports whether this binary was built from a working tree. Only a
// development build accepts a deep link to a server on plain http, and then
// only on this machine. Tests replace it.
var devBuild = version.IsDevBuild

// DeepLink is a page of a Bowrain server that a link outside the app opens.
type DeepLink struct {
	// ServerURL is the origin of the server, as the link names it.
	ServerURL string `json:"server_url"`
	// Path is the address of the page on that server: its path, query and
	// fragment.
	Path string `json:"path"`
}

// HandleDeepLink takes a link the system opened the app with: the address of a
// page of a Bowrain server, without the "bowrain:" prefix. The app sends that
// server nothing. The link waits for the window (TakeDeepLink), which asks the
// person about a server they are not signed in to. The address may hold the
// words of a sentence, so it is not logged.
func (a *App) HandleDeepLink(webURL string) {
	page, err := url.Parse(webURL)
	if err != nil || !deepLinkServerAllowed(page, devBuild()) {
		slog.Info("bowrain: ignored a link that names no server the app accepts")
		return
	}
	link := &DeepLink{ServerURL: page.Scheme + "://" + page.Host}
	page.Scheme, page.Host = "", ""
	link.Path = "/" + strings.TrimLeft(page.String(), "/")

	a.mu.Lock()
	a.deepLink = link
	a.mu.Unlock()
	a.emit("deep-link", nil)
}

// TakeDeepLink returns the link that waits to be opened, once, or nil. The
// window asks when it starts, for a link that started the app, and at each
// deep-link event.
func (a *App) TakeDeepLink() *DeepLink {
	a.mu.Lock()
	defer a.mu.Unlock()
	link := a.deepLink
	a.deepLink = nil
	return link
}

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
