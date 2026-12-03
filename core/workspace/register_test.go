package workspace_test

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Opening a project again changes nothing a reader of the registry sees:
// every read-only kapi command opens the project, and none of them should
// write to the workspace. The last-active time moves forward once it is older
// than ActiveResolution, still without an operation.
func TestRegister_UnchangedRegistrationWritesNothing(t *testing.T) {
	ctx := t.Context()
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })

	first, err := ws.Register(ctx, "compass", "Compass", "/learn/compass")
	require.NoError(t, err)
	head, err := ws.Head(ctx)
	require.NoError(t, err)
	seen := func() string {
		var at string
		require.NoError(t, ws.Registry().QueryRowContext(ctx,
			`SELECT seen_at FROM workspace_checkouts WHERE project = 'compass'`).Scan(&at))
		return at
	}
	firstSeen := seen()

	again, err := ws.Register(ctx, "compass", "Compass", "/learn/compass")
	require.NoError(t, err)
	assert.Equal(t, first, again, "the registration is returned as it stands")
	assert.Equal(t, firstSeen, seen(), "the checkout's stamp is not rewritten")
	after, err := ws.Head(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, after, "no operation is recorded")

	// A stamp older than the resolution moves forward.
	old := time.Now().UTC().Add(-2 * workspace.ActiveResolution).Format(time.RFC3339Nano)
	_, err = ws.Registry().ExecContext(ctx,
		`UPDATE workspace_projects SET last_active = ? WHERE key = 'compass'`, old)
	require.NoError(t, err)
	before := time.Now().UTC().Add(-time.Second)
	moved, err := ws.Register(ctx, "compass", "Compass", "/learn/compass")
	require.NoError(t, err)
	assert.False(t, moved.LastActive.Before(before), "a stale last-active time is stamped with now")
	after, err = ws.Head(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, after, "refreshing the stamp records no operation")

	// A new checkout is a change, whatever the stamp.
	added, err := ws.Register(ctx, "compass", "Compass", "/work/compass")
	require.NoError(t, err)
	assert.Equal(t, []string{"/learn/compass", "/work/compass"}, added.Checkouts)
	after, err = ws.Head(ctx)
	require.NoError(t, err)
	assert.Greater(t, after, head, "a checkout not seen before is recorded")
}
