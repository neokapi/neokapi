package safehttp

import (
	"errors"
	"fmt"
	"net/url"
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
// What went wrong stays, and errors.Is and errors.As still find it.
func WithoutAddress(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
