package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
)

func TestMayAskTelemetry(t *testing.T) {
	type situation struct {
		app        *App
		report     CommandReport
		noTerminal bool
		env        map[string]string
	}
	command := func(name string, set ...string) *cobra.Command {
		cmd := &cobra.Command{Use: name}
		for _, flag := range []string{"json", "jsonl"} {
			cmd.Flags().Bool(flag, false, "")
		}
		cmd.Flags().String("jq", "", "")
		cmd.Flags().String("output-format", "", "")
		for i := 0; i < len(set); i += 2 {
			require.NoError(t, cmd.Flags().Set(set[i], set[i+1]))
		}
		return cmd
	}
	group := command("memory")
	group.AddCommand(command("import"))

	tests := []struct {
		name string
		in   situation
		want bool
	}{
		{"a person at a terminal", situation{report: CommandReport{Executed: command("check")}}, true},
		{"no terminal", situation{report: CommandReport{Executed: command("check")}, noTerminal: true}, false},
		{"a command that failed", situation{report: CommandReport{Executed: command("check"), ExitCode: ExitError}}, false},
		{"no command", situation{}, false},
		{"--quiet", situation{app: &App{Quiet: true}, report: CommandReport{Executed: command("check")}}, false},
		{"--json", situation{report: CommandReport{Executed: command("check", "json", "true")}}, false},
		{"--jsonl", situation{report: CommandReport{Executed: command("check", "jsonl", "true")}}, false},
		{"--jq", situation{report: CommandReport{Executed: command("check", "jq", ".x")}}, false},
		{"--output-format yaml", situation{report: CommandReport{Executed: command("check", "output-format", "yaml")}}, false},
		{"kapi mcp", situation{report: CommandReport{Executed: command("mcp")}}, false},
		{"a group, which prints help", situation{report: CommandReport{Executed: group}}, false},
		{"TERM=dumb", situation{report: CommandReport{Executed: command("check")}, env: map[string]string{"TERM": "dumb"}}, false},
	}
	for _, name := range []string{"CLAUDECODE", "CODEX_SESSION_ID", "AI_AGENT", "CURSOR_AGENT", "GEMINI_CLI", "KAPI_AGENT_NAME"} {
		tests = append(tests, struct {
			name string
			in   situation
			want bool
		}{name, situation{report: CommandReport{Executed: command("check")}, env: map[string]string{name: "1"}}, false})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(name string) string { return tt.in.env[name] }
			assert.Equal(t, tt.want, mayAskTelemetry(tt.in.app, tt.in.report, !tt.in.noTerminal, getenv))
		})
	}
}

func TestAskTelemetry(t *testing.T) {
	tests := []struct {
		name, typed string
		want        telemetry.Consent
	}{
		{"y", "y\n", telemetry.Yes},
		{"Yes", " Yes \n", telemetry.Yes},
		{"n", "n\n", telemetry.No},
		{"Enter", "\n", telemetry.No},
		{"another word", "maybe\n", telemetry.NotAsked},
		{"a closed terminal", "", telemetry.NotAsked},
		{"a line that was not finished", "y", telemetry.NotAsked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupReporterEnv(t, "")
			var out bytes.Buffer
			askTelemetry(telemetryConfig(nil), strings.NewReader(tt.typed), &out, time.Minute, nil)
			assert.Contains(t, out.String(), "Send usage data to help improve kapi? [y/N] ")
			assert.Contains(t, out.String(), telemetryDocsURL)
			assert.Equal(t, tt.want, telemetry.ConsentOf(telemetryConfig(nil)))
			assert.Equal(t, tt.want == telemetry.NotAsked, telemetry.ShouldAsk(telemetryConfig(nil)))
		})
	}
}

// A command ends when nobody answers at its terminal.
func TestAskTelemetryStopsWaiting(t *testing.T) {
	setupReporterEnv(t, "")
	in, typing := io.Pipe()
	defer typing.Close()
	var out bytes.Buffer
	askTelemetry(telemetryConfig(nil), in, &out, time.Millisecond, nil)
	assert.Contains(t, out.String(), "No answer. Nothing is sent. To answer later: kapi telemetry on, or kapi telemetry off\n")
	assert.Equal(t, telemetry.NotAsked, telemetry.ConsentOf(telemetryConfig(nil)))

	// The question comes once more at a later command, and then no more.
	askTelemetry(telemetryConfig(nil), in, io.Discard, time.Millisecond, nil)
	assert.False(t, telemetry.ShouldAsk(telemetryConfig(nil)))
}

func TestAskTelemetryStopsAtCtrlC(t *testing.T) {
	setupReporterEnv(t, "")
	in, typing := io.Pipe()
	defer typing.Close()
	interrupt := make(chan os.Signal, 1)
	interrupt <- os.Interrupt
	var out bytes.Buffer
	askTelemetry(telemetryConfig(nil), in, &out, time.Minute, interrupt)
	assert.Contains(t, out.String(), telemetryAnswerLater)
	assert.Equal(t, telemetry.NotAsked, telemetry.ConsentOf(telemetryConfig(nil)))
}

// The terminal and the dialog of Kapi Desktop state the same facts.
func TestTheDialogHasTheSameWords(t *testing.T) {
	dialog, err := os.ReadFile("../apps/kapi-desktop/frontend/src/components/TelemetryDialog.tsx")
	require.NoError(t, err)
	facts := strings.Join(strings.Fields(telemetryFacts), " ")
	assert.Contains(t, string(dialog), `"`+facts+` You can change it in the settings at any time."`)
}

// Without a place to count the question, kapi does not show it.
func TestAskTelemetryNeedsAConfigurationItCanWrite(t *testing.T) {
	setupReporterEnv(t, "")
	file := t.TempDir() + "/file"
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	t.Setenv("KAPI_CONFIG_DIR", file+"/config")
	var out bytes.Buffer
	askTelemetry(config.NewAppConfig(), strings.NewReader("y\n"), &out, time.Minute, nil)
	assert.Empty(t, out.String())
}
