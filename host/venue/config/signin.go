package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrNoSignInForServer is SignInFor's answer when the stored sign-in names
// another server than the one asked for, or none.
var ErrNoSignInForServer = errors.New("the stored sign-in does not name this server")

// SignInFor returns the stored sign-in for server and server's normalised
// URL, which is where a request carrying the sign-in's tokens goes. A
// recipe names the server, and anyone can write a recipe, so the tokens go
// only to the server the sign-in itself names: a sign-in that names another
// server, or none (KAPI_SERVER_TOKEN without KAPI_SERVER_URL), is refused
// with ErrNoSignInForServer. A plain http:// server is refused unless it is
// this machine, because every request carries a bearer token.
func SignInFor(server string) (*StoredAuth, string, error) {
	normalized := NormalizeServerURL(strings.TrimSpace(server))
	u, err := url.Parse(normalized)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", fmt.Errorf("%q is not a server URL", server)
	}
	if u.Scheme == "http" && !IsLoopbackHost(u.Hostname()) {
		return nil, "", fmt.Errorf("%s sends the sign-in unencrypted: give the server an https:// address (http:// is taken for localhost only)", normalized)
	}
	auth, err := LoadAuth()
	if err != nil {
		return nil, "", err
	}
	if auth == nil || auth.AccessToken == "" || NormalizeServerURL(auth.ServerURL) != normalized {
		return nil, "", fmt.Errorf("%w: %s", ErrNoSignInForServer, normalized)
	}
	return auth, normalized, nil
}

// IsLoopbackHost reports whether host names this machine.
func IsLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
