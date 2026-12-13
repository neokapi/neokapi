package workspace_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/core/workspace/workspacetest"
)

func TestFileRemoteConformance(t *testing.T) {
	workspacetest.RunRemoteConformance(t, func(t *testing.T) func(t *testing.T) workspace.Remote {
		share := filepath.Join(t.TempDir(), "share")
		require.NoError(t, os.Mkdir(share, 0o755))
		dir := filepath.Join(share, "project")
		return func(*testing.T) workspace.Remote { return workspace.NewFileRemote(dir) }
	})
}

func TestMemoryRemoteConformance(t *testing.T) {
	workspacetest.RunRemoteConformance(t, func(t *testing.T) func(t *testing.T) workspace.Remote {
		shared, err := workspace.NewMemoryRemote("context.kpz")
		require.NoError(t, err)
		return func(*testing.T) workspace.Remote { return shared }
	})
}

func TestFileRemoteReportsAMissingShare(t *testing.T) {
	r := workspace.NewFileRemote(filepath.Join(t.TempDir(), "not-mounted", "team", "project"))
	_, err := r.List(t.Context(), workspace.RemoteLogDir)
	require.ErrorIs(t, err, workspace.ErrRemoteUnreachable)
}
