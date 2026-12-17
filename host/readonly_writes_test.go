package host

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A read-only command run again on an unchanged project leaves every store as
// it found it: the workspace (its registry, operation log and context stores)
// and the checkout's state (the project store and the caches). The first run
// of each command may register the project and fill the caches; a later run
// writes nothing, so the log's position stays still and nothing a cache keys
// on moves.
//
// The caches trust an input only once it is older than the recording by a
// racy window (checkCacheRacy, the content index's contentIndexRacy), and
// record it again in the first run that finds it old enough. With inputs
// written moments ago, that run is whichever one the clock reaches first.
// So the test ages the project's files before the first run, and the stores
// the first run wrote after it: the run after that records what every later
// run trusts, and the one after it must write nothing. The project directory
// is aged before any run because macOS moves a directory's birth time back
// with its modification time, and the birth time is part of the checkout's
// identity.
func TestReadOnlyCommandsWriteNothingTheSecondTime(t *testing.T) {
	root, _ := lookCacheProject(t)
	ageFiles(t, root)
	workspaceRoot := t.TempDir()
	newApp := func() *App {
		a := &App{SourceLang: "en"}
		a.SetWorkspaceRoot(workspaceRoot)
		t.Cleanup(a.Shutdown)
		return a
	}
	dataRoot := os.Getenv("KAPI_DATA_DIR")
	require.NotEmpty(t, dataRoot)

	runAll := func() {
		app := newApp()
		_, err := app.LookProject(lookCommand(t.Context(), recipeOf(root)))
		require.NoError(t, err)
		app.Shutdown()

		app = newApp()
		cmd := executionCommand(t)
		cmd.Flags().String(projectFlagName, recipeOf(root), "")
		_, err = app.ComputeCheck(cmd, nil)
		require.NoError(t, err)
		app.Shutdown()

		app = newApp()
		status := NewEnvCommand(t.Context(), "status")
		AddProjectFlag(status)
		AddStatusFlags(status)
		require.NoError(t, status.Flags().Set("project", recipeOf(root)))
		require.NoError(t, status.Flags().Set("json", "true"))
		_, err = captureStdout(t, func() error { return app.RunStatus(status, nil) })
		require.NoError(t, err)
		app.Shutdown()
	}

	runAll()
	ageFiles(t, workspaceRoot, dataRoot, ConfigDir())
	runAll()
	beforeWS, beforeData := snapshotStores(t, workspaceRoot), snapshotStores(t, dataRoot)
	require.NotEmpty(t, beforeWS, "the first run registered the project")
	runAll()
	assert.Equal(t, beforeWS, snapshotStores(t, workspaceRoot), "a run on an unchanged project wrote to the workspace")
	assert.Equal(t, beforeData, snapshotStores(t, dataRoot), "a run on an unchanged project wrote to the checkout's state")
}

// ageFiles sets the modification time of every file and directory under
// each root that exists to an hour ago.
func ageFiles(t *testing.T, roots ...string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	for _, root := range roots {
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		require.NoError(t, filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(path, old, old)
		}))
	}
}

// snapshotStores maps every file under root to the digest of its bytes,
// leaving out the lock files and SQLite's shared-memory index, which a reader
// touches without writing.
func snapshotStores(t *testing.T, root string) map[string]string {
	t.Helper()
	sums := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if strings.HasSuffix(path, ".lock") || strings.HasSuffix(path, "-shm") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		rel, _ := filepath.Rel(root, path)
		sums[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	require.NoError(t, err)
	return sums
}
