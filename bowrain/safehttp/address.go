package safehttp

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var (
	errInvalidAddress  = errors.New("invalid address")
	errInvalidRedirect = errors.New("the redirect goes to an invalid address")
)

// LogAddress is rawURL up to its path, the part of an address a log may hold.
// Its user information, query and fragment can carry a credential or a
// person's own words. It is empty for text that is no address with a host.
func LogAddress(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// WithoutAddress is err with the address taken out. An HTTP client names the
// whole address in its errors, a presigned URL or a webhook's own token
// included, so an error that can reach a log or a response goes through here.
// What went wrong stays, and errors.Is and errors.As still find it. The cause
// is left out in two cases, where its text quotes the address: an address that
// does not parse, and a redirect to one.
func WithoutAddress(err error) error {
	ue, ok := errors.AsType[*url.Error](err)
	switch {
	case !ok:
		return err
	case ue.Op == "parse":
		return errInvalidAddress
	case strings.HasPrefix(ue.Err.Error(), "failed to parse Location header"):
		return fmt.Errorf("%s: %w", ue.Op, errInvalidRedirect)
	}
	return fmt.Errorf("%s: %w", ue.Op, WithoutAddress(ue.Err))
}
