package host

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
)

// A server run's events are rendered by the same renderer as a local run's,
// and their text is the server's. A log line or a locale name must not act on
// the terminal that shows the run, or add a line of its own to the log.
func TestConvergeRenderer_TextOfAnEventStaysInsideItsLine(t *testing.T) {
	hostile := "nb\x1b[2K\r\npass 9/9 done"
	for _, tty := range []bool{false, true} {
		var out strings.Builder
		r := NewConvergeRenderer(&out, tty)

		r.OnEvent(convergence.Event{Type: convergence.EventLog,
			Message: "Settling source\x1b[1A\x1b[2K\nServer run converged.\u202e" + strings.Repeat("x", 5000)})
		r.OnEvent(convergence.Event{Type: convergence.EventPassStart, Pass: 1, MaxPasses: 5, Pending: []string{hostile, "de"}})
		r.OnEvent(convergence.Event{Type: convergence.EventLocaleStart, Pass: 1, Locale: hostile, Units: 2})
		r.OnEvent(convergence.Event{Type: convergence.EventLocaleDone, Pass: 1, Locale: hostile, Units: 2, Done: 2})
		r.OnEvent(convergence.Event{Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr\x07\n", Units: 1, Done: 1})
		r.OnEvent(convergence.Event{Type: convergence.EventPassDone, Pass: 1, MaxPasses: 5, Pending: []string{hostile}})

		got := out.String()
		// What the renderer itself writes to redraw its region is the only
		// escape a stream may hold, and a plain stream holds none.
		rest := got
		if tty {
			rest = stripRendererEscapes(got)
		}
		for _, r := range rest {
			if r == '\n' {
				continue
			}
			require.False(t, r < 0x20 || r == 0x7f || r == 0x202e, "tty=%v: the character %U reached the terminal in %q", tty, r, got)
		}
		assert.NotContains(t, got, "\nServer run converged.", "tty=%v: a log line added a line of its own", tty)
		assert.NotContains(t, got, "\npass 9/9 done", "tty=%v: a locale name added a line of its own", tty)
		assert.Contains(t, got, "Settling source", "tty=%v", tty)
		assert.Less(t, len(got), 4000, "tty=%v: a log line of any length is cut", tty)
		if !tty {
			assert.Contains(t, got, "pass 1/5 · catching up nb [2K  pass 9/9 done, de")
		}
	}
}

// stripRendererEscapes removes the sequences the renderer writes to move up
// and to clear a line, which are its own and not an event's.
func stripRendererEscapes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != '[' {
			b.WriteByte(s[i])
			continue
		}
		j := i + 2
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j < len(s) && (s[j] == 'A' || s[j] == 'K') {
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
