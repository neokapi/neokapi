package host

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/progresstest"
)

// lockedBuffer is a bytes.Buffer safe for the reporter's timer goroutine and
// the test to share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestProgressTerminalLineAppearsWithoutSteps: a phase made of one long
// operation reports no steps, and the terminal line must still appear once the
// delay has passed.
func TestProgressTerminalLineAppearsWithoutSteps(t *testing.T) {
	var out lockedBuffer
	p := newStepProgress(&out, "reading the project", 0, true)
	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), "reading the project")
	}, 2*time.Second, 20*time.Millisecond)
	p.Done()
	assert.True(t, strings.HasSuffix(out.String(), "\r\x1b[2K"), "Done clears the line")
}

// TestProgressTerminalPhaseReplacesLabel: a new phase repaints the same line
// with its own label and count.
func TestProgressTerminalPhaseReplacesLabel(t *testing.T) {
	var out lockedBuffer
	p := newStepProgress(&out, "reading", 0, true)
	p.Phase("checking", 4)
	p.Advance()
	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), "checking ███░░░░░░░░░ 1/4")
	}, 2*time.Second, 20*time.Millisecond)
	p.Done()
}

// TestProgressTerminalSilentWhenFast: a run that finishes inside the terminal
// delay draws nothing, and its timer stops.
func TestProgressTerminalSilentWhenFast(t *testing.T) {
	var out lockedBuffer
	p := newStepProgress(&out, "reading", 3, true)
	p.Advance()
	p.Done()
	select {
	case <-p.stop:
	default:
		t.Fatal("Done leaves the repaint timer running")
	}
	assert.Empty(t, out.String())
}

// TestProgressPipeWritesOneLinePerPhase: on a pipe each phase that runs past
// the delay writes one plain line when it starts, and Done closes the last.
func TestProgressPipeWritesOneLinePerPhase(t *testing.T) {
	var out lockedBuffer
	p := newStepProgress(&out, "reading", 0, false)
	p.start = time.Now().Add(-2 * ProgressDelay)
	p.Step("")
	p.Phase("checking", 2)
	p.Advance()
	p.Done()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, "reading: 0", lines[0])
	assert.Equal(t, "checking: 0/2", lines[1])
	assert.True(t, strings.HasPrefix(lines[2], "checking: 1/2 in "), lines[2])
	assert.NotContains(t, out.String(), "\x1b", "a pipe never gets an escape sequence")
}

// TestProgressNestedLoopIsAPhase: a loop that opens its own reporter inside a
// command that shows a progress line becomes a phase of that line, and the
// loop finishing leaves the line to the command.
func TestProgressNestedLoopIsAPhase(t *testing.T) {
	progresstest.Show(t)
	var out lockedBuffer
	outer := newStepProgress(&out, "reading the project", 0, false)
	outer.start = time.Now().Add(-2 * ProgressDelay)
	cmd := NewEnvCommand(withProgress(t.Context(), outer), "look")

	inner := (&App{}).NewProgress(cmd, "checking", 2)
	require.NotNil(t, inner)
	inner.Advance()
	inner.Done()
	assert.False(t, outer.finished, "the loop does not finish the command's line")

	outer.Done()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "checking: 0/2", lines[0])
	assert.True(t, strings.HasPrefix(lines[1], "checking: 1/2 in "), lines[1])
}
