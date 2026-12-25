package connector

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// ContextConflict is a term or a voice in which this checkout and another
// member changed the same field, neither having seen the other's change. A
// person chooses one version, and a push waits until then.
type ContextConflict struct {
	// Kind is ConflictTerm or ConflictVoice.
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Removed is the side that removed the term or the voice while the other
	// one changed it: "yours", "theirs", or empty.
	Removed string          `json:"removed,omitempty"`
	Fields  []ConflictField `json:"fields"`
}

// The values of ContextConflict.Kind.
const (
	ConflictTerm  = "term"
	ConflictVoice = "voice"
)

// The values of ContextConflict.Removed.
const (
	SideYours  = "yours"
	SideTheirs = "theirs"
)

// ConflictField is one field of a conflict, with both versions of it.
type ConflictField struct {
	Field string `json:"field"`
	// Key names an entry of a field that holds its entries by name: the
	// language of a voice's override.
	Key    string          `json:"key,omitempty"`
	Yours  ConflictVersion `json:"yours"`
	Theirs ConflictVersion `json:"theirs"`
}

// ConflictVersion is what one side holds in a field.
type ConflictVersion struct {
	// Entry is the entry of the project's log that wrote it.
	Entry string `json:"entry,omitempty"`
	// Value is null where the side holds nothing there.
	Value json.RawMessage `json:"value"`
	// By names who wrote it, empty when nobody could say.
	By string `json:"by,omitempty"`
}

// BothChangedError refuses to send what a checkout holds, because somebody has
// to choose between two versions first.
type BothChangedError struct{ Conflicts []ContextConflict }

func (e *BothChangedError) Error() string {
	return "nothing was sent, because you and another member changed the same thing. Choose a version, then run the command again. Your other changes are still in this checkout and go with it"
}

// WriteReport prints what a person has to choose, above the message.
func (e *BothChangedError) WriteReport(w io.Writer) { WriteConflicts(w, e.Conflicts) }

// ErrorFields is what a script reads beside the message.
func (e *BothChangedError) ErrorFields() any {
	return struct {
		Code    string            `json:"code"`
		Records []ContextConflict `json:"records"`
	}{venue.CodeBothChanged, e.Conflicts}
}

// The longest a version is printed, in characters.
const conflictValueLimit = 160

// WriteConflicts prints each conflict with both versions of every field, and
// the commands that settle it.
func WriteConflicts(w io.Writer, conflicts []ContextConflict) {
	for _, c := range conflicts {
		WriteVersions(w, c)
		for _, side := range []string{SideYours, SideTheirs} {
			if cmd := c.command(side, conflicts); cmd != "" {
				fmt.Fprintf(w, "  %-13s %s\n", "Keep "+side+":", cmd)
			}
		}
	}
}

// command chooses one side of the conflict. An entry can have changed several
// of the conflicts, and then the command names this one.
func (c ContextConflict) command(side string, all []ContextConflict) string {
	entry := c.Entry(side)
	if entry == "" {
		return ""
	}
	cmd := "kapi context review --choose " + workspace.ShortOpID(entry)
	if slices.ContainsFunc(all, func(other ContextConflict) bool {
		return other.ID != c.ID && other.has(entry)
	}) {
		cmd += " --of " + termtext.ShellArg(c.ID)
	}
	return cmd
}

// has reports whether the entry is on either side of the conflict.
func (c ContextConflict) has(entry string) bool {
	return slices.ContainsFunc(c.Fields, func(f ConflictField) bool { return f.Yours.Entry == entry || f.Theirs.Entry == entry })
}

// WriteVersions prints a conflict with both versions of every field.
func WriteVersions(w io.Writer, c ContextConflict) {
	who, name := "another member", termtext.Plain(c.Name, contextConceptLimit)
	if by := c.authors(); len(by) > 0 {
		who = strings.Join(by, " and ")
	}
	switch c.Removed {
	case SideYours:
		fmt.Fprintf(w, "You removed the %s %q, and %s changed it.\n", c.Kind, name, who)
	case SideTheirs:
		fmt.Fprintf(w, "You changed the %s %q, and %s removed it.\n", c.Kind, name, who)
	default:
		fmt.Fprintf(w, "You and %s both changed the %s %q.\n", who, c.Kind, name)
	}
	for _, f := range c.Fields {
		fmt.Fprintf(w, "  %s\n    yours   %-10s  %s\n    theirs  %-10s  %s\n", f.label(),
			workspace.ShortOpID(f.Yours.Entry), f.Yours.text(), workspace.ShortOpID(f.Theirs.Entry), f.Theirs.text())
	}
}

// WriteOpenConflicts prints the conflicts of a command that read the context
// and sent nothing.
func WriteOpenConflicts(w io.Writer, conflicts []ContextConflict) {
	if len(conflicts) == 0 {
		return
	}
	WriteConflicts(w, conflicts)
	fmt.Fprintln(w, "Until you choose, this checkout works with the later version, and kapi push sends nothing.")
}

// ConflictsLine says in one line that somebody has to choose, for a report on
// the whole project. It names the first three.
func ConflictsLine(conflicts []ContextConflict) string {
	names := make([]string, 0, 3)
	for _, c := range conflicts[:min(len(conflicts), 3)] {
		names = append(names, fmt.Sprintf("the %s %q", c.Kind, termtext.Plain(c.Name, contextConceptLimit)))
	}
	line := strings.Join(names, ", ")
	if more := len(conflicts) - len(names); more > 0 {
		line += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("Both changed: you and another member changed %s. kapi push sends nothing until you choose. Next: kapi context review", line)
}

// authors are the members who wrote the other version.
func (c ContextConflict) authors() []string {
	var out []string
	for _, f := range c.Fields {
		if by := termtext.Plain(f.Theirs.By, contextConceptLimit); by != "" && !slices.Contains(out, by) {
			out = append(out, by)
		}
	}
	return out
}

// Entry is the first entry of one side, whose id chooses that side.
func (c ContextConflict) Entry(side string) string {
	for _, f := range c.Fields {
		v := f.Yours
		if side == SideTheirs {
			v = f.Theirs
		}
		if v.Entry != "" {
			return v.Entry
		}
	}
	return ""
}

func (f ConflictField) label() string {
	label := strings.NewReplacer("_", " ", ".", ": ").Replace(f.Field)
	if f.Key != "" {
		label += " (" + f.Key + ")"
	}
	return termtext.Plain(label, contextConceptLimit)
}

// text is a version as a line of the terminal shows it.
func (v ConflictVersion) text() string {
	if len(v.Value) == 0 || string(v.Value) == "null" {
		return "(removed)"
	}
	var s string
	if json.Unmarshal(v.Value, &s) == nil {
		if s == "" {
			return "(empty)"
		}
		return termtext.Plain(s, conflictValueLimit)
	}
	var term venue.TermInfo
	if json.Unmarshal(v.Value, &term) == nil && term.Text != "" && term.Locale != "" {
		s = fmt.Sprintf("%s (%s, %s)", term.Text, term.Locale, term.Status)
		if term.Note != "" {
			s += ": " + term.Note
		}
		return termtext.Plain(s, conflictValueLimit)
	}
	return termtext.Plain(string(v.Value), conflictValueLimit)
}
