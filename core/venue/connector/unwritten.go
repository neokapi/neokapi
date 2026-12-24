package connector

import (
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/termtext"
)

// The longest a field of one unwritten translation is printed, in characters.
// A block's name and the reason that quotes it come from the server that sent
// the translation, so each is printed as plain text of a bounded length.
const (
	unwrittenFileLimit     = 200
	unwrittenLanguageLimit = 40
	unwrittenBlockLimit    = 120
	unwrittenReasonLimit   = 400
)

// UnwrittenCount names how many translations a pull could not write: "1
// translation was not written" or "3 translations were not written".
func UnwrittenCount(n int) string {
	if n == 1 {
		return "1 translation was not written"
	}
	return fmt.Sprintf("%d translations were not written", n)
}

// WriteUnwritten lists the translations a pull could not write, one per line
// with its file, language, block and the reason it was refused. It writes
// nothing when there are none. Each field is printed through termtext.Plain:
// a control character in it becomes a space, and a long one is cut.
func WriteUnwritten(w io.Writer, unwritten []UnwrittenEdition) {
	if len(unwritten) == 0 {
		return
	}
	fmt.Fprintf(w, "%s. Every other translation was written, and the next pull tries these again:\n", UnwrittenCount(len(unwritten)))
	for _, u := range unwritten {
		fmt.Fprintf(w, "  %s (%s), block %s: %s\n",
			termtext.Plain(u.File, unwrittenFileLimit),
			termtext.Plain(u.Language, unwrittenLanguageLimit),
			termtext.Plain(u.Block, unwrittenBlockLimit),
			termtext.Plain(u.Reason, unwrittenReasonLimit))
	}
}

// UnwrittenError is the error a command ends with when it was asked to fail
// on translations it could not write (--fail-on-unwritten), and nil when
// there are none or it was not asked.
func UnwrittenError(unwritten []UnwrittenEdition, fail bool) error {
	if !fail || len(unwritten) == 0 {
		return nil
	}
	return fmt.Errorf("%s, and --fail-on-unwritten is set; the list above names each one", UnwrittenCount(len(unwritten)))
}

// HeldStale is the rule (UnwrittenEdition.Rule) of a translation the pull held
// back because the server made it from an earlier source and has not made it
// again.
const HeldStale = "stale"

// HeldCount names how many translations the pull gate held back: "1
// translation was held back" or "3 translations were held back".
func HeldCount(n int) string {
	if n == 1 {
		return "1 translation was held back"
	}
	return fmt.Sprintf("%d translations were held back", n)
}

// WriteHeld reports the translations the pull gate held back
// (PullResult.Held), and writes nothing when there are none. A translation
// that is unsound against its source needs somebody to correct it, so each is
// listed, one per line with its file, language, block, the rule it failed and
// why. One made from an earlier source (HeldStale) needs nobody: the pull that
// brings the new one writes it. Those are counted in one line, and listed too
// when all is set (--all). Fields are printed as WriteUnwritten prints them.
func WriteHeld(w io.Writer, held []UnwrittenEdition, all bool) {
	var unsound, stale []UnwrittenEdition
	for _, u := range held {
		if u.Rule == HeldStale {
			stale = append(stale, u)
		} else {
			unsound = append(unsound, u)
		}
	}
	if len(unsound) > 0 {
		fmt.Fprintf(w, "%s: each is unsound against its source, so its block keeps what the file held (its source, in a file no pull wrote before):\n", HeldCount(len(unsound)))
		writeHeldLines(w, unsound)
	}
	if len(stale) > 0 {
		it, how := "them", " Add --all to list each one."
		if len(stale) == 1 {
			it = "it"
		}
		if all {
			how = ""
		}
		fmt.Fprintf(w, "%s because the server made %s from an earlier source. The file keeps what it held until a pull brings a new translation.%s\n",
			HeldCount(len(stale)), it, how)
		if all {
			writeHeldLines(w, stale)
		}
	}
}

// writeHeldLines lists held translations, one per line.
func writeHeldLines(w io.Writer, held []UnwrittenEdition) {
	for _, u := range held {
		fmt.Fprintf(w, "  %s (%s), block %s: %s: %s\n",
			termtext.Plain(u.File, unwrittenFileLimit),
			termtext.Plain(u.Language, unwrittenLanguageLimit),
			termtext.Plain(u.Block, unwrittenBlockLimit),
			termtext.Plain(u.Rule, unwrittenLanguageLimit),
			termtext.Plain(u.Reason, unwrittenReasonLimit))
	}
}
