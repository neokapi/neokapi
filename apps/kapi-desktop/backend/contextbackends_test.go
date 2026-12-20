package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
)

// The desktop opens every context backend a recipe can share through, as the
// kapi binary does.
func TestTheDesktopOpensEveryContextBackend(t *testing.T) {
	for _, kind := range []string{project.ContextBackendLocal, project.ContextBackendVenue} {
		assert.True(t, host.HasContextRemote(kind), "no %s backend in the desktop build", kind)
	}
}
