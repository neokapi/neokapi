// Package slug is the rule for the name a hosted workspace or project has in
// an address.
package slug

import (
	"errors"
	"regexp"
	"strings"
)

// The least and the most characters of a slug.
const (
	Min = 2
	Max = 64
)

var pattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

// Check says what is wrong with s as a slug, and nil when nothing is.
func Check(s string) error {
	switch {
	case len(s) < Min:
		return errors.New("slug must be at least 2 characters")
	case len(s) > Max:
		return errors.New("slug must be at most 64 characters")
	case strings.Contains(s, "--"):
		return errors.New("slug must not contain consecutive hyphens")
	case !pattern.MatchString(s):
		return errors.New("slug must contain only lowercase alphanumeric characters and hyphens, and must not start or end with a hyphen")
	}
	return nil
}
