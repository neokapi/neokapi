package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
)

// A project the server creates gets its context identity at once: a context
// key (workspace.ProjectKey) and a log whose first segment the server writes.
// Every write to the workspace's terms and voice is then recorded in the
// project's log from the start, and a checkout that connects to the project
// adopts the key rather than minting one of its own.

// maxContextKey bounds a context key a creator names, as the recipe bounds a
// project id.
const maxContextKey = 200

// MintContextKey gives p the context key it is created with, when it names
// none: the project's id when that is a recipe's project id, so a checkout
// creating the project keeps its own identity, and a fresh project id
// otherwise.
func MintContextKey(p *Project) {
	if p == nil || p.ContextKey != "" {
		return
	}
	if strings.HasPrefix(p.ID, coreproj.IDPrefix) && coreproj.ValidateID(p.ID) == nil {
		p.ContextKey = p.ID
		return
	}
	p.ContextKey = coreproj.NewID()
}

// ValidateContextKey checks a context key a creator names: a recipe's
// identity (KapiProject.Identity), never the key derived from one checkout.
func ValidateContextKey(key string) error {
	switch {
	case key == "":
		return nil
	case len(key) > maxContextKey:
		return fmt.Errorf("context key: longer than %d characters", maxContextKey)
	case strings.TrimSpace(key) != key || strings.ContainsAny(key, "\x00\n\r\t"):
		return errors.New("context key: carries whitespace or control characters")
	case workspace.IsCheckoutKey(workspace.ProjectKey(key)):
		return fmt.Errorf("context key: %q is derived from one checkout; give the recipe an id: first", key)
	case strings.HasPrefix(key, coreproj.IDPrefix):
		return coreproj.ValidateID(key)
	}
	return nil
}

// FirstSegment is the segment that opens the log of the project keyed by key:
// one workspace.OpCreateProject operation, named under ServerWriter.
func FirstSegment(key string, at time.Time) (ContextObject, error) {
	if key == "" {
		return ContextObject{}, errors.New("open a project's log: the key is empty")
	}
	op := workspace.ProjectCreated(workspace.ProjectKey(key), at)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return ContextObject{}, err
	}
	return ContextObject{Name: workspace.SegmentName(ServerWriter, op.ID), Data: data}, nil
}
