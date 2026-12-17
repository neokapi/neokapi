package venue

import (
	"fmt"
	"io"
	"strings"
)

// termsReviewShown bounds the changes a text report names. The outcome holds
// them all.
const termsReviewShown = 20

// WriteTermsReview names the governed terms changes of a push that wait for a
// review, and those a reviewer declined before.
func WriteTermsReview(w io.Writer, waiting, declined []WaitingTerm) {
	writeTermsChanges(w, "Not in force until reviewed", waiting)
	writeTermsChanges(w, "Declined by a reviewer and not proposed again; undo the change, or make a different one", declined)
}

func writeTermsChanges(w io.Writer, heading string, changes []WaitingTerm) {
	if len(changes) == 0 {
		return
	}
	fmt.Fprintf(w, "%s:\n", heading)
	for i, c := range changes {
		if i == termsReviewShown {
			fmt.Fprintf(w, "  and %d more; --json lists them all\n", len(changes)-i)
			return
		}
		name := c.Term
		if name == "" {
			name = c.ConceptID
		}
		line := "  " + termsChangeName(c.Change)
		if name != "" {
			line += ": " + name
		}
		if c.ChangesetID != "" {
			line += " (change-set " + c.ChangesetID + ")"
		} else if strings.HasPrefix(c.Change, "context.") {
			line += " (in the project's context review)"
		}
		fmt.Fprintln(w, line)
	}
}

// termsChangeName is a change-set operation in words.
func termsChangeName(change string) string {
	switch change {
	case "concept.create":
		return "new concept"
	case "concept.update":
		return "concept edit"
	case "concept.delete":
		return "concept removal"
	case "term.add":
		return "new term"
	case "term.update":
		return "term edit"
	case "term.remove":
		return "term removal"
	case "term.status":
		return "status change"
	case "relation.add":
		return "new relation"
	case "relation.remove":
		return "relation removal"
	}
	if strings.HasPrefix(change, "context.") {
		return "rule decision"
	}
	return change
}
