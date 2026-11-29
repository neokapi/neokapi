package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host/credentials"
	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// CommandReport describes one completed top-level command execution: what
// ran, how it ended, and how long it took. It carries no arguments, flag
// values, or paths.
type CommandReport struct {
	// Root is the command Run executed; Executed is the subcommand that
	// actually ran (nil when execution failed before command resolution).
	Root     *cobra.Command
	Executed *cobra.Command
	Err      error
	ExitCode int
	Duration time.Duration
}

// commandReporter, when set, observes every Run completion. It runs on the
// exit path after execution and before cleanup, so implementations must be
// fast and must never fail the process (telemetry uses a bounded
// fire-and-forget flush).
var commandReporter func(CommandReport)

// SetCommandReporter installs the reporter Run invokes after each top-level
// command completes. kapi/cmd/kapi wires the opt-out telemetry reporter
// here; binaries that don't call it get no reporting at all.
func SetCommandReporter(fn func(CommandReport)) {
	commandReporter = fn
}

// Run executes a Cobra root command with signal-aware context and proper
// exit codes. Both kapi and bowrain main() should call this. The optional
// cleanup functions are called before exiting (regardless of success/failure).
func Run(cmd *cobra.Command, cleanup ...func()) {
	ctx, stop := SignalContext(context.Background())

	cmd.SetContext(ctx)
	// ExecuteContextC returns the command that actually ran. Its flag set
	// carries the parsed persistent output flags (--json/--jq), which the
	// error envelope below needs. The root's own flag set would not.
	start := time.Now()
	executed, err := cmd.ExecuteContextC(ctx)

	// An unknown verb may not be a mistake: it may be a verb whose plugin is
	// not installed. Give the handler a chance to say so, or to install the
	// plugin and run the command, before this becomes a bare error. This runs
	// before stop(), which cancels the signal context: the handler may install
	// a plugin and then run the user's command, and that work must stay
	// interruptible rather than starting out already cancelled.
	if err != nil && unknownCommandHandler != nil {
		if verb, ok := unknownCommandVerb(err); ok {
			if handled, herr := unknownCommandHandler(cmd, verb, argsAfterVerb(os.Args[1:], verb)); handled {
				err = herr
			}
		}
	}
	duration := time.Since(start)
	err = AdviseAPIKey(executed, err)

	stop()

	code := ExitOK
	if err != nil {
		code = ExitCode(cmd, err)
	}

	if commandReporter != nil {
		commandReporter(CommandReport{
			Root:     cmd,
			Executed: executed,
			Err:      err,
			ExitCode: code,
			Duration: duration,
		})
	}

	for _, fn := range cleanup {
		fn()
	}

	if err != nil {

		// Print the error ourselves since SilenceErrors is set. ErrSilentExit
		// carries the exit code but suppresses the message (grep-style status).
		if code != ExitSignal && !errors.Is(err, ErrSilentExit) {
			if executed == nil {
				executed = cmd
			}
			PrintCommandError(executed, err, code)
		}

		os.Exit(code)
	}
}

// PrintCommandError renders a command failure on stderr. In text mode it is
// the historical plain line ("Error: <message>"); under --json (or --jq /
// --output-format=json) it is the structured envelope
// {"error": "<message>", "code": "<symbol>"} so scripted callers never have
// to parse prose. Exit codes are unchanged either way, the code symbol
// mirrors them (see ErrorCodeString).
func PrintCommandError(cmd *cobra.Command, err error, code int) {
	if output.ResolveFormat(cmd) == output.FormatJSON {
		output.PrintError(cmd, err, ErrorCodeString(code))
		return
	}
	fmt.Fprintf(os.Stderr, "Error: %s\n", termtext.Error(err))
}

// ErrorCodeString maps a process exit code to the stable machine-readable
// symbol carried in the JSON error envelope: "error" (1), "usage" (2),
// "gate" (3), "did_not_run" (4), "unreachable" (5), "signal" (130); any other
// code renders as its decimal string.
func ErrorCodeString(code int) string {
	switch code {
	case ExitError:
		return "error"
	case ExitUsage:
		return "usage"
	case ExitGate:
		return "gate"
	case ExitNotRun:
		return "did_not_run"
	case ExitUnreachable:
		return "unreachable"
	case ExitSignal:
		return "signal"
	default:
		return strconv.Itoa(code)
	}
}

// AdviseAPIKey names --api-key in a missing key's advice when the command
// that ran honours the flag. The commands that do are the ones that register
// it with the run flags (host runConfigFlags, through AddRunConfigFlags) or
// as a tool option; the flag-read walk test fails for a command that
// registers a flag it never reads, so the registration is the table. Every
// other error passes through unchanged.
func AdviseAPIKey(executed *cobra.Command, err error) error {
	if err == nil || executed == nil || executed.Flags().Lookup("api-key") == nil {
		return err
	}
	return credentials.WithAPIKeyFlag(err)
}
