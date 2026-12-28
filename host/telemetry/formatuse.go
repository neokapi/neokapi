package telemetry

import (
	"slices"
	"strings"
	"sync"
)

// FormatUse collects the formats that a program reads and writes, until Take.
// The zero value is ready to use. It keeps the ids in memory and writes
// nothing.
type FormatUse struct {
	mu      sync.Mutex
	read    []string
	written []string
}

// Used adds the id of a format that was read, or written when write is set.
func (u *FormatUse) Used(id string, write bool) {
	id, _, _ = strings.Cut(id, "@") // "html@1.2" is a version of "html"
	u.mu.Lock()
	defer u.mu.Unlock()
	list := &u.read
	if write {
		list = &u.written
	}
	if !slices.Contains(*list, id) {
		*list = append(*list, id)
	}
}

// Take returns the formats collected since the last call, and starts again.
func (u *FormatUse) Take() (read, written []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	read, written = u.read, u.written
	u.read, u.written = nil, nil
	return read, written
}
