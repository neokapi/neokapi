package tools

import (
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
)

// visibleText is the plain text of runs as a prompt that carries text alone
// reads it: each value a redact step withheld is drawn as its visible token
// ([REDACTED:Person]), where the block's own SourceText leaves nothing. A
// model that reads the token knows a value stood there, and a token it copies
// into its answer is restored with the block.
func visibleText(runs []model.Run) string {
	text, _ := redaction.VisibleText(runs)
	return text
}

// NothingToDraft reports whether runs give a translator nothing to draft: no
// text, and no withheld value whose token a model would carry. A source made
// of inline codes alone is one. The translate tool skips such a block, and a
// server that owes drafts reads the same predicate, so neither side owes a
// draft the other never makes.
func NothingToDraft(runs []model.Run) bool {
	return model.RunsText(runs) == "" && visibleText(runs) == ""
}
