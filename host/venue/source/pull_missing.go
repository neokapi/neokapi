package source

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/neokapi/neokapi/core/rootpath"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// missingTargets returns the target files earlier pulls of this stream wrote
// into one of locales that are gone from the checkout. A file whose source is
// gone too is left out: a pull retires that item and writes nothing for it.
func (c *Connector) missingTargets(locales []string) []bproject.PulledFile {
	var gone []bproject.PulledFile
	for _, f := range c.cache.Pulled[heldStream(c.stream)] {
		if slices.Contains(locales, f.Language) && c.absent(f.File) && !c.absent(f.Item) {
			gone = append(gone, f)
		}
	}
	return gone
}

// absent reports whether no file is at rel, a path inside the project.
func (c *Connector) absent(rel string) bool {
	_, err := rootpath.CheckRegular(c.project.Root, c.project.ResolvePath(rel))
	return errors.Is(err, fs.ErrNotExist) && !escapes(err)
}

// andOthers is the tail of a sentence that names one file of n+1.
func andOthers(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return " and 1 other file"
	default:
		return fmt.Sprintf(" and %d other files", n)
	}
}
