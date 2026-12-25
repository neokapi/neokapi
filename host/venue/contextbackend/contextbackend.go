// Package contextbackend makes the bowrain context backend available to every
// project: a recipe with `context: {backend: server}` shares its context with
// the Bowrain project its `server:` block connects to, through
// host/venue/contextremote.
//
// Importing the package registers the "server" backend with the host.
package contextbackend

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

func init() {
	host.RegisterContextRemote(project.ContextBackendVenue, open)
}

// open builds the remote on the project the host resolved from the recipe's
// `server:` block.
func open(_ context.Context, spec project.ContextBackend) (workspace.Remote, error) {
	if spec.Venue == nil {
		return nil, errors.New("bowrain: the backend was not resolved from the server: block of kapi.yaml")
	}
	return contextremote.New(contextremote.Options{URL: spec.Venue.URL})
}
