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
