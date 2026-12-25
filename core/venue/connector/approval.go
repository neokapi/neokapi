package connector

import (
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/termtext"
)

// WaitingChange is a change to a term or a voice that this checkout had in
// force, and that the venue keeps for a person to approve.
type WaitingChange struct {
	// Kind is ConflictTerm or ConflictVoice.
	Kind string `json:"kind"`
	// Name is the word the change is about, or the voice's name.
	Name string `json:"name"`
	// Change is ChangeAdded, ChangeChanged or ChangeRemoved.
	Change string `json:"change"`
}

// The values of WaitingChange.Change.
const (
	ChangeAdded   = "added"
	ChangeChanged = "changed"
	ChangeRemoved = "removed"
)

// waitingTextLimit is how many changes the text report names one by one.
const waitingTextLimit = 10

// WriteWaiting says which changes to the project's rules wait for approval
// after a pull, and what applies in this checkout until then. It writes
// nothing for no changes.
func WriteWaiting(w io.Writer, changes []WaitingChange) {
	switch n := len(changes); n {
	case 0:
		return
	case 1:
		fmt.Fprintln(w, "1 change to the project's rules waits for approval:")
	default:
		fmt.Fprintf(w, "%d changes to the project's rules wait for approval:\n", n)
	}
	for _, c := range changes[:min(len(changes), waitingTextLimit)] {
		name := termtext.Plain(c.Name, contextConceptLimit)
		if c.Kind == ConflictVoice {
			name = "the voice " + name
		}
		fmt.Fprintf(w, "  %s: %s\n", name, c.until())
	}
	if more := len(changes) - waitingTextLimit; more > 0 {
		fmt.Fprintf(w, "  and %d more, which --json lists\n", more)
	}
}

// until says what applies until somebody approves the change.
func (c WaitingChange) until() string {
	switch {
	case c.Change == ChangeRemoved:
		return "removed. Until then it still applies."
	case c.Change == ChangeChanged && c.Kind == ConflictVoice:
		return "changed. Until then the old version applies."
	case c.Change == ChangeChanged:
		return "changed. Until then the old wording applies."
	case c.Kind == ConflictVoice:
		return "new. Until then it doesn't apply."
	default:
		return "new. Until then it is a suggestion: kapi check reports it and doesn't fail."
	}
}
