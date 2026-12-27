// Package devenvtest keeps a test binary independent of the kapi variables a
// developer exports to isolate an in-repo kapi (CLAUDE.md, "the in-repo
// isolation contract").
//
// Those variables select what a kapi process reads: whether it discovers a
// project, which plugins it loads, and where its workspace lives. A test that
// builds a project in a temporary directory and relies on discovery to find
// it, or one that hands plugin discovery its own roots, fails when the shell
// running `go test` has switched discovery off. A shared KAPI_DATA_DIR is
// worse: every test in the binary reads and writes one workspace, so one
// test's terms and memory leak into the next, and the directory outlives the
// run. A package whose tests depend on any of this calls Main from its
// TestMain, and a test that wants one of the variables sets it with t.Setenv.
//
// KAPI_CONFIG_DIR and the XDG directories stay as the shell set them. They
// point a developer's kapi at throwaway directories, and clearing them would
// send a test to the real ones.
package devenvtest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/project"
)

// Vars are the variables Clear unsets.
var Vars = []string{
	project.ProjectEnvVar,
	project.NoProjectEnvVar,
	"KAPI_PLUGINS_DIR",
	"KAPI_PLUGINS_DIR_ONLY",
	dataroot.EnvDir,
}

// Clear unsets Vars in this process.
func Clear() {
	for _, v := range Vars {
		_ = os.Unsetenv(v)
	}
}

// Main clears Vars, runs the package's tests, and then runs each of after
// before the process exits. Call it from TestMain:
//
//	func TestMain(m *testing.M) { devenvtest.Main(m, host.RemoveTestDataDir) }
//
// after is where a package removes what its tests left behind for the whole
// process, such as the data root a test binary gets (host.RemoveTestDataDir).
func Main(m *testing.M, after ...func()) {
	Clear()
	code := m.Run()
	for _, f := range after {
		f()
	}
	os.Exit(code)
}

// DataRoot gives the calling test a data root of its own, a fresh temporary
// directory named by KAPI_DATA_DIR for the length of the test, and returns it.
//
// A test binary resolves workspaces as a released binary does: one workspace
// per data root, shared by every project an App opens there. Without a root of
// its own, a test whose project has the same `name:` as another test's shares
// that project's context store. A test that needs an empty workspace calls
// DataRoot before it builds an App, or a fixture helper calls it for the test.
//
// While a root DataRoot made is in force, a later call (from the same test or
// a subtest) returns that root, so a helper can be called twice in one test.
// It uses t.Setenv, so the test cannot run in parallel.
func DataRoot(t testing.TB) string {
	t.Helper()
	if dir := os.Getenv(EnvDataDir); dir != "" {
		if _, ok := dataRoots.Load(dir); ok {
			return dir
		}
	}
	return AnotherDataRoot(t)
}

// AnotherDataRoot gives the calling test a fresh data root even when one is
// already in force, for a test that stands for a second machine: what it opens
// afterwards lands in a workspace of its own. An App that opened the first
// workspace resolves the new root on its next open unless it was pinned with
// SetWorkspaceRoot first.
func AnotherDataRoot(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(EnvDataDir, dir)
	dataRoots.Store(dir, true)
	t.Cleanup(func() { dataRoots.Delete(dir) })
	return dir
}

// PersonsWorkspace gives the calling test a throwaway home whose default data
// root contains a workspace a published kapi made, and returns that data root. A
// test binary has no version, so it is a development build there and stops
// (dataroot.CheckBuild).
func PersonsWorkspace(t testing.TB) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv(dataroot.EnvAllowDevBuild, "")
	root := dataroot.DefaultDir()
	t.Setenv(EnvDataDir, root)
	dir := filepath.Join(root, dataroot.WorkspacesDirName, "default")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.db"), []byte("a person's context"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// EnvDataDir names the data root variable DataRoot sets (dataroot.EnvDir).
const EnvDataDir = dataroot.EnvDir

// dataRoots holds the roots DataRoot made for the tests still running.
var dataRoots sync.Map
