package keychain

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// The test keyring is in place before any test runs, so this package's first
// use keeps what is already in it. Installed on first use, it replaced the
// keyring and lost a secret stored before that use, which made a test pass
// or fail on which test reached the keychain first. The secret is stored
// through the library, which is how a store before this package's first use
// looks. It is the first test in this file, and tests run in source order,
// so it runs before any other test touches the package.
func TestAFirstUseKeepsWhatTheKeyringHolds(t *testing.T) {
	require.NoError(t, keyring.Set("svc", "user", "kept"))

	got, err := Get("svc", "user")
	require.NoError(t, err, "the first use of this package must not empty the keyring")
	assert.Equal(t, "kept", got)

	require.NoError(t, Set("svc", "other", "second"))
	got, err = keyring.Get("svc", "other")
	require.NoError(t, err)
	assert.Equal(t, "second", got, "this package and the keyring it stands in front of agree")
}

// A test binary's keyring is in memory: a secret set there is read back, and
// Reset empties it.
func TestATestBinaryKeepsSecretsInMemory(t *testing.T) {
	Reset()
	require.NoError(t, Set("kapi-test", "user", "s3cret"))
	got, err := Get("kapi-test", "user")
	require.NoError(t, err)
	assert.Equal(t, "s3cret", got)

	Reset()
	_, err = Get("kapi-test", "user")
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, Set("kapi-test", "user", "again"))
	require.NoError(t, Delete("kapi-test", "user"))
	_, err = Get("kapi-test", "user")
	require.ErrorIs(t, err, ErrNotFound)
}

// Without $KAPI_CONFIG_DIR a secret keeps the plain service name, so an
// ordinary install finds what it stored before this package knew of the
// variable, and nobody signs in again.
func TestAnOrdinaryInstallKeepsThePlainServiceName(t *testing.T) {
	t.Setenv(configDirEnv, "")
	Reset()

	require.NoError(t, keyring.Set("kapi", "stored-earlier", "token"))
	got, err := Get("kapi", "stored-earlier")
	require.NoError(t, err)
	assert.Equal(t, "token", got)

	require.NoError(t, Set("kapi", "stored-now", "token"))
	_, err = keyring.Get("kapi", "stored-now")
	require.NoError(t, err)

	require.NoError(t, Delete("kapi", "stored-earlier"))
	_, err = keyring.Get("kapi", "stored-earlier")
	require.ErrorIs(t, err, keyring.ErrNotFound)
}

// A configuration of its own reads none of the person's secrets, and storing
// or deleting one there leaves the person's in place.
func TestAConfigurationOfItsOwnKeepsItsOwnSecrets(t *testing.T) {
	t.Setenv(configDirEnv, "")
	Reset()
	require.NoError(t, Set("kapi", "server", "the person's"))

	first, second := t.TempDir(), t.TempDir()
	t.Setenv(configDirEnv, first)
	_, err := Get("kapi", "server")
	require.ErrorIs(t, err, ErrNotFound, "the person's secret is out of reach")
	require.NoError(t, Set("kapi", "server", "the first's"))

	t.Setenv(configDirEnv, second)
	_, err = Get("kapi", "server")
	require.ErrorIs(t, err, ErrNotFound, "two configurations share nothing")
	require.ErrorIs(t, Delete("kapi", "server"), ErrNotFound)

	t.Setenv(configDirEnv, first)
	got, err := Get("kapi", "server")
	require.NoError(t, err)
	assert.Equal(t, "the first's", got)
	require.NoError(t, Delete("kapi", "server"))

	t.Setenv(configDirEnv, "")
	got, err = Get("kapi", "server")
	require.NoError(t, err)
	assert.Equal(t, "the person's", got)
}

// Every way to write one directory names the same secrets, also when the
// directory is created after the first one is stored.
func TestOneDirectoryIsOneConfiguration(t *testing.T) {
	Reset()
	base := t.TempDir()
	dir := filepath.Join(base, "config")
	t.Setenv(configDirEnv, dir)
	require.NoError(t, Set("kapi", "server", "token"))
	before := serviceName("kapi")
	assert.LessOrEqual(t, len(before), len("kapi")+17)

	require.NoError(t, os.Mkdir(dir, 0o700))
	link := filepath.Join(base, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	t.Chdir(base)
	for _, spelling := range []string{dir, dir + string(filepath.Separator), link, "config"} {
		t.Setenv(configDirEnv, spelling)
		assert.Equal(t, before, serviceName("kapi"), spelling)
	}
}

// Reset in a binary `go test` did not build panics: the real keychain is
// never emptied.
func TestResetRefusesOutsideATestBinary(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("no subprocesses")
	}
	bin := filepath.Join(t.TempDir(), "reset")
	out, err := exec.Command("go", "build", "-trimpath", "-o", bin, "./testdata/reset").CombinedOutput()
	require.NoError(t, err, "%s", out)

	out, err = exec.Command(bin).CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "keychain: Reset is for test binaries only")
}

// KeepInMemory starts from an empty keyring and keeps what is stored after it.
func TestKeepInMemoryStartsEmptyAndKeepsSecrets(t *testing.T) {
	require.NoError(t, Set("svc", "user", "before"))
	KeepInMemory()
	_, err := Get("svc", "user")
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, Set("svc", "user", "after"))
	got, err := Get("svc", "user")
	require.NoError(t, err)
	assert.Equal(t, "after", got)
}

// A program that calls KeepInMemory forgets every secret when it ends, so only
// the recording bridge of Kapi Desktop, which no release contains, may call it.
// The walk reads every Go source of the repository, in every module, because
// the released programs (kapi, Kapi Desktop, kapi-bowrain, the Bowrain server)
// come from several of them.
func TestOnlyTheRecordingBridgeKeepsSecretsInMemory(t *testing.T) {
	root := filepath.Join("..", "..")
	var callers []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(root, p); strings.Contains(string(src), "KeepInMemory") {
			callers = append(callers, filepath.ToSlash(rel))
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"apps/kapi-desktop/cmd/wbridge/main.go",
		"core/keychain/keychain.go",
	}, callers)
}
