package output

import (
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/venue/connector"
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
// nothing when there are none.
func WriteUnwritten(w io.Writer, unwritten []connector.UnwrittenEdition) {
	if len(unwritten) == 0 {
		return
	}
	fmt.Fprintf(w, "%s. Every other translation was written, and the next pull tries these again:\n", UnwrittenCount(len(unwritten)))
	for _, u := range unwritten {
		fmt.Fprintf(w, "  %s (%s), block %s: %s\n", u.File, u.Language, u.Block, u.Reason)
	}
}

// UnwrittenError is the error a command ends with when it was asked to fail
// on translations it could not write (--fail-on-unwritten), and nil when
// there are none or it was not asked.
func UnwrittenError(unwritten []connector.UnwrittenEdition, fail bool) error {
	if !fail || len(unwritten) == 0 {
		return nil
	}
	return fmt.Errorf("%s, and --fail-on-unwritten is set; the list above names each one", UnwrittenCount(len(unwritten)))
}
