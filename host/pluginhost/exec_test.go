//go:build !js

package pluginhost

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// makeSleepPlugin writes a tiny shell-script "plugin" that sleeps for the
// given number of seconds, plus a matching manifest, and returns a
// *Plugin pointing at it. The script is the worst-case Mode-A child: a
// long-running process that ignores its argv. We rely on the propagated
// context to kill it.
func makeSleepPlugin(t *testing.T, sleepSeconds int) *Plugin {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script plugin stub is not portable to Windows")
	}

	dir := t.TempDir()
	binName := "sleeper"
	binPath := filepath.Join(dir, binName)
	script := "#!/bin/sh\nsleep " + strconv.Itoa(sleepSeconds) + "\n"
	require.NoError(t, os.WriteFile(binPath, []byte(script), 0o755))

	m := &manifest.Manifest{
		ManifestVersion: manifest.CurrentVersion,
		Plugin:          "sleepy",
		Version:         "0.0.1",
		Binary:          binName,
		Capabilities: manifest.Capabilities{
			Commands: []manifest.Command{{Name: "wait"}},
		},
	}
	require.NoError(t, m.Validate())

	return &Plugin{
		Dir:        dir,
		BinaryPath: binPath,
		Manifest:   m,
		Source:     Source{Order: 1, Label: "test", Path: dir},
	}
}

// TestRunSubprocessContextCancellation verifies that cancelling the
// context passed into runSubprocess terminates the Mode-A child promptly
// (rather than blocking until the long sleep finishes) and that a context
// error is surfaced to the caller.
func TestRunSubprocessContextCancellation(t *testing.T) {
	p := makeSleepPlugin(t, 60) // would block for a minute if not killed

	ctx, cancel := context.WithCancel(context.Background())

	// Cancel shortly after start, simulating a SIGTERM to kapi.
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- runSubprocess(ctx, p, []string{"command", "wait"})
	}()

	select {
	case err := <-done:
		elapsed := time.Since(start)
		require.Error(t, err, "cancelled subprocess must return an error")
		require.ErrorIs(t, err, context.Canceled, "error must wrap the context cancellation")
		assert.Less(t, elapsed, 10*time.Second,
			"runSubprocess should return promptly after cancellation, not wait out the child's 60s sleep")
	case <-time.After(15 * time.Second):
		t.Fatal("runSubprocess did not return after context cancellation; child likely outlived parent context")
	}
}

// TestRunSubprocessSuccess verifies the happy path: a child that exits 0
// returns nil and the propagated context does not interfere.
func TestRunSubprocessSuccess(t *testing.T) {
	p := makeSleepPlugin(t, 0) // returns immediately

	err := runSubprocess(context.Background(), p, []string{"command", "wait"})
	require.NoError(t, err)
}

// TestRunSubprocessNilContext verifies runSubprocess tolerates a nil
// context (defaults to context.Background) rather than panicking.
func TestRunSubprocessNilContext(t *testing.T) {
	p := makeSleepPlugin(t, 0)

	//nolint:staticcheck // intentionally passing nil to exercise the guard
	err := runSubprocess(nil, p, []string{"command", "wait"})
	require.NoError(t, err)
}

// makeFailingPlugin writes a plugin that runs the given shell lines, and
// returns the route of its one command.
func makeFailingPlugin(t *testing.T, script string) *CommandRoute {
	t.Helper()
	p := makeSleepPlugin(t, 0)
	require.NoError(t, os.WriteFile(p.BinaryPath, []byte("#!/bin/sh\n"+script+"\n"), 0o755))
	return &CommandRoute{Plugin: p, Command: p.Manifest.Capabilities.Commands[0]}
}

// A plumbing caller shows none of the plugin's stderr, so the error of a
// failed run carries the reason the plugin gave there, on one line and with
// the plugin's exit code.
func TestPlumbingRunErrorCarriesThePluginsReason(t *testing.T) {
	tests := []struct {
		name   string
		script string
		want   string
	}{
		{
			name:   "the reason follows other output",
			script: `echo "reading the recipe" >&2; echo "Error: invalid recipe: unknown trigger" >&2; exit 3`,
			want:   `plugin "sleepy": invalid recipe: unknown trigger (exit status 3)`,
		},
		{
			name:   "a reason of several lines",
			script: `printf 'Error: invalid recipe:\n  one\n  two\n' >&2; exit 3`,
			want:   `plugin "sleepy": invalid recipe: one two (exit status 3)`,
		},
		{
			name:   "no error line",
			script: `echo first >&2; echo last >&2; exit 3`,
			want:   `plugin "sleepy": last (exit status 3)`,
		},
		{
			name:   "nothing on stderr",
			script: `exit 3`,
			want:   `plugin "sleepy": exit status 3`,
		},
		{
			name:   "more output than is kept",
			script: `i=0; while [ $i -lt 2000 ]; do echo "progress line $i" >&2; i=$((i+1)); done; echo "Error: out of room" >&2; exit 3`,
			want:   `plugin "sleepy": out of room (exit status 3)`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route := makeFailingPlugin(t, tt.script)
			_, captured := route.CaptureStdout(context.Background())
			streamed := route.StreamStdout(context.Background(), nil)
			for mode, err := range map[string]error{"capture": captured, "stream": streamed} {
				require.EqualError(t, err, tt.want, mode)
				var coded interface{ ExitCode() int }
				require.ErrorAs(t, err, &coded, mode)
				assert.Equal(t, 3, coded.ExitCode(), mode)
			}
		})
	}
}

// A command on the person's terminal says itself why it failed, so its error
// asks for no second message. A run that a signal ended, or one whose stderr
// the caller kept, still has to be reported.
func TestCommandErrorIsShownByThePluginItself(t *testing.T) {
	shown := func(err error) bool {
		var said interface{ Shown() bool }
		require.ErrorAs(t, err, &said)
		return said.Shown()
	}
	route := makeFailingPlugin(t, `echo "Error: no server" >&2; exit 3`)
	assert.True(t, shown(runSubprocess(context.Background(), route.Plugin, []string{"command", "wait"})))
	assert.True(t, shown(RunContributionSubprocess(context.Background(), route.Plugin, []string{"contribute", "init"}, t.TempDir())))
	_, err := route.CaptureStdout(context.Background())
	assert.False(t, shown(err))

	killed := makeFailingPlugin(t, `kill -9 $$`)
	assert.False(t, shown(runSubprocess(context.Background(), killed.Plugin, []string{"command", "wait"})))
}

// Stderr from a run that succeeds is no error.
func TestPlumbingRunIgnoresStderrOfASuccess(t *testing.T) {
	route := makeFailingPlugin(t, `echo "Error: only a warning" >&2; echo '{}'`)
	out, err := route.CaptureStdout(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "{}\n", string(out))
	require.NoError(t, route.StreamStdout(context.Background(), nil))
}
