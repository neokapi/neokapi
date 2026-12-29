package output

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
)

// WriteTranslations writes what a push did with the translations the project's
// files have and the server had none of, and with those that somebody corrected in
// the files. It writes nothing when there were none. For a dry run it writes what a
// push would do.
func WriteTranslations(w io.Writer, t *connector.PushedTranslations, dryRun bool) {
	if t.Empty() {
		return
	}
	sent, left, had := "Sent", "Left out", "already had"
	if dryRun {
		sent, left, had = "Would send", "Would leave out", "already have"
	}
	if n := venue.CountTranslations(t.Sent); n > 0 {
		fmt.Fprintf(w, "%s %s your files %s (%s)\n", sent, countTranslations(n), had, byLanguage(t.Sent))
	}
	if n := venue.CountTranslations(t.Corrected); n > 0 {
		fmt.Fprintf(w, "%s %s made in your files (%s)\n", sent, countCorrections(n), byLanguage(t.Corrected))
	}
	if n := venue.CountTranslations(t.Kept); n > 0 {
		was := "that translation"
		if n > 1 {
			was = "those translations"
		}
		fmt.Fprintf(w, "Not replaced on the server: %s made in your files (%s), because somebody changed or approved %s there. `kapi pull --all` lists both wordings\n",
			countCorrections(n), byLanguage(t.Kept), was)
	}
	if n := venue.CountTranslations(t.Refused); n > 0 {
		fmt.Fprintf(w, "%s %s in your files (%s), because you may not translate into %s in this project\n",
			left, countTranslations(n), byLanguage(t.Refused), thatLanguage(t.Refused))
	}
	if n := len(t.UnpairedFiles); n > 0 {
		holds := "they contain more or fewer blocks than their originals"
		if n == 1 {
			holds = "it contains more or fewer blocks than its original"
		}
		fmt.Fprintf(w, "%s translations in %s, because %s and no record shows which belong together: %s\n",
			left, countFiles(n), holds, nameSome(t.UnpairedFiles, n))
	}
	if n := len(t.UnreadableFiles); n > 0 {
		fmt.Fprintf(w, "Could not read the translations in %s: %s\n", countFiles(n), nameSome(t.UnreadableFiles, n))
	}
}

func countTranslations(n int) string {
	if n == 1 {
		return "1 translation"
	}
	return fmt.Sprintf("%d translations", n)
}

func countCorrections(n int) string {
	if n == 1 {
		return "1 correction"
	}
	return fmt.Sprintf("%d corrections", n)
}

// byLanguage lists counts as "de 402, fr 410".
func byLanguage(counts map[string]int) string {
	out := make([]string, 0, len(counts))
	for _, l := range slices.Sorted(maps.Keys(counts)) {
		if counts[l] > 0 {
			out = append(out, fmt.Sprintf("%s %d", l, counts[l]))
		}
	}
	return strings.Join(out, ", ")
}

func thatLanguage(counts map[string]int) string {
	if len(counts) == 1 {
		return "that language"
	}
	return "those languages"
}
