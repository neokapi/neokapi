package host

import "github.com/neokapi/neokapi/core/project"

// Every surface built on host keeps the content index: content resolution
// lists a directory again only when its modification time changed
// (core/project.KeepContentIndex, docs/internals/performance.md).
func init() {
	project.KeepContentIndex = true
}
