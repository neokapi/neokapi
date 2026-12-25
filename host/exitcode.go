package host

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
)

// Exit codes following Unix conventions.
const (
	ExitOK     = 0
	ExitError  = 1
	ExitUsage  = 2
	ExitGate   = 3 // a quality/voice gate failed (distinct from operational error)
	ExitNotRun = 4 // a check did not run: it checked no content, or could not show its analyzers can fail
	// ExitUnreachable: a context pull or push could not reach the backend.
	// Nothing changed on either side, and what waits to be pushed stays queued.
	ExitUnreachable = 5
	ExitSignal      = 130 // 128 + SIGINT(2)
)

// ErrQualityGate signals that a quality/voice gate (e.g. `kapi voice check
// --min-score`) failed. Commands return it so skills and CI can distinguish a
// failed gate (ExitGate) from an operational error (ExitError). Output is still
// written normally before the command returns this sentinel.
var ErrQualityGate = errors.New("quality gate failed")

// ErrCheckNotRun signals that `kapi check` reached no verdict: it checked no
// content, an analyzer missed its canary, or an analyzer the invocation asked
// for had nothing it could catch. It is neither a pass nor a gate failure, so it
// has its own exit code (ExitNotRun), and --no-fail does not turn it into 0: a
// fix loop that reads the exit code would otherwise take a check over nothing
// for a clean one.
var ErrCheckNotRun = errors.New("the check did not run")

// ErrSilentExit requests a non-zero exit (ExitError) with no "Error:" message
// printed — for tools that use exit status as a result channel rather than a
// failure signal (e.g. `kgrep` exits 1 when nothing matched). The command is
// responsible for writing any output of its own before returning it.
var ErrSilentExit = errors.New("")

// ErrorShown reports that the person has already read why err failed, so the
// command line prints nothing more: the command wrote its own output
// (ErrSilentExit), or a plugin that ran on their terminal said it there.
func ErrorShown(err error) bool {
	if errors.Is(err, ErrSilentExit) {
		return true
	}
	var said interface{ Shown() bool }
	return errors.As(err, &said) && said.Shown()
}

// exitCoder is implemented by any error that carries an explicit process exit
// code. ExitCode checks for this interface via errors.As so that packages
// inside host/ (e.g. host/pluginhost) can return a conforming type without
// importing the host package directly (which would create a cycle).
type exitCoder interface {
	ExitCode() int
}

// exitCodeError wraps an error with an explicit process exit code. A command
// returns one (via WithExitCode) when it needs a specific code — e.g. the
// toolbox utilities' grep-style "2 on trouble" — while still printing the
// underlying message. ExitCode honors it.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }
func (e *exitCodeError) ExitCode() int { return e.code }

// WithExitCode tags err with an explicit process exit code for ExitCode to
// return. It returns nil when err is nil.
func WithExitCode(code int, err error) error {
	if err == nil {
		return nil
	}
	return &exitCodeError{code: code, err: err}
}

// SignalContext returns a context that is cancelled on SIGINT or SIGTERM,
// along with a stop function that must be called to release resources.
func SignalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// ExitCode determines the appropriate exit code for the given error.
// It returns ExitSignal for context cancellation (Ctrl-C), ExitGate for a
// failed quality/voice gate, an explicit code for errors tagged via
// WithExitCode (e.g. the toolbox utilities mapping operational trouble to
// ExitUsage), and ExitError for all other errors.
func ExitCode(_ Command, err error) int {
	if err == nil {
		return ExitOK
	}

	// Signal-based cancellation (Ctrl-C).
	if errors.Is(err, context.Canceled) {
		return ExitSignal
	}

	// Quality/voice gate failure gets a distinct code.
	if errors.Is(err, ErrQualityGate) {
		return ExitGate
	}

	// A check that reached no verdict gets its own.
	if errors.Is(err, ErrCheckNotRun) {
		return ExitNotRun
	}

	// An explicit exit code requested by the command (e.g. a toolbox utility
	// mapping operational trouble to ExitUsage). The check uses the exitCoder
	// interface so that sub-packages (e.g. pluginhost) can return their own
	// conforming error type without importing cli and causing a cycle.
	var coded exitCoder
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}

	return ExitError
}
