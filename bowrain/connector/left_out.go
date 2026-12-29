package connector

import (
	"fmt"
	"strings"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
)

// maxNamedLeftOut bounds the files a pull request names under what was left
// out.
const maxNamedLeftOut = 20

// leftOutWhy says each reason in the text of a pull request, which people read
// who may not know the project.
var leftOutWhy = map[platconn.LeftOutReason]string{
	platconn.LeftOutNeedsDocument: "the source file is not in this repository",
	platconn.LeftOutOtherText:     "the source file no longer contains the translated blocks",
	platconn.LeftOutOtherLanguage: "the source file or the translated file contains translations into another language",
	platconn.LeftOutUnreadable:    "the source file could not be read or written back",
	platconn.LeftOutLink:          "the file is a symbolic link, or a folder above it is one",
}

// leftOutNote lists what a delivery left out of a repository, as a section of
// the pull request's text. It names the files of documents this repository
// holds, or the translation of. Of the others it gives the number alone: they
// belong to another repository or to an upload, and whoever reads this one may
// not know of them.
func leftOutNote(left []platconn.LeftOut) string {
	var (
		named     []string
		elsewhere int
	)
	for _, l := range left {
		switch l.Reason {
		case platconn.LeftOutNotHere:
			elsewhere++
		case platconn.LeftOutPartly:
			named = append(named, fmt.Sprintf("- %s: %s", codeSpan(l.Path), textsLeft(l.Texts)))
		default:
			named = append(named, fmt.Sprintf("- %s: %s", codeSpan(l.Path), leftOutWhy[l.Reason]))
		}
	}
	if len(named) == 0 && elsewhere == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n### Not in this delivery\n\n")
	for _, line := range named[:min(len(named), maxNamedLeftOut)] {
		b.WriteString(line + "\n")
	}
	if more := len(named) - maxNamedLeftOut; more > 0 {
		fmt.Fprintf(&b, "- and %s more\n", files(more))
	}
	if elsewhere > 0 {
		fmt.Fprintf(&b, "- %s of the project with no source file in this repository\n", files(elsewhere))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// codeSpan sets a path in code. What would end the span or the line is
// replaced, so a file's name cannot write into the pull request's text.
func codeSpan(path string) string {
	return "`" + strings.NewReplacer("`", "'", "\n", " ", "\r", " ").Replace(path) + "`"
}

func textsLeft(n int) string {
	if n == 1 {
		return "1 block left as it is. The file has no entry for it, or its translation may be for an earlier text"
	}
	return fmt.Sprintf("%d blocks left as they are. The file has no entry for them, or their translations may be for an earlier text", n)
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
