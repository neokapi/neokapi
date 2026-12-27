package dataroot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/version"
)

// place is an empty default data root for one test.
func place(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "share", "kapi")
}

func devBuild(at string) build {
	return build{version: "v1.5.1-20-g64b8d9742", dev: true, place: at}
}

func published(at string) build { return build{version: "1.5.1", place: at} }

// withData gives root saved data under name.
func withData(t *testing.T, root, name string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(root, name), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, name, "data"), []byte("a person's"), 0o644))
}

func marked(t *testing.T, root string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(root, DevBuildMark))
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	require.NoError(t, err)
	return true
}

func TestDevBuildStopsAtDataWithNoMark(t *testing.T) {
	for _, name := range []string{WorkspacesDirName, CheckoutsDirName, DraftsDirName} {
		t.Run(name, func(t *testing.T) {
			root := place(t)
			withData(t, root, name)
			b := devBuild(root)

			for what, err := range map[string]error{
				"check": checkBuild(root, b),
				"admit": admitBuild(filepath.Join(root, name), b),
			} {
				require.ErrorIs(t, err, ErrDevBuild, what)
				var stop *DevBuildError
				require.ErrorAs(t, err, &stop, what)
				assert.Equal(t, root, stop.Dir, what)
				for _, part := range []string{b.version, root, EnvDir, EnvAllowDevBuild + "=1"} {
					assert.Contains(t, err.Error(), part, what)
				}
			}
			assert.False(t, marked(t, root), "a build that stopped writes nothing")
		})
	}
}

func TestDevBuildKeepsAWorkspaceItMade(t *testing.T) {
	root := place(t)
	b := devBuild(root)

	require.NoError(t, checkBuild(root, b))
	assert.NoDirExists(t, root, "the check writes nothing")

	require.NoError(t, admitBuild(filepath.Join(root, WorkspacesDirName, "default"), b))
	assert.True(t, marked(t, root), "the mark is there before the first data")

	withData(t, root, WorkspacesDirName)
	require.NoError(t, checkBuild(root, b))
	require.NoError(t, admitBuild(filepath.Join(root, WorkspacesDirName, "default"), b))
	assert.True(t, marked(t, root))
}

func TestPublishedBuildMakesAWorkspaceAPersons(t *testing.T) {
	root := place(t)
	require.NoError(t, admitBuild(root, devBuild(root)))
	withData(t, root, WorkspacesDirName)

	require.NoError(t, checkBuild(root, published(root)))
	assert.True(t, marked(t, root), "the check writes nothing")
	require.NoError(t, admitBuild(filepath.Join(root, WorkspacesDirName, "default"), published(root)))
	assert.False(t, marked(t, root))

	assert.ErrorIs(t, checkBuild(root, devBuild(root)), ErrDevBuild)
}

func TestPublishedBuildLeavesNoMark(t *testing.T) {
	root := place(t)
	require.NoError(t, admitBuild(root, published(root)))
	assert.NoDirExists(t, root)
}

// The setting opens a person's workspace and leaves it a person's: the next
// development build without the setting stops again.
func TestSettingAllowsOneProcess(t *testing.T) {
	root := place(t)
	withData(t, root, WorkspacesDirName)
	allowed := devBuild(root)
	allowed.allowed = true

	require.NoError(t, checkBuild(root, allowed))
	require.NoError(t, admitBuild(root, allowed))
	assert.False(t, marked(t, root))
	assert.ErrorIs(t, admitBuild(root, devBuild(root)), ErrDevBuild)
}

func TestSettingValues(t *testing.T) {
	for _, value := range []string{"1", "true", "yes", "TRUE", " YES "} {
		assert.True(t, devBuildAllowed(value), "%q", value)
	}
	for _, value := range []string{"", "0", "false", "no", "on"} {
		assert.False(t, devBuildAllowed(value), "%q", value)
	}
}

// The plugins and the lock files under the data root are no person's data.
func TestPluginsAndLocksAreNotSavedData(t *testing.T) {
	root := place(t)
	withData(t, root, "plugins")
	withData(t, root, "locks")
	require.NoError(t, checkBuild(root, devBuild(root)))
	require.NoError(t, admitBuild(root, devBuild(root)))
	assert.True(t, marked(t, root))
}

func TestRuleAppliesToTheDefaultPlaceOnly(t *testing.T) {
	root := place(t)
	withData(t, root, WorkspacesDirName)
	elsewhere := place(t)
	withData(t, elsewhere, WorkspacesDirName)

	require.NoError(t, checkBuild(elsewhere, devBuild(root)))
	require.NoError(t, admitBuild(filepath.Join(elsewhere, WorkspacesDirName), devBuild(root)))
	assert.False(t, marked(t, elsewhere))

	// A sibling whose name starts with the same letters is another place.
	require.NoError(t, admitBuild(root+"-other", devBuild(root)))
}

// A variable that names the default place, or a link to it, does not move the
// data root anywhere else.
func TestRuleAppliesThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	root := place(t)
	withData(t, root, WorkspacesDirName)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(root, link))
	require.ErrorIs(t, checkBuild(link, devBuild(root)), ErrDevBuild)
	require.ErrorIs(t, admitBuild(filepath.Join(link, WorkspacesDirName), devBuild(root)), ErrDevBuild)
}

func TestDefaultDirIgnoresTheVariablesThatMoveIt(t *testing.T) {
	env := map[string]string{
		EnvDir: "/elsewhere", envXDGDataHome: "/xdg",
		"HOME": "/home/ada", "USERPROFILE": `C:\ada`, "LOCALAPPDATA": `C:\ada\local`,
	}
	getenv := func(k string) string { return env[k] }
	assert.Equal(t, filepath.Join("/home/ada", ".local", "share", "kapi"), defaultDir(getenv, "linux"))
	assert.Equal(t, filepath.Join("/home/ada", "Library", "Application Support", "kapi"), defaultDir(getenv, "darwin"))
	assert.Equal(t, filepath.Join(`C:\ada\local`, "kapi"), defaultDir(getenv, "windows"))
}

// atDefaultPlace points this process's data root at the default place of a
// throwaway home and returns it.
func atDefaultPlace(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv(EnvAllowDevBuild, "")
	root := DefaultDir()
	t.Setenv(EnvDir, root)
	return root
}

func asVersion(t *testing.T, v string) {
	t.Helper()
	saved := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = saved })
}

// The state of a checkout follows a rename, which moves a directory in the
// data root although nothing asked to write. A development build moves none.
func TestDevBuildMovesNoCheckoutState(t *testing.T) {
	root := atDefaultPlace(t)
	asVersion(t, "1.5.1")
	parent := t.TempDir()
	old := filepath.Join(parent, "old")
	require.NoError(t, os.Mkdir(old, 0o755))
	dir, _, err := EnsureCheckoutDir(old)
	require.NoError(t, err)
	renamed := filepath.Join(parent, "renamed")
	require.NoError(t, os.Rename(old, renamed))

	asVersion(t, "dev")
	_ = CheckoutDir(renamed)
	assert.DirExists(t, dir)
	_, _, err = EnsureCheckoutDir(renamed)
	require.ErrorIs(t, err, ErrDevBuild)
	_, err = MarkTold(dir, "notice")
	require.ErrorIs(t, err, ErrDevBuild)
	assert.False(t, marked(t, root))
	assert.Len(t, Checkouts(), 1)
}

func TestEnsureCheckoutDirMarksADevelopmentWorkspace(t *testing.T) {
	root := atDefaultPlace(t)
	asVersion(t, "dev")
	checkout := t.TempDir()
	_, _, err := EnsureCheckoutDir(checkout)
	require.NoError(t, err)
	assert.True(t, marked(t, root))
	_, _, err = EnsureCheckoutDir(checkout)
	require.NoError(t, err)

	asVersion(t, "1.5.1")
	_, _, err = EnsureCheckoutDir(checkout)
	require.NoError(t, err)
	assert.False(t, marked(t, root))
}
