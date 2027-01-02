package output

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/venue"
)

// removedField is venue.ConflictUnit.Field for a block that the file no longer has.
const removedField = "removed"

// WriteMerges writes what a push left of the originals that somebody changed on
// the server. It writes nothing when there were none. The server keeps its text in
// each case, so without these lines the push reads as if the file's text had landed.
func WriteMerges(w io.Writer, m *venue.PushMerges) {
	if m.Empty() {
		return
	}
	if m.Kept > 0 {
		files := filesOf(m.KeptUnits, m.Kept)
		if m.Kept == 1 {
			fmt.Fprintf(w, "Kept 1 original that somebody corrected on the server: %s\n", files)
			fmt.Fprintln(w, "  Your file still has the earlier text. Make the correction there too")
		} else {
			fmt.Fprintf(w, "Kept %d originals that somebody corrected on the server: %s\n", m.Kept, files)
			fmt.Fprintln(w, "  Your files still have the earlier texts. Make the corrections there too")
		}
	}
	var changed, removed []venue.MergedUnit
	for _, u := range m.ConflictUnits {
		if u.Field == removedField {
			removed = append(removed, u.MergedUnit)
		} else {
			changed = append(changed, u.MergedUnit)
		}
	}
	// The list stops at venue.MergedUnitLimit, and the count does not.
	edited := m.Conflicts - len(removed)
	if edited > 0 {
		was := "originals were"
		if edited == 1 {
			was = "original was"
		}
		fmt.Fprintf(w, "%d %s changed on the server and in your files: %s\n", edited, was, filesOf(changed, edited))
	}
	if n := len(removed); n > 0 {
		was := "blocks that are"
		if n == 1 {
			was = "block that is"
		}
		fmt.Fprintf(w, "Kept %d %s no longer in your files, because somebody corrected the text on the server: %s\n", n, was, filesOf(removed, n))
	}
	if m.Conflicts > 0 {
		fmt.Fprintln(w, "  The server keeps its text until somebody decides under Conflicts in Review")
	}
}

// filesOf lists the files of the first units of total, each file once.
func filesOf(units []venue.MergedUnit, total int) string {
	var files []string
	for _, u := range units {
		if !slices.Contains(files, u.Item) {
			files = append(files, u.Item)
		}
	}
	if len(units) < total {
		return strings.Join(files[:min(len(files), itemsNamed)], ", ") + " and others"
	}
	return nameSome(files, len(files))
}
