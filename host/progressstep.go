package host

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-isatty"
)

// Step-progress reporting convention.
//
// Anything that can run longer than a moment says what it is doing, on stderr,
// so stdout stays exactly the machine-readable result: `kapi stats --json
// 'src/**' > out.json` still writes only JSON, and `2>/dev/null` still yields a
// clean stream. (Byte-progress for model/asset downloads is the separate
// downloadProgress abstraction in progress.go; the convergence loop has its own
// richer per-locale renderer in upprogress.go. This is the plain "N of M items"
// reporter every other long loop uses.)
//
// Four properties make it safe to attach to any command:
//
//   - Silent when it does not matter. Nothing is drawn on a terminal until
//     [ProgressTTYDelay], or on a pipe until [ProgressDelay], so a fast run
//     prints nothing at all and scripted output does not change for small
//     inputs.
//   - Alive while it waits. On a terminal the line is repainted on a timer with
//     a spinner and the elapsed time, so a phase made of one long operation (a
//     tree walk, a store query) still shows that the command is working.
//   - Quiet-aware. --quiet suppresses it entirely.
//   - Degrades on a pipe. On a TTY it repaints one line in place; on a pipe or
//     CI log it emits plain, append-only lines, one when a phase starts and
//     one every [ProgressLogInterval], and never writes an escape sequence.

// ProgressDelay is how long an operation must run before progress appears on
// a pipe or a log, where every line is permanent.
const ProgressDelay = 900 * time.Millisecond

// ProgressTTYDelay is how long an operation must run before progress appears
// on a terminal, where the line is cleared when the command finishes.
const ProgressTTYDelay = 150 * time.Millisecond

// ProgressLogInterval is the cadence of plain progress lines on a non-TTY
// stream, where each update is a new line rather than a repaint.
const ProgressLogInterval = 5 * time.Second

// progressTick is the repaint cadence of the terminal line.
const progressTick = 100 * time.Millisecond

// progressSpinner is the frame sequence of the terminal spinner.
var progressSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Progress is a single-line, stderr-bound progress reporter for a command.
// A nil *Progress is a working no-op, so a caller can hold one unconditionally
// and never nil-check.
type Progress struct {
	w     io.Writer
	tty   bool
	start time.Time // the start of the command; the delay counts from here

	mu         sync.Mutex
	label      string
	phaseStart time.Time
	total      int
	done       int
	current    string
	frame      int
	drawn      bool // a line of this reporter is on screen (TTY) or in the log
	phaseShown bool // the current phase has written its first pipe line
	lastPrint  time.Time
	finished   bool
	stop       chan struct{}
}

// NewProgress builds a progress reporter for cmd writing to its stderr. label
// names the operation ("checking", "reading"); total is the number of steps, or
// 0 when unknown (the reporter then shows a bare count, or only the label and
// the elapsed time when nothing is counted). It returns nil, a working no-op,
// when the app is quiet or stderr is missing.
//
// The caller must call Done before it writes the command's own output, so the
// terminal line is cleared first.
func (a *App) NewProgress(cmd Command, label string, total int) *Progress {
	if a != nil && a.Quiet {
		return nil
	}
	if cmd == nil {
		return nil
	}
	w := cmd.ErrOrStderr()
	if w == nil {
		return nil
	}
	return newStepProgress(w, label, total, writerIsTerminal(w))
}

func newStepProgress(w io.Writer, label string, total int, tty bool) *Progress {
	now := time.Now()
	p := &Progress{w: w, tty: tty, start: now, label: label, phaseStart: now, total: total}
	if tty {
		p.stop = make(chan struct{})
		go p.tick()
	}
	return p
}

// tick repaints the terminal line on a timer until Done.
func (p *Progress) tick() {
	t := time.NewTicker(progressTick)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.mu.Lock()
			if !p.finished {
				p.frame++
				p.render()
			}
			p.mu.Unlock()
		}
	}
}

// Phase starts a new phase on the same line: label names it and total is its
// step count, or 0 when unknown. The count starts again from zero.
func (p *Progress) Phase(label string, total int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.label, p.total, p.done, p.current = label, total, 0, ""
	p.phaseStart = time.Now()
	p.phaseShown = false
	p.render()
}

// Step records that one item is being worked on and repaints if due. name is
// the item's display label; pass "" when there is nothing useful to name.
func (p *Progress) Step(name string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.current = name
	p.render()
}

// Advance records that one item finished.
func (p *Progress) Advance() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.done++
	p.render()
}

// SetTotal revises the step count once it becomes known (a resolver that
// discovers work as it goes).
func (p *Progress) SetTotal(total int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.total = total
}

// Done clears the live line (TTY) or writes a closing line (pipe). It is
// idempotent, so `defer prog.Done()` alongside an explicit call is fine, and it
// prints nothing at all when the run stayed inside the delay.
func (p *Progress) Done() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.finished = true
	if p.stop != nil {
		close(p.stop)
	}
	if !p.drawn {
		return
	}
	if p.tty {
		fmt.Fprint(p.w, "\r\x1b[2K")
		return
	}
	fmt.Fprintf(p.w, "%s: %s in %s\n", p.label, p.countLabel(), roundElapsed(time.Since(p.phaseStart)))
}

// render paints the current state when it is due. Callers hold p.mu.
func (p *Progress) render() {
	if p.tty {
		if time.Since(p.start) < ProgressTTYDelay {
			return
		}
		fmt.Fprintf(p.w, "\r\x1b[2K%s", p.line())
		p.drawn = true
		return
	}
	if time.Since(p.start) < ProgressDelay {
		return
	}
	// A pipe gets append-only lines: one when a phase starts, then one at a slow
	// cadence. Readable in a CI log, and never a wall of text.
	if !p.phaseShown || time.Since(p.lastPrint) >= ProgressLogInterval {
		fmt.Fprintf(p.w, "%s: %s\n", p.label, p.countLabel())
		p.drawn, p.phaseShown = true, true
		p.lastPrint = time.Now()
	}
}

// line renders the in-place TTY line: spinner, label, bar, counts, current
// item and, after a second, the phase's elapsed time.
func (p *Progress) line() string {
	var b strings.Builder
	b.WriteString(progressSpinner[p.frame%len(progressSpinner)])
	b.WriteString(" ")
	b.WriteString(p.label)
	if p.total > 0 {
		b.WriteString(" ")
		b.WriteString(ProgressBar(p.done, p.total, 12))
	}
	if p.total > 0 || p.done > 0 {
		b.WriteString(" ")
		b.WriteString(p.countLabel())
	}
	if p.current != "" {
		b.WriteString(" · ")
		b.WriteString(truncateMiddle(p.current, 44))
	}
	if d := time.Since(p.phaseStart); d >= time.Second {
		b.WriteString(" (")
		b.WriteString(roundElapsed(d))
		b.WriteString(")")
	}
	return b.String()
}

func (p *Progress) countLabel() string {
	if p.total > 0 {
		return fmt.Sprintf("%d/%d", p.done, p.total)
	}
	return strconv.Itoa(p.done)
}

// roundElapsed renders d in whole seconds past ten seconds and in tenths below.
func roundElapsed(d time.Duration) string {
	if d >= 10*time.Second {
		return d.Round(time.Second).String()
	}
	return d.Round(100 * time.Millisecond).String()
}

// ProgressBar renders a fixed-width block bar for done/total. It is the one bar
// renderer shared by the progress reporter and the `kapi status` pipeline
// column, so a bar means the same thing wherever it appears.
func ProgressBar(done, total, width int) string {
	if width <= 0 {
		return ""
	}
	filled := 0
	if total > 0 {
		filled = min(max(done*width/total, 0), width)
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// truncateMiddle shortens s to at most n runes, eliding the middle so both the
// leading directory and the filename stay visible.
func truncateMiddle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 5 {
		return s
	}
	keep := n - 1
	head := keep / 2
	return string(r[:head]) + "…" + string(r[len(r)-(keep-head):])
}

// writerIsTerminal reports whether w is a terminal.
func writerIsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}
