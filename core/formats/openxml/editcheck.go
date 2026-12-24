package openxml

import (
	"bytes"
	"regexp"

	"github.com/neokapi/neokapi/core/format"
)

// CapabilityTrackedChanges is what the writer lacks when a Word file holds
// tracked changes: it writes the file back with every one of them accepted.
const CapabilityTrackedChanges = "tracked_changes"

// CheckEdit implements format.EditChecker. A Word file with tracked changes is
// not edited in place, because the write accepts them all: the file would lose
// who changed what, and text a reviewer had yet to accept or reject. With
// Config.AutomaticallyAcceptRevisions off the write still drops the tracked
// changes of each paragraph it renders, so the answer is the same.
func (w *Writer) CheckEdit() error {
	pkg, closePkg, err := w.openOriginal()
	if err != nil {
		return err
	}
	defer closePkg()
	for _, f := range pkg.File {
		if !wmlProcessedPart(f.Name) {
			continue
		}
		data, err := readZipFile(f)
		if err != nil {
			return err
		}
		if wmlHoldsRevisions(data) {
			return &format.EditRefusedError{
				Capability: CapabilityTrackedChanges,
				Reason:     "the file holds tracked changes, and an edit would accept all of them; accept or reject them in Word first",
			}
		}
	}
	return nil
}

// wmlRevisionElementRE matches what wmlRevisionMarkupRE matches, under any
// namespace prefix.
var wmlRevisionElementRE = regexp.MustCompile(`<([A-Za-z_][\w.-]*):(?:ins|del|moveTo|moveFrom|[A-Za-z]+Change|move(?:To|From)Range(?:Start|End))[\s/>]`)

// wmlHoldsRevisions reports whether a WordprocessingML part holds a tracked
// change. The prefix is the producer's choice, so one other than w counts when
// the part binds it to the WordprocessingML namespace.
func wmlHoldsRevisions(part []byte) bool {
	for _, m := range wmlRevisionElementRE.FindAllSubmatch(part, -1) {
		if string(m[1]) == "w" {
			return true
		}
		for _, ns := range []string{wmlNamespace, wmlStrictNamespace} {
			if bytes.Contains(part, []byte(`xmlns:`+string(m[1])+`="`+ns+`"`)) {
				return true
			}
		}
	}
	return false
}
