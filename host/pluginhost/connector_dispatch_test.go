//go:build !js

package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue/connector"
)

// A source-connector route reaches a daemon that acts on a project, and push
// and pull write to a server. These tests dispatch routes to the fake daemon's
// SourceConnectorService, which records every call it receives, so each case
// shows whether the route ran, whether a daemon started, and which project the
// daemon was given.

// loggedConnectorCall is one call the fake daemon's connector recorded.
type loggedConnectorCall struct {
	RPC     string   `json:"rpc"`
	Root    string   `json:"root"`
	Paths   []string `json:"paths,omitempty"`
	Force   bool     `json:"force,omitempty"`
	DryRun  bool     `json:"dry_run,omitempty"`
	Locales []string `json:"locales,omitempty"`
	// ListsUnwritten is what a pull's caller said about printing the
	// translations the pull could not write.
	ListsUnwritten bool `json:"lists_unwritten,omitempty"`
	// Stream is the stream push or pull was asked to act on.
	Stream string `json:"stream,omitempty"`
	// Collections are the collections a pull was limited to.
	Collections []string `json:"collections,omitempty"`
	// ReplaceSettings is whether a push writes its settings over the
	// server's.
	ReplaceSettings bool `json:"replace_settings,omitempty"`
}

// connectorRoute is a Mode-C plugin with the generic source-connector
// dispatcher registered for it, served by a fake daemon that logs its calls
// and its starts.
type connectorRoute struct {
	plugin   *Plugin
	pool     *DaemonPool
	callLog  string
	spawnLog string
}

var connectorRouteSeq atomic.Int32

func newConnectorRoute(t *testing.T) *connectorRoute {
	t.Helper()
	bin := buildFakeDaemon(t)
	name := fmt.Sprintf("connector%d", connectorRouteSeq.Add(1))
	logs := t.TempDir()
	r := &connectorRoute{
		plugin: makePlugin(t, name, bin, &manifest.DaemonConfig{
			StartupTimeoutSeconds: 10,
			IdleTimeoutSeconds:    300,
		}),
		pool:     NewDaemonPool(DaemonPoolOptions{MaxDaemons: 2}),
		callLog:  filepath.Join(logs, "calls.jsonl"),
		spawnLog: filepath.Join(logs, "spawns"),
	}
	t.Cleanup(r.pool.Shutdown)
	t.Setenv("FAKE_DAEMON_CONNECTOR_LOG", r.callLog)
	t.Setenv("FAKE_DAEMON_SPAWN_LOG", r.spawnLog)
	RegisterSourceConnectorDispatcher(NewGenericSourceConnectorDispatcher(name), SourceConnectorOpsClaimed...)
	return r
}

func (r *connectorRoute) dispatch(t *testing.T, op string, args ...string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return DispatchViaDaemon(ctx, r.pool, r.plugin, op, args)
}

// lines returns the lines of path, or none when nothing created it.
func lines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	require.NoError(t, sc.Err())
	return out
}

func (r *connectorRoute) calls(t *testing.T) []loggedConnectorCall {
	t.Helper()
	var calls []loggedConnectorCall
	for _, line := range lines(t, r.callLog) {
		var c loggedConnectorCall
		require.NoError(t, json.Unmarshal([]byte(line), &c))
		calls = append(calls, c)
	}
	return calls
}

// writeConnectorProject writes a kapi.yaml recipe and its state directory at
// dir and returns dir.
func writeConnectorProject(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
	require.NoError(t, project.Save(filepath.Join(dir, project.RecipeFileName), &project.KapiProject{Version: "v1", Name: filepath.Base(dir)}))
	return dir
}

func TestSourceConnectorDispatch(t *testing.T) {
	// The shared fake daemon builds from this package's directory, so it is
	// built here, before any case changes the working directory.
	buildFakeDaemon(t)
	base := t.TempDir()
	proj := writeConnectorProject(t, filepath.Join(base, "proj"))
	other := writeConnectorProject(t, filepath.Join(base, "other"))
	missing := filepath.Join(base, "missing")
	redacted := writeConnectorProject(t, filepath.Join(base, "redacted"))
	require.NoError(t, os.WriteFile(filepath.Join(redacted, project.RecipeFileName),
		[]byte("version: v1\nname: redacted\ndefaults:\n  redaction: {enabled: true, rules: no-such-file.yaml}\n"), 0o644))

	for _, tc := range []struct {
		name string
		env  map[string]string
		cwd  string
		op   string
		args []string
		// want is the one call the daemon receives. When nil, the route runs
		// nothing and starts no daemon, and the dispatch returns pflag.ErrHelp
		// (help) or an error containing wantErr. With both, the call reaches
		// the daemon and the dispatch then fails with wantErr.
		want    *loggedConnectorCall
		help    bool
		wantErr string
	}{
		{
			name: "a push runs with its paths and flags",
			cwd:  other, op: "push", args: []string{"-p", proj, "--force", "docs/a.md"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj, Paths: []string{"docs/a.md"}, Force: true},
		},
		{
			name: "must fail: a push of a project with a redaction rule",
			cwd:  other, op: "push", args: []string{"-p", redacted}, wantErr: "nothing was sent",
		},
		{
			name: "must fail: a dry run of one file of it",
			cwd:  redacted, op: "push", args: []string{"--dry-run", "docs/a.md"}, wantErr: "defaults.redaction",
		},
		{
			name: "a pull into it runs",
			cwd:  other, op: "pull", args: []string{"-p", redacted},
			want: &loggedConnectorCall{RPC: "Pull", Root: redacted, ListsUnwritten: true},
		},
		{
			name: "a pull runs with its locales",
			cwd:  other, op: "pull", args: []string{"-p", proj, "--locale", "fr,de", "--dry-run"},
			want: &loggedConnectorCall{RPC: "Pull", Root: proj, Locales: []string{"fr", "de"}, DryRun: true, ListsUnwritten: true},
		},
		{
			name: "a push runs on the stream --stream names",
			cwd:  other, op: "push", args: []string{"-p", proj, "--stream", "feature-x"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj, Stream: "feature-x"},
		},
		{
			name: "a pull runs on the stream --stream names",
			cwd:  other, op: "pull", args: []string{"-p", proj, "--stream", "feature-x"},
			want: &loggedConnectorCall{RPC: "Pull", Root: proj, Stream: "feature-x", ListsUnwritten: true},
		},
		{
			name: "must fail: a push --stream a plugin ignored is reported",
			env:  map[string]string{"FAKE_DAEMON_OLD_CONNECTOR": "1"},
			cwd:  other, op: "push", args: []string{"-p", proj, "--stream", "feature-x"},
			want:    &loggedConnectorCall{RPC: "Push", Root: proj, Stream: "feature-x"},
			wantErr: "predates --stream",
		},
		{
			name: "must fail: a pull --stream a plugin ignored is reported",
			env:  map[string]string{"FAKE_DAEMON_OLD_CONNECTOR": "1"},
			cwd:  other, op: "pull", args: []string{"-p", proj, "--stream", "feature-x"},
			want:    &loggedConnectorCall{RPC: "Pull", Root: proj, Stream: "feature-x", ListsUnwritten: true},
			wantErr: "predates --stream",
		},
		{
			name: "a plugin that ignores the stream field serves a push that names none",
			env:  map[string]string{"FAKE_DAEMON_OLD_CONNECTOR": "1"},
			cwd:  other, op: "push", args: []string{"-p", proj},
			want: &loggedConnectorCall{RPC: "Push", Root: proj},
		},
		{
			name: "must fail: status takes no --stream",
			cwd:  proj, op: "status", args: []string{"--stream", "feature-x"}, wantErr: "--stream",
		},
		{
			name: "ls runs with its paths",
			cwd:  other, op: "ls", args: []string{"-p", proj, "docs"},
			want: &loggedConnectorCall{RPC: "ListFiles", Root: proj, Paths: []string{"docs"}},
		},
		{
			name: "with no -p the project is the one the working directory is in",
			cwd:  proj, op: "status",
			want: &loggedConnectorCall{RPC: "Status", Root: proj},
		},
		{
			name: "-- ends the flags",
			cwd:  other, op: "push", args: []string{"-p", proj, "--", "--odd.md"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj, Paths: []string{"--odd.md"}},
		},
		{
			name: "kapi's persistent flags are taken",
			cwd:  other, op: "push", args: []string{"-p", proj, "docs/a.md", "-v", "--yes", "-c", "kapi.config.yaml", "--color", "never"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj, Paths: []string{"docs/a.md"}},
		},
		{
			name: "must fail: a boolean flag kapi defines leaves the path after it a path",
			cwd:  other, op: "push", args: []string{"-p", proj, "--json", "docs/a.md"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj, Paths: []string{"docs/a.md"}},
		},
		{name: "must fail: push --help runs nothing", cwd: proj, op: "push", args: []string{"--help"}, help: true},
		{name: "must fail: push -h runs nothing", cwd: proj, op: "push", args: []string{"-h"}, help: true},
		{name: "must fail: pull --help runs nothing", cwd: proj, op: "pull", args: []string{"--help"}, help: true},
		{name: "must fail: pull -h runs nothing", cwd: proj, op: "pull", args: []string{"-h"}, help: true},
		{name: "must fail: status --help runs nothing", cwd: proj, op: "status", args: []string{"--help"}, help: true},
		{name: "must fail: ls --help runs nothing", cwd: proj, op: "ls", args: []string{"docs", "--help"}, help: true},
		{
			name: "must fail: an unknown flag on push runs nothing",
			cwd:  proj, op: "push", args: []string{"--concepts", "docs/a.md"}, wantErr: "--concepts",
		},
		{
			name: "must fail: an unknown flag on pull runs nothing",
			cwd:  proj, op: "pull", args: []string{"--no-brand"}, wantErr: "--no-brand",
		},
		{
			name: "must fail: an unknown shorthand flag on push runs nothing",
			cwd:  proj, op: "push", args: []string{"-x"}, wantErr: "-x",
		},
		{
			name: "must fail: an unknown flag on ls runs nothing",
			cwd:  proj, op: "ls", args: []string{"--bogus"}, wantErr: "--bogus",
		},
		{
			name: "must fail: pull given a path runs nothing",
			cwd:  proj, op: "pull", args: []string{"fr"}, wantErr: "takes no paths",
		},
		{
			name: "must fail: KAPI_NO_PROJECT without -p binds no project for push, inside a project directory",
			env:  map[string]string{"KAPI_NO_PROJECT": "1"}, cwd: proj, op: "push", wantErr: "KAPI_NO_PROJECT",
		},
		{
			name: "must fail: KAPI_NO_PROJECT without -p binds no project for pull, inside a project directory",
			env:  map[string]string{"KAPI_NO_PROJECT": "1"}, cwd: proj, op: "pull", wantErr: "KAPI_NO_PROJECT",
		},
		{
			name: "must fail: KAPI_NO_PROJECT without -p binds no project for status, inside a project directory",
			env:  map[string]string{"KAPI_NO_PROJECT": "1"}, cwd: proj, op: "status", wantErr: "KAPI_NO_PROJECT",
		},
		{
			name: "KAPI_NO_PROJECT leaves an explicit -p in force",
			env:  map[string]string{"KAPI_NO_PROJECT": "1"}, cwd: other, op: "push", args: []string{"-p", proj},
			want: &loggedConnectorCall{RPC: "Push", Root: proj},
		},
		{
			name: "must fail: KAPI_PROJECT names the project when no -p is given",
			env:  map[string]string{"KAPI_PROJECT": proj}, cwd: other, op: "push",
			want: &loggedConnectorCall{RPC: "Push", Root: proj},
		},
		{
			name: "must fail: a relative -p names the project from kapi's working directory",
			cwd:  base, op: "push", args: []string{"-p", "proj"},
			want: &loggedConnectorCall{RPC: "Push", Root: proj},
		},
		{
			name: "must fail: a -p naming no project runs nothing",
			cwd:  proj, op: "push", args: []string{"-p", missing}, wantErr: missing,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			t.Chdir(tc.cwd)
			r := newConnectorRoute(t)

			err := r.dispatch(t, tc.op, tc.args...)
			calls := r.calls(t)

			if tc.want != nil {
				if tc.wantErr != "" {
					require.Error(t, err)
					assert.Contains(t, err.Error(), tc.wantErr)
				} else {
					require.NoError(t, err)
				}
				require.Len(t, calls, 1, "the daemon receives one call")
				got := calls[0]
				require.True(t, filepath.IsAbs(got.Root), "the daemon receives an absolute project root, not %q", got.Root)
				wantInfo, err := os.Stat(tc.want.Root)
				require.NoError(t, err)
				gotInfo, err := os.Stat(got.Root)
				require.NoError(t, err)
				assert.True(t, os.SameFile(wantInfo, gotInfo), "the daemon receives the project %s, not %s", tc.want.Root, got.Root)
				got.Root = tc.want.Root
				assert.Equal(t, *tc.want, got)
				return
			}

			assert.Empty(t, calls, "the route reached the daemon")
			assert.Empty(t, lines(t, r.spawnLog), "a daemon started")
			if tc.help {
				assert.ErrorIs(t, err, pflag.ErrHelp)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// stdoutOf runs fn and returns what it wrote to standard output, where the
// routes print.
func stdoutOf(t *testing.T, fn func()) string {
	t.Helper()
	read, write, err := os.Pipe()
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = write
	defer func() { os.Stdout = stdout }()
	out := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(read)
		out <- string(data)
	}()
	fn()
	require.NoError(t, write.Close())
	return <-out
}

// TestPullRouteReportsTheHeldTranslations pins what `kapi pull` does with the
// translations the pull gate held back. It lists each one after the summary
// and exits 0, --fail-on-unwritten included. With --json it prints one object
// whose held list names each one with its rule.
func TestPullRouteReportsTheHeldTranslations(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	const held = `[{"file": "msgs/nb.json", "block": "saved", "language": "nb", "reason": "Placeholder {path} is missing", "rule": "placeholders"}]`
	const listed = "1 translation was not written: each is unsound against its source, so its block keeps the text already in the file (its source, in a file no pull wrote before):\n" +
		"  msgs/nb.json (nb), block saved: placeholders: Placeholder {path} is missing\n"

	for _, tc := range []struct {
		name string
		args []string
		json bool
	}{
		{name: "a held translation is listed and the pull succeeds"},
		{name: "--fail-on-unwritten does not fail on a held translation", args: []string{"--fail-on-unwritten"}},
		{name: "--json names it under held", args: []string{"--json", "--fail-on-unwritten"}, json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			t.Setenv("FAKE_DAEMON_UNWRITTEN", "")
			t.Setenv("FAKE_DAEMON_HELD", held)
			r := newConnectorRoute(t)

			var err error
			out := stdoutOf(t, func() {
				err = r.dispatch(t, "pull", append([]string{"-p", proj}, tc.args...)...)
			})
			require.NoError(t, err)
			if !tc.json {
				assert.Contains(t, out, listed)
				return
			}
			var got struct {
				Unwritten []connector.UnwrittenEdition `json:"unwritten"`
				Held      []connector.UnwrittenEdition `json:"held"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), out)
			assert.Empty(t, got.Unwritten)
			assert.Equal(t, []connector.UnwrittenEdition{{File: "msgs/nb.json", Block: "saved", Language: "nb",
				Reason: "Placeholder {path} is missing", Rule: "placeholders"}}, got.Held)
		})
	}
}

// TestPullRouteReportsWhatItFilledIn pins what `kapi pull` says about the
// translations it wrote into files that lacked them: how many, each one with
// --all, and always each one with --json.
func TestPullRouteReportsWhatItFilledIn(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	const counted = "Filled in 2 translations your files were missing\n"
	t.Setenv("KAPI_NO_PROJECT", "")
	t.Setenv("KAPI_PROJECT", "")
	t.Setenv("FAKE_DAEMON_UNWRITTEN", "")
	t.Setenv("FAKE_DAEMON_HELD", "")
	t.Setenv("FAKE_DAEMON_FILLED", `[{"file": "nb.json", "block": "open", "language": "nb"}, {"file": "nb.json", "block": "save", "language": "nb"}]`)
	pull := func(args ...string) string {
		r := newConnectorRoute(t)
		return stdoutOf(t, func() {
			require.NoError(t, r.dispatch(t, "pull", append([]string{"-p", proj}, args...)...))
		})
	}
	out := pull()
	assert.Contains(t, out, counted)
	assert.NotContains(t, out, "block open")
	assert.Contains(t, pull("--all"), counted+"  nb.json (nb), block open\n  nb.json (nb), block save\n")

	var got struct {
		Filled []map[string]string `json:"filled"`
	}
	out = pull("--json")
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	assert.Equal(t, []map[string]string{
		{"file": "nb.json", "block": "open", "language": "nb"},
		{"file": "nb.json", "block": "save", "language": "nb"},
	}, got.Filled)
}

// TestPullRouteReportsTheLevel pins what `kapi pull` does with a pull that
// fell back: it forwards --last-known, says which translations it wrote, and
// fails only when it wrote none and --fail-on-unwritten asks for the failure.
func TestPullRouteReportsTheLevel(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	const cache = "/cache/last-known.json.gz"

	for _, tc := range []struct {
		name    string
		level   string
		args    []string
		json    bool
		want    string
		wantErr string
	}{
		{name: "a last known pull says so", level: connector.LevelLastKnown, args: []string{"--fail-on-unwritten"},
			want: "Wrote the last known translations: the server could not be reached; last known at " + cache},
		{name: "a source pull says so and succeeds", level: connector.LevelSource,
			want: "Wrote no translations; every file stays as it is"},
		{name: "a source pull fails with --fail-on-unwritten", level: connector.LevelSource, args: []string{"--fail-on-unwritten"},
			wantErr: "no translations were written"},
		{name: "--json names the level", level: connector.LevelLastKnown, args: []string{"--json"}, json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			t.Setenv("FAKE_DAEMON_UNWRITTEN", "")
			t.Setenv("FAKE_DAEMON_HELD", "")
			t.Setenv("FAKE_DAEMON_LEVEL", tc.level)
			r := newConnectorRoute(t)

			var err error
			out := stdoutOf(t, func() {
				err = r.dispatch(t, "pull", append([]string{"-p", proj, "--last-known", cache}, tc.args...)...)
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			if !tc.json {
				assert.Contains(t, out, tc.want)
				return
			}
			var got struct {
				Level       string `json:"level"`
				LevelReason string `json:"level_reason"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), out)
			assert.Equal(t, connector.LevelLastKnown, got.Level)
			assert.Contains(t, got.LevelReason, cache)
		})
	}
}

// TestPullRoutePullsAtATag pins `kapi pull --at`: the route passes the tag to
// the daemon and reports the pinned level, in text and in --json. A daemon too
// old to know the field pulls the live translations, and the route says so as
// an error rather than reporting them as the tag's.
func TestPullRoutePullsAtATag(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	for _, tc := range []struct {
		name      string
		ignoresAt bool
		json      bool
		want      string
		wantErr   string
	}{
		{name: "the text names the tag", want: "Wrote the pinned translations: the translations of release tag v1.0"},
		{name: "--json names the level", json: true},
		{name: "an old daemon is refused", ignoresAt: true, wantErr: "the plugin serving it predates --at"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			t.Setenv("FAKE_DAEMON_UNWRITTEN", "")
			t.Setenv("FAKE_DAEMON_HELD", "")
			t.Setenv("FAKE_DAEMON_LEVEL", "")
			ignores := ""
			if tc.ignoresAt {
				ignores = "1"
			}
			t.Setenv("FAKE_DAEMON_IGNORES_AT", ignores)
			r := newConnectorRoute(t)

			args := []string{"-p", proj, "--at", "v1.0"}
			if tc.json {
				args = append(args, "--json")
			}
			var err error
			out := stdoutOf(t, func() { err = r.dispatch(t, "pull", args...) })
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			if !tc.json {
				assert.Contains(t, out, tc.want)
				return
			}
			var got struct {
				Level       string `json:"level"`
				LevelReason string `json:"level_reason"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), out)
			assert.Equal(t, connector.LevelPinned, got.Level)
			assert.Contains(t, got.LevelReason, "v1.0")
		})
	}
}

// TestPullRouteListsTheUnwrittenTranslations pins what `kapi pull` does with
// the translations the daemon could not write. It tells the daemon it prints
// them, lists each one after the summary, and exits 0. --fail-on-unwritten
// makes the listed pull an error, and changes nothing for a pull that wrote
// everything.
func TestPullRouteListsTheUnwrittenTranslations(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	const unwritten = `[{"file": "site/nb.json", "block": "title", "language": "nb", "reason": "unsupported: the block is not content"}]`
	const listed = "1 translation was not written. Every other translation was written, and the next pull tries these again:\n" +
		"  site/nb.json (nb), block title: unsupported: the block is not content\n"

	for _, tc := range []struct {
		name      string
		unwritten string
		args      []string
		wantErr   string
		wantList  bool
	}{
		{name: "a pull that could not write one lists it and succeeds", unwritten: unwritten, wantList: true},
		{name: "--fail-on-unwritten lists it and fails", unwritten: unwritten, args: []string{"--fail-on-unwritten"},
			wantErr: "1 translation was not written, and --fail-on-unwritten is set", wantList: true},
		{name: "--fail-on-unwritten leaves a pull that wrote everything alone", args: []string{"--fail-on-unwritten"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			t.Setenv("FAKE_DAEMON_UNWRITTEN", tc.unwritten)
			r := newConnectorRoute(t)

			var err error
			out := stdoutOf(t, func() {
				err = r.dispatch(t, "pull", append([]string{"-p", proj}, tc.args...)...)
			})
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			assert.Contains(t, out, "pulled 0 blocks across 0 locales; wrote 0 files\n")
			if tc.wantList {
				assert.Contains(t, out, listed)
			} else {
				assert.NotContains(t, out, "not written")
			}
			calls := r.calls(t)
			require.Len(t, calls, 1)
			assert.True(t, calls[0].ListsUnwritten, "kapi tells the daemon that it prints the list")
		})
	}
}

// TestPushRoutePrintsJSON pins `kapi push --json`: the route prints the
// daemon's JSON report and no text. A daemon older than that report answers
// with its counts, and the route prints those as JSON.
func TestPushRoutePrintsJSON(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	for _, tc := range []struct{ name, report, want string }{
		{"the report", `{"blocks_pushed":1,"items_retired":1,"retired_items":["gone.json"]}`,
			`{"blocks_pushed":1,"items_retired":1,"retired_items":["gone.json"]}`},
		{"a daemon without one", "",
			`{"blocks_pushed":0,"blocks_uploaded":0,"word_count":0,"files_scanned":0,"ingest":"","push_id":"","stream":"main"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", "")
			t.Setenv("FAKE_DAEMON_PUSH_JSON", tc.report)
			r := newConnectorRoute(t)
			var err error
			out := stdoutOf(t, func() { err = r.dispatch(t, "push", "-p", proj, "--json") })
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, out)
		})
	}
}

// A push the server took and did not apply fails with its sentence alone.
// Under --json the report that names it is printed too.
func TestPushRouteReportsAPushTheServerDidNotApply(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	t.Setenv("KAPI_NO_PROJECT", "")
	t.Setenv("KAPI_PROJECT", "")
	const why = "push p1 was not applied: the settings in kapi.yaml were changed on the server. Nothing of it was stored"
	const report = `{"ingest":"failed","push_id":"p1","reason":"the settings in kapi.yaml were changed on the server"}`
	t.Setenv("FAKE_DAEMON_PUSH_REFUSED", why)
	t.Setenv("FAKE_DAEMON_PUSH_JSON", report)
	r := newConnectorRoute(t)

	var err error
	out := stdoutOf(t, func() { err = r.dispatch(t, "push", "-p", proj, "--json") })
	require.EqualError(t, err, why)
	assert.JSONEq(t, report, out)

	out = stdoutOf(t, func() { err = r.dispatch(t, "push", "-p", proj) })
	require.EqualError(t, err, why)
	assert.Empty(t, out)
}

// TestPullRouteLimitsThePullToCollections pins `kapi pull --collection`: the
// route passes each named collection to the daemon, and --json lists the
// items the pull skipped. A daemon that does not name the feature is refused
// before it pulls, because it would pull every collection.
func TestPullRouteLimitsThePullToCollections(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	t.Setenv("KAPI_NO_PROJECT", "")
	t.Setenv("KAPI_PROJECT", "")
	t.Setenv("FAKE_DAEMON_UNWRITTEN", "")
	t.Setenv("FAKE_DAEMON_HELD", "")
	t.Setenv("FAKE_DAEMON_LEVEL", "")

	t.Run("the collections reach the daemon and --json lists the skips", func(t *testing.T) {
		t.Setenv("FAKE_DAEMON_SKIPPED", `[{"item":"app/i18n/home.json","language":"fr","collection":"app","reason":"pattern_matched_no_file"}]`)
		r := newConnectorRoute(t)
		var err error
		out := stdoutOf(t, func() {
			err = r.dispatch(t, "pull", "-p", proj, "--collection", "docs", "--collection", "site", "--json")
		})
		require.NoError(t, err)
		var got struct {
			Skipped []connector.SkippedItem `json:"skipped"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &got), out)
		assert.Equal(t, []connector.SkippedItem{
			{Item: "app/i18n/home.json", Language: "fr", Collection: "app", Reason: connector.SkipNoMatch},
		}, got.Skipped)
		calls := r.calls(t)
		require.NotEmpty(t, calls)
		assert.Equal(t, []string{"docs", "site"}, calls[len(calls)-1].Collections)
	})

	t.Run("a push that replaces the settings asks the daemon to", func(t *testing.T) {
		r := newConnectorRoute(t)
		stdoutOf(t, func() { require.NoError(t, r.dispatch(t, "push", "-p", proj, "--replace-settings")) })
		calls := r.calls(t)
		require.NotEmpty(t, calls)
		assert.True(t, calls[len(calls)-1].ReplaceSettings)
	})

	t.Run("an old daemon is refused before it pushes the content alone", func(t *testing.T) {
		t.Setenv("FAKE_DAEMON_FEATURES", "push.preview.origin")
		r := newConnectorRoute(t)
		require.ErrorContains(t, r.dispatch(t, "push", "-p", proj, "--replace-settings"), "the plugin serving it predates --replace-settings")
		require.ErrorIs(t, r.dispatch(t, "push", "-p", proj, "--replace-settings", "--preview", "--stream", "try"), ErrPreviewCarriesNoSettings)
		for _, c := range r.calls(t) {
			assert.NotEqual(t, "Push", c.RPC, "the daemon was asked to push")
		}
	})

	t.Run("an old daemon is refused before it pulls", func(t *testing.T) {
		t.Setenv("FAKE_DAEMON_FEATURES", "push.preview")
		r := newConnectorRoute(t)
		err := r.dispatch(t, "pull", "-p", proj, "--collection", "docs")
		require.ErrorContains(t, err, "the plugin serving it predates --collection")
		for _, c := range r.calls(t) {
			assert.NotEqual(t, "Pull", c.RPC, "the daemon was asked to pull")
		}
	})
}
