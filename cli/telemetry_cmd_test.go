package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/telemetry"
)

// telemetryTestTree builds a miniature kapi command tree: two built-in commands
// (stats, memory>import), commands of two plugins, and the commands that are
// not reported (help, completion, telemetry).
func telemetryTestTree() (root *cobra.Command, lookup map[string]*cobra.Command) {
	root = &cobra.Command{Use: "kapi"}
	stats := &cobra.Command{Use: "stats"}
	mem := &cobra.Command{Use: "memory"}
	memoryImport := &cobra.Command{Use: "import"}
	mem.AddCommand(memoryImport)
	help := &cobra.Command{Use: "help"}
	completion := &cobra.Command{Use: "completion"}
	telemetryCmd := &cobra.Command{Use: "telemetry"}
	telemetryOff := &cobra.Command{Use: "off"}
	telemetryCmd.AddCommand(telemetryOff)

	// cli/pluginattach attaches a plugin's commands at the top and in a group.
	ours := map[string]string{"plugin": "bowrain"}
	push := &cobra.Command{Use: "push", Annotations: ours}
	group := &cobra.Command{Use: "bowrain", Annotations: ours}
	groupPush := &cobra.Command{Use: "push", Annotations: ours}
	auth := &cobra.Command{Use: "auth", Annotations: ours}
	login := &cobra.Command{Use: "login", Annotations: ours}
	auth.AddCommand(login)
	group.AddCommand(groupPush, auth)
	other := &cobra.Command{Use: "acme-sync", Annotations: map[string]string{"plugin": "acme"}}
	otherSub := &cobra.Command{Use: "remote"}
	other.AddCommand(otherSub)
	root.AddCommand(stats, mem, help, completion, telemetryCmd, push, group, other)

	return root, map[string]*cobra.Command{
		"stats":              stats,
		"memory.import":      memoryImport,
		"push":               push,
		"bowrain.push":       groupPush,
		"bowrain.auth.login": login,
		"bowrain":            group,
		"acme-sync.remote":   otherSub,
		"help":               help,
		"completion":         completion,
		"telemetry.off":      telemetryOff,
	}
}

func TestTelemetryCommandLabel(t *testing.T) {
	root, lookup := telemetryTestTree()

	tests := []struct {
		name     string
		executed string // key into lookup; "" means root itself
		err      error
		want     string
	}{
		{name: "built-in command", executed: "stats", want: "stats"},
		{name: "built-in subcommand has a dotted path", executed: "memory.import", want: "memory.import"},
		{name: "command of our plugin", executed: "push", want: "bowrain.push"},
		{name: "the same command in the plugin's group", executed: "bowrain.push", want: "bowrain.push"},
		{name: "subcommand of our plugin", executed: "bowrain.auth.login", want: "bowrain.auth.login"},
		{name: "the plugin's group itself", executed: "bowrain", want: "plugin"},
		{name: "command of another plugin", executed: "acme-sync.remote", want: "plugin"},
		{name: "help is not reported", executed: "help", want: ""},
		{name: "completion is not reported", executed: "completion", want: ""},
		{name: "the telemetry group is not reported", executed: "telemetry.off", want: ""},
		{name: "kapi alone", executed: "", want: "root"},
		{name: "a command that kapi does not have", executed: "",
			err:  errors.New(`unknown command "frobnicate" for "kapi"`),
			want: "other"},
		{name: "another error of kapi alone", executed: "",
			err:  errors.New("boom"),
			want: "root"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executed := root
			if tt.executed != "" {
				executed = lookup[tt.executed]
				require.NotNil(t, executed)
			}
			assert.Equal(t, tt.want, telemetryCommandLabel(root, executed, tt.err))
		})
	}
	kcat := &cobra.Command{Use: "kcat"}
	assert.Equal(t, "kcat", telemetryCommandLabel(kcat, kcat, nil))
	assert.Empty(t, telemetryCommandLabel(nil, nil, nil))
}

func TestTelemetryCommandLabelHelpFlag(t *testing.T) {
	root, lookup := telemetryTestTree()
	for _, c := range []*cobra.Command{root, lookup["stats"]} {
		c.InitDefaultHelpFlag()
		require.NoError(t, c.Flags().Set("help", "true"))
		assert.Empty(t, telemetryCommandLabel(root, c, nil), "%s --help", c.Name())
	}
}

func TestTelemetryExitClass(t *testing.T) {
	tests := []struct {
		code int
		want string
	}{
		{ExitOK, "ok"},
		{ExitUsage, "usage"},
		{ExitError, "error"},
		{ExitGate, "error"},
		{ExitSignal, "error"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, telemetryExitClass(tt.code), "code %d", tt.code)
	}
}

// usageEvent is one event as the endpoint gets it.
type usageEvent struct {
	Event      string         `json:"event"`
	Properties map[string]any `json:"properties"`
}

// telemetryTestServer records the events it receives, and the raw text.
func telemetryTestServer(t *testing.T) (*httptest.Server, func() ([]usageEvent, string)) {
	t.Helper()
	var mu sync.Mutex
	var events []usageEvent
	var raw bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Batch []usageEvent `json:"batch"`
		}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		defer mu.Unlock()
		events = append(events, payload.Batch...)
		raw.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() ([]usageEvent, string) {
		mu.Lock()
		defer mu.Unlock()
		return append([]usageEvent(nil), events...), raw.String()
	}
}

// setupReporterEnv isolates the configuration and clears the environment, for
// a build with a key and a person who has not answered.
func setupReporterEnv(t *testing.T, endpoint string) {
	t.Helper()
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, name := range []string{telemetry.EnvOptOut, telemetry.EnvDoNotTrack, telemetry.EnvCI, "KAPI_TELEMETRY_ENABLED", "KAPI_TELEMETRY_CONSENT"} {
		t.Setenv(name, "")
	}
	telemetry.Configure("phc_test", endpoint)
	t.Cleanup(func() { telemetry.Configure("", "") })
}

func answerYes(t *testing.T) {
	t.Helper()
	require.NoError(t, telemetry.SetConsent(nil, true))
}

func TestTelemetryReporterWritesNothingWithoutAYes(t *testing.T) {
	for name, set := range map[string]func(t *testing.T){
		"not asked": func(*testing.T) {},
		"a no":      func(t *testing.T) { require.NoError(t, telemetry.SetConsent(nil, false)) },
		"a yes with KAPI_TELEMETRY=0": func(t *testing.T) {
			answerYes(t)
			t.Setenv(telemetry.EnvOptOut, "0")
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, received := telemetryTestServer(t)
			setupReporterEnv(t, srv.URL)
			set(t)
			root, lookup := telemetryTestTree()
			NewTelemetryReporter(&App{})(CommandReport{Root: root, Executed: lookup["stats"], ExitCode: ExitOK})
			assert.NoDirExists(t, telemetry.SpoolDir())
			<-StartTelemetryFlush(&App{}, lookup["stats"])
			events, _ := received()
			assert.Empty(t, events)
			assert.Empty(t, telemetryConfig(nil).GetString(telemetry.KeyMachineID))
		})
	}
}

// After a yes, an event has names from our lists. Whatever a person typed stays
// on the machine: the flow of their project, a path, an option's value, and the
// name of a format that is not ours.
func TestTelemetryReporterSendsOnlyOurNames(t *testing.T) {
	srv, received := telemetryTestServer(t)
	setupReporterEnv(t, srv.URL)
	answerYes(t)

	app := newAppForTest(t)
	reporter := NewTelemetryReporter(app)
	root := &cobra.Command{Use: "kapi"}
	AddPersistentFlags(app, root)
	root.AddCommand(KapiCommandSet(app)...)
	run, args, err := root.Find([]string{"run", "acme-merger-pass", "acme/contract.docx", "--target-lang", "nb-x-acme", "--quiet"})
	require.NoError(t, err)
	require.NoError(t, run.ParseFlags(args))
	_, err = app.FormatReg.NewReader("openxml")
	require.NoError(t, err)
	w, err := app.FormatReg.NewWriter("html")
	require.NoError(t, err)
	require.NoError(t, w.SetOutputWriter(io.Discard))

	reporter(CommandReport{Root: root, Executed: run, ExitCode: ExitError, Err: errors.New("acme"), Duration: 2 * time.Second})
	events, _ := received()
	assert.Empty(t, events, "the end of a command sends nothing")
	<-telemetry.StartFlush(telemetryConfig(app))

	events, raw := received()
	require.Len(t, events, 1)
	assert.NotContains(t, raw, "acme")
	assert.Equal(t, "cli_command_run", events[0].Event)
	got := events[0].Properties
	assert.Equal(t, "run", got["command"])
	assert.ElementsMatch(t, []any{"quiet", "target-lang"}, got["options"])
	assert.Equal(t, []any{"openxml"}, got["formats_read"])
	assert.Equal(t, []any{"html"}, got["formats_written"])
	assert.Equal(t, "<10s", got["duration_bucket"])
	assert.Equal(t, "error", got["exit_class"])
	assert.Equal(t, "cli", got["surface"])
}

// A plugin reads its own options, and one of ours may have the name of
// something else there, so kapi reports no option of a plugin's command.
func TestTelemetryOptionsAreOfBuiltInCommands(t *testing.T) {
	_, lookup := telemetryTestTree()
	for _, name := range []string{"stats", "push"} {
		lookup[name].Flags().Bool("json", false, "")
		require.NoError(t, lookup[name].Flags().Set("json", "true"))
	}
	assert.Equal(t, []string{"json"}, telemetryOptions(lookup["stats"]))
	assert.Empty(t, telemetryOptions(lookup["push"]))
	assert.Empty(t, telemetryOptions(nil))
}

// `kapi telemetry off` deletes the events that wait in the folder, so it does
// not send them on its way in. Any other command does.
func TestTurningTelemetryOffSendsNothing(t *testing.T) {
	srv, received := telemetryTestServer(t)
	setupReporterEnv(t, srv.URL)
	answerYes(t)
	root, lookup := telemetryTestTree()
	NewTelemetryReporter(&App{})(CommandReport{Root: root, Executed: lookup["stats"], ExitCode: ExitOK})
	require.DirExists(t, telemetry.SpoolDir())

	telemetryCmd := NewTelemetryCmd(&App{})
	off, _, err := telemetryCmd.Find([]string{"off"})
	require.NoError(t, err)
	<-StartTelemetryFlush(&App{}, off)
	events, _ := received()
	assert.Empty(t, events, "turning telemetry off sent the waiting events")

	<-StartTelemetryFlush(&App{}, lookup["stats"])
	events, _ = received()
	assert.Len(t, events, 1)
}

// With KAPI_TELEMETRY=1, a yes sends events and `kapi telemetry status` prints
// the stored answer.
func TestTelemetryVariableSetToOneSendsAfterAYes(t *testing.T) {
	srv, received := telemetryTestServer(t)
	setupReporterEnv(t, srv.URL)
	t.Setenv(telemetry.EnvOptOut, "1")
	root, lookup := telemetryTestTree()
	run := func() []usageEvent {
		NewTelemetryReporter(&App{})(CommandReport{Root: root, Executed: lookup["stats"], ExitCode: ExitOK})
		<-StartTelemetryFlush(&App{}, lookup["stats"])
		events, _ := received()
		return events
	}
	status := func() string {
		var out bytes.Buffer
		cmd := NewTelemetryCmd(&App{})
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"status"})
		require.NoError(t, cmd.Execute())
		return out.String()
	}

	assert.Empty(t, run(), "the variable is no yes")
	assert.Contains(t, status(), "Your answer: not asked\n")
	t.Setenv("KAPI_TELEMETRY_CONSENT", "yes")
	assert.Empty(t, run(), "a yes in a variable is no answer")
	assert.Contains(t, status(), "Telemetry: off ("+telemetry.ReasonNotAsked+")\nYour answer: not asked\n")
	answerYes(t)
	assert.Contains(t, status(), "Telemetry: on ("+telemetry.ReasonEnabled+")\nYour answer: yes\n")
	assert.Len(t, run(), 1)
	require.NoError(t, telemetry.SetConsent(nil, false))
	assert.Contains(t, status(), "Telemetry: off ("+telemetry.ReasonConfigOff+")\nYour answer: no\n")
	assert.Len(t, run(), 1, "nothing more after a no")
	t.Setenv(telemetry.EnvOptOut, "0")
	answerYes(t)
	assert.Contains(t, status(), "Telemetry: off ("+telemetry.ReasonEnvOptOut+")\nYour answer: yes\n")
}

func TestTelemetryReporterSkipsExcludedCommands(t *testing.T) {
	setupReporterEnv(t, "http://127.0.0.1:1")
	answerYes(t)
	root, lookup := telemetryTestTree()
	reporter := NewTelemetryReporter(&App{})
	for _, name := range []string{"help", "completion", "telemetry.off"} {
		reporter(CommandReport{Root: root, Executed: lookup[name], ExitCode: ExitOK})
	}
	assert.NoDirExists(t, telemetry.SpoolDir())
}

func TestTelemetryOnOffStatusCommands(t *testing.T) {
	setupReporterEnv(t, "")
	run := func(args ...string) string {
		var out bytes.Buffer
		cmd := NewTelemetryCmd(&App{})
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		require.NoError(t, cmd.Execute())
		return out.String()
	}
	consent := func() telemetry.Consent { return telemetry.ConsentOf(telemetryConfig(nil)) }

	status := run("status")
	assert.Contains(t, status, "Telemetry: off ("+telemetry.ReasonNotAsked+")\n")
	assert.Contains(t, status, "Your answer: not asked\n")
	assert.Contains(t, status, "Events go to: "+telemetry.Endpoint())
	assert.Equal(t, telemetry.NotAsked, consent(), "status asks nothing and stores nothing")

	assert.Contains(t, run("off"), "Telemetry: off ("+telemetry.ReasonConfigOff+")\n")
	assert.Equal(t, telemetry.No, consent())
	assert.Contains(t, run("status"), "Your answer: no\n")

	assert.Contains(t, run("on"), "Telemetry: on ("+telemetry.ReasonEnabled+")\n")
	assert.Equal(t, telemetry.Yes, consent())
	status = run("status")
	for _, e := range telemetry.Events {
		assert.Contains(t, status, e.Name)
	}

	t.Setenv(telemetry.EnvDoNotTrack, "1")
	assert.Contains(t, run("status"), "Telemetry: off ("+telemetry.ReasonDoNotTrack+")\nYour answer: yes\n")
}
