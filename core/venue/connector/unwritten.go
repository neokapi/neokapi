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
	return fmt.Errorf("%s, and --fail-on-unwritten is set; each one is listed above", UnwrittenCount(len(unwritten)))
}

// Rules (UnwrittenEdition.Rule) of the translations a pull holds back by the
// server's record of them. Nothing is wrong with the file, and nobody has to
// correct one here: the pull that brings a new translation writes it.
const (
	// HeldStale: the server made the translation from an earlier source and
	// has not made it again. The file has other words.
	HeldStale = "stale"
	// HeldRejected: a reviewer rejected this wording.
	HeldRejected = "rejected"
	// HeldApproved: the file holds another wording that somebody approved, and
	// nobody approved the one a machine made on the server.
	HeldApproved = "approved"
	// HeldUnsent: the file holds another wording that the server never had, such
	// as one written in the file by hand. The file has the only copy of it.
	HeldUnsent = "unsent"
)

// HeldCount names how many translations the pull gate held back: "1
// translation was held back" or "3 translations were held back".
func HeldCount(n int) string {
	if n == 1 {
		return "1 translation was not written"
	}
	return fmt.Sprintf("%d translations were not written", n)
}

// WriteHeld reports the translations the pull gate held back
// (PullResult.Held), and writes nothing when there are none. A translation
// that is unsound against its source needs somebody to correct it, so each is
// listed, one per line with its file, language, block, the rule it failed and
// why. One a record holds back (HeldStale, HeldRejected, HeldApproved, HeldUnsent) needs
// no correction here. Those are counted, one line for each rule, and listed too
// when all is set (--all). Fields are printed as WriteUnwritten prints them.
func WriteHeld(w io.Writer, held []UnwrittenEdition, all bool) {
	var unsound, stale, rejected, approved, unsent []UnwrittenEdition
	for _, u := range held {
		switch u.Rule {
		case HeldStale:
			stale = append(stale, u)
		case HeldRejected:
			rejected = append(rejected, u)
		case HeldApproved:
			approved = append(approved, u)
		case HeldUnsent:
			unsent = append(unsent, u)
		default:
			unsound = append(unsound, u)
		}
	}
	if len(unsound) > 0 {
		fmt.Fprintf(w, "%s: each is unsound against its source, so its block keeps the text already in the file (its source, in a file no pull wrote before):\n", HeldCount(len(unsound)))
		writeHeldLines(w, unsound)
	}
	const waits = "The file keeps its text until a pull brings a new translation"
	writeWaiting(w, stale, "the server made %s from an earlier source. "+waits+" or somebody approves the one there is.", all)
	writeWaiting(w, rejected, "a reviewer rejected %s. "+waits+".", all)
	writeWaiting(w, approved, "the file has approved wording in place of %s. It stays until somebody approves another or the source changes.", all)
	writeWaiting(w, unsent, "the file has wording the server never had in place of %s. It stays until somebody enters it on the server or removes it from the file.", all)
}

// writeWaiting reports the held translations a record holds back. because says
// why and what ends it, with a place for the word that stands for them.
func writeWaiting(w io.Writer, held []UnwrittenEdition, because string, all bool) {
	if len(held) == 0 {
		return
	}
	it, how := "them", " Add --all to list each one."
	if len(held) == 1 {
		it = "it"
	}
	if all {
		how = ""
	}
	fmt.Fprintf(w, "%s because "+because+"%s\n",
		HeldCount(len(held)), it, how)
	if all {
		writeHeldLines(w, held)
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

// FilledEdition is a translation that an earlier pull brought and that this one
// wrote into a file that lacked it.
type FilledEdition struct {
	File     string `json:"file"`
	Block    string `json:"block"`
	Language string `json:"language"`
}

// WriteFilled says how many translations a pull filled in (PullResult.Filled),
// and lists each when all is set (--all). It writes nothing when there are none.
func WriteFilled(w io.Writer, filled []FilledEdition, all bool) {
	switch n := len(filled); {
	case n == 0:
		return
	case n == 1:
		fmt.Fprintln(w, "Filled in 1 translation your files were missing")
	default:
		fmt.Fprintf(w, "Filled in %d translations your files were missing\n", n)
	}
	if !all {
		return
	}
	for _, f := range filled {
		fmt.Fprintf(w, "  %s (%s), block %s\n", termtext.Plain(f.File, unwrittenFileLimit),
			termtext.Plain(f.Language, unwrittenLanguageLimit), termtext.Plain(f.Block, unwrittenBlockLimit))
	}
}
