package output

import (
	"fmt"
	"io"

	"github.com/spf13/pflag"
)

// SummaryRows is how many rows a list-shaped text output prints by default.
// A list that can grow with the project, such as the findings of a check or a
// review queue, prints at most this many, with counts and a closing line for
// the rest. --all prints every row. The structured formats (--json,
// --output-format json|yaml) always carry every row.
const SummaryRows = 50

// AllFlag is the flag that prints a list-shaped text output in full.
const AllFlag = "all"

// AddAllFlag registers --all on fs, for a command whose text output is a
// summary over a list that can grow with the project.
func AddAllFlag(fs *pflag.FlagSet) {
	fs.Bool(AllFlag, false, "print every row in text output; by default text output is a summary, and --json is always complete")
}

// TextLimit is how many rows a list-shaped text output prints for cmd:
// SummaryRows, or 0 for every row. It answers 0 under --all, and for a
// command that does not register the flag, so a caller that reaches a
// renderer some other way (a hook, an embedded run) keeps the complete list.
func TextLimit(cmd Command) int {
	if cmd == nil || cmd.Flags().Lookup(AllFlag) == nil {
		return 0
	}
	if all, _ := cmd.Flags().GetBool(AllFlag); all {
		return 0
	}
	return SummaryRows
}

// Summarized reports whether a list of n rows prints in part under limit.
func Summarized(limit, n int) bool {
	return limit > 0 && n > limit
}

// WriteNotShown closes a summary: how many rows it left out, and how to get
// them. With nothing left out it says that repeated lines were grouped,
// which is the other way a summary shortens a list.
func WriteNotShown(w io.Writer, n int, singular, plural string) {
	const how = "Add --all to list every one, or --json for the complete report."
	switch {
	case n == 1:
		fmt.Fprintf(w, "1 more %s not shown. %s\n", singular, how)
	case n > 1:
		fmt.Fprintf(w, "%d more %s not shown. %s\n", n, plural, how)
	default:
		fmt.Fprintf(w, "Repeated lines are grouped. Add --all to list every line, or --json for the complete report.\n")
	}
}
