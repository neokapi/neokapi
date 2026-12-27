package connector

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/termtext"
)

// ContextExchange is what a pull, a push or an up did with the project's
// context: the rules, notes and decisions its members share through the
// venue. Each field is set only when it applies, so a reader tells "nothing
// to send" (Sent is 0) from "the send failed" (SendError).
type ContextExchange struct {
	// Read counts the operations read from the venue that this machine did
	// not hold.
	Read int `json:"read"`
	// Sent counts the operations this machine recorded that the venue took.
	Sent int `json:"sent"`
	// LeftToReview names the rules this machine answered whose answer the
	// venue recorded as a suggestion, because a change somebody else sent to
	// them waits for a reviewer.
	LeftToReview []string `json:"left_to_review,omitempty"`
	// OutsideRegion names the terms this machine sent for a point outside the
	// region the sender manages terms in. The venue recorded each change that
	// holds one as a suggestion.
	OutsideRegion []string `json:"outside_region,omitempty"`
	// InEffect names the terms and rules this machine sent that would wait for
	// a reviewer, and took effect because the sender owns the workspace and
	// nobody else could approve them.
	InEffect []string `json:"in_effect,omitempty"`
	// Waiting lists the changes this checkout had in force that the venue
	// keeps for a person to approve, by what the command read. Each is listed
	// by the command that first reads it.
	Waiting []WaitingChange `json:"waiting,omitempty"`
	// Skipped says why the command exchanged no context, such as a project
	// that is in no workspace.
	Skipped string `json:"skipped,omitempty"`
	// NotRead says why the venue's context could not be read. The command
	// went on with the context this machine read last.
	NotRead string `json:"not_read,omitempty"`
	// SendError says why the context recorded here was not sent. It stays on
	// this machine, and the next push or up sends it.
	SendError string `json:"send_error,omitempty"`
	// Conflicts lists what this checkout and another member both changed,
	// for somebody to choose.
	Conflicts []ContextConflict `json:"conflicts,omitempty"`
	// RulesFiles lists the project's rules files the command rewrote from
	// the context it read. A change made to one by hand is replaced.
	RulesFiles []RulesFileChange `json:"rules_files,omitempty"`
	// RulesFilesError says why the rules files could not be refreshed.
	RulesFilesError string `json:"rules_files_error,omitempty"`
}

// RulesFileChange is a rules file the command created, rewrote or removed.
type RulesFileChange struct {
	// Path is project-relative and slash-separated.
	Path   string `json:"path"`
	Action string `json:"action"`
}

// The longest a field of a context report is printed, in characters. A
// reason can quote the venue's answer and a conflict names a term another
// member wrote.
const (
	contextReasonLimit  = 400
	contextConceptLimit = 120
	contextPathLimit    = 200
)

// Plain returns the report with every text in it made plain
// (termtext.Plain), for a caller that shows it to a person. WriteConflicts
// does that for the conflicts, whose values a script reads as they are.
func (c ContextExchange) Plain() ContextExchange {
	c.Skipped = termtext.Plain(c.Skipped, contextReasonLimit)
	c.NotRead = termtext.Plain(c.NotRead, contextReasonLimit)
	c.SendError = termtext.Plain(c.SendError, contextReasonLimit)
	c.RulesFilesError = termtext.Plain(c.RulesFilesError, contextReasonLimit)
	files := make([]RulesFileChange, 0, len(c.RulesFiles))
	for _, f := range c.RulesFiles {
		files = append(files, RulesFileChange{Path: termtext.Plain(f.Path, contextPathLimit), Action: termtext.Plain(f.Action, contextPathLimit)})
	}
	c.RulesFiles = files
	waiting := make([]WaitingChange, 0, len(c.Waiting))
	for _, change := range c.Waiting {
		change.Name = termtext.Plain(change.Name, contextConceptLimit)
		waiting = append(waiting, change)
	}
	c.Waiting = waiting
	c.LeftToReview, c.OutsideRegion, c.InEffect = plainNames(c.LeftToReview), plainNames(c.OutsideRegion), plainNames(c.InEffect)
	return c
}

// plainNames is names made plain, nil for none.
func plainNames(names []string) []string {
	var out []string
	for _, name := range names {
		out = append(out, termtext.Plain(name, contextConceptLimit))
	}
	return out
}

// WriteInEffect says which changes to a term or a rule took effect without a
// reviewer, because nobody but their sender could approve them
// (ContextExchange.InEffect). It names each once, and writes nothing for no
// names.
func WriteInEffect(w io.Writer, names []string) {
	names = plainNames(names)
	slices.Sort(names)
	if names = slices.Compact(names); len(names) > 0 {
		fmt.Fprintf(w, "In effect: %s. You own the workspace and nobody else can approve this, so it doesn't wait for a review.\n", strings.Join(names, "; "))
	}
}

// WriteLeftToReview says which decisions stand as suggestions, by the rules
// they were about, because somebody else's change to those rules waits for a
// reviewer (ContextExchange.LeftToReview). It writes nothing for no names.
func WriteLeftToReview(w io.Writer, names []string) {
	names = plainNames(names)
	switch len(names) {
	case 0:
	case 1:
		fmt.Fprintf(w, "Your decision on 1 rule is saved as a suggestion: %s. Somebody else's change to it already waits for review, and a reviewer decides.\n", names[0])
	default:
		fmt.Fprintf(w, "Your decisions on %d rules are saved as suggestions: %s. Somebody else's changes to them already wait for review, and a reviewer decides.\n",
			len(names), strings.Join(names, "; "))
	}
}

// WriteOutsideRegion says which terms sent lie outside the region their sender
// manages terms in, so the changes that hold them stand as suggestions
// (ContextExchange.OutsideRegion). It names each once, and writes nothing for
// no names.
func WriteOutsideRegion(w io.Writer, names []string) {
	names = plainNames(names)
	slices.Sort(names)
	names = slices.Compact(names)
	switch len(names) {
	case 0:
	case 1:
		fmt.Fprintf(w, "1 term is outside the region you manage: %s. The change that contains it is saved as a suggestion, and a reviewer decides. Terms you change apart from it take effect.\n", names[0])
	default:
		fmt.Fprintf(w, "%d terms are outside the region you manage: %s. The changes that contain them are saved as suggestions, and a reviewer decides. Terms you change apart from them take effect.\n",
			len(names), strings.Join(names, "; "))
	}
}

// WriteContext reports an exchange, one line for each thing that happened.
// It writes nothing for nil, and nothing when the venue had nothing new and
// this machine had nothing to send.
func WriteContext(w io.Writer, exchange *ContextExchange) {
	if exchange == nil {
		return
	}
	c := exchange.Plain()
	if c.Skipped != "" {
		fmt.Fprintf(w, "Project context not exchanged: %s\n", c.Skipped)
	}
	if c.NotRead != "" {
		fmt.Fprintf(w, "Project context not read: %s\nkapi uses the context this machine read last.\n", c.NotRead)
	}
	if c.Read > 0 {
		fmt.Fprintf(w, "Read %s of the project's context\n", operations(c.Read))
	}
	WriteWaiting(w, c.Waiting)
	WriteOpenConflicts(w, c.Conflicts)
	if c.Sent > 0 {
		fmt.Fprintf(w, "Sent %s of the project's context\n", operations(c.Sent))
	}
	WriteInEffect(w, c.InEffect)
	WriteLeftToReview(w, c.LeftToReview)
	WriteOutsideRegion(w, c.OutsideRegion)
	if c.SendError != "" {
		fmt.Fprintf(w, "Project context not sent: %s\nIt stays on this machine, and the next kapi push or kapi up sends it.\n", c.SendError)
	}
	if len(c.RulesFiles) > 0 {
		fmt.Fprintln(w, "Rules files rewritten from the project's context (a change made to one by hand is replaced):")
		for _, f := range c.RulesFiles {
			fmt.Fprintf(w, "  %s (%s)\n", f.Path, f.Action)
		}
	}
	if c.RulesFilesError != "" {
		fmt.Fprintf(w, "The rules files could not be refreshed: %s\n", c.RulesFilesError)
	}
}

// operations is a count of context operations with its noun.
func operations(n int) string {
	if n == 1 {
		return "1 operation"
	}
	return fmt.Sprintf("%d operations", n)
}
