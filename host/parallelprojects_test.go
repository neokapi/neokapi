package host

import (
	"context"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/core/devenvtest"
)

var (
	parallelRoots sync.Map     // the data roots of the tests that called parallelProjects
	projectCount  atomic.Int64 // the projects made in them
)

// parallelProjects is for a test whose subtests each make a project and call
// t.Parallel. The environment belongs to the process, so it is set here for all
// of them. The fixtures then leave it and the working directory as they are, and
// give each project a name of its own, because projects of one name share their
// context.
//
// It is not for a test that sets the environment or the working directory later,
// that moves to a second machine (devenvtest.AnotherDataRoot), or that observes the
// whole process: the log (captureLog), the standard output, or each prompt
// (providerSaw). editedLoop.prompts leaves out the prompts of other projects.
func parallelProjects(t *testing.T) {
	t.Helper()
	parallelRoots.Store(devenvtest.AnotherDataRoot(t), true)
	isolateLoop(t)
}

// inParallelProjects reports whether parallelProjects set the environment.
func inParallelProjects() bool {
	_, ok := parallelRoots.Load(os.Getenv(devenvtest.EnvDataDir))
	return ok
}

// projectName is name, with a number of its own beside other projects.
func projectName(name string) string {
	if !inParallelProjects() {
		return name
	}
	return name + strconv.FormatInt(projectCount.Add(1), 10)
}

type projectKey struct{}

// projectContext marks ctx as that of a command in the project at dir.
func projectContext(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, projectKey{}, dir)
}

// ofAnotherProject reports whether ctx is that of a command in a project that is
// not at dir. An observer of the whole process, such as a recorder of prompts,
// leaves those out.
func ofAnotherProject(ctx context.Context, dir string) bool {
	of, ok := ctx.Value(projectKey{}).(string)
	return ok && of != dir
}

// isolateLoop keeps a run of a project off the configuration, the caches and the
// plugins of the person, and off the project around the working directory.
func isolateLoop(t *testing.T) {
	t.Helper()
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")
}
