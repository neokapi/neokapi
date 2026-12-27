package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/telemetry"
)

// telemetryAnswerWait is how long a command waits for the answer. A program
// that runs kapi in a terminal of its own would otherwise wait for ever.
const telemetryAnswerWait = 60 * time.Second

// telemetryQuestion gives the same facts as the dialog of Kapi Desktop
// (TelemetryDialog.tsx), because one answer counts for both programs.
const telemetryQuestion = `
kapi can send which screens, commands and formats you use. It never sends your
texts, file names or project names. This shows us what to improve and what to
remove. You can change this at any time: ` + telemetryDocsURL + `
Send usage data to help improve kapi? [y/N] `

// mayAskTelemetry reports whether a command that has ended is a place for the
// question: a person ran it at a terminal, it succeeded, and it printed text. A
// command with subcommands is excluded, because without one it prints help.
// interactive is the result of terminalIsFree.
func mayAskTelemetry(a *App, r CommandReport, interactive bool, getenv func(string) string) bool {
	if !interactive || r.ExitCode != ExitOK || r.Executed == nil {
		return false
	}
	if a != nil && a.Quiet {
		return false
	}
	if getenv("TERM") == "dumb" || host.AgentInEnvironment(getenv) {
		return false
	}
	return r.Executed.Name() != "mcp" && !r.Executed.HasSubCommands() && printsText(r.Executed)
}

// printsText reports whether cmd printed for a person to read, and not JSON or
// YAML for a program.
func printsText(cmd *cobra.Command) bool {
	if output.ResolveFormat(cmd) != output.FormatText {
		return false
	}
	for _, name := range []string{"json", "jsonl"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			return false
		}
	}
	return true
}

// terminalIsFree reports whether stdin, stdout and stderr are terminals and no
// line waits in stdin. A piped stdout is excluded because the program at the
// other end, such as a pager, may use the terminal at the same time. A line that
// a person typed while the command ran is for their shell, and an empty one
// would count as a no.
func terminalIsFree() bool {
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if !writerIsTerminal(f) {
			return false
		}
	}
	return !host.TypedAhead(os.Stdin)
}

// askTelemetry prints the question once on out, reads the answer from in, and
// stores it. Enter counts as no. No answer within wait, or a line that is no
// answer, leaves the question open.
func askTelemetry(cfg *config.AppConfig, in io.Reader, out io.Writer, wait time.Duration) {
	// Counted before it is printed, so an interrupted question counts too.
	if err := telemetry.CountAsk(cfg); err != nil {
		return
	}
	fmt.Fprint(out, telemetryQuestion)

	line := make(chan string, 1)
	go func() {
		text, err := bufio.NewReader(in).ReadString('\n')
		if err != nil {
			close(line)
			return
		}
		line <- strings.ToLower(strings.TrimSpace(text))
	}()
	var answer string
	select {
	case text, ok := <-line:
		if !ok {
			fmt.Fprintln(out, "\nNo answer. Nothing is sent.")
			return
		}
		answer = text
	case <-time.After(wait):
		fmt.Fprintln(out, "\nNo answer. Nothing is sent.")
		return
	}

	switch answer {
	case "y", "yes":
		if err := telemetry.SetConsent(cfg, true); err != nil {
			fmt.Fprintf(out, "Your answer could not be stored, so nothing is sent: %v\n", err)
			return
		}
		fmt.Fprintln(out, "Thank you. To stop it again: kapi telemetry off")
	case "", "n", "no":
		if err := telemetry.SetConsent(cfg, false); err != nil {
			fmt.Fprintf(out, "Your answer could not be stored. Nothing is sent: %v\n", err)
			return
		}
		fmt.Fprintln(out, "Nothing is sent, and you do not get this question again.")
	default:
		fmt.Fprintln(out, "That is not a yes or a no. Nothing is sent.")
	}
}
