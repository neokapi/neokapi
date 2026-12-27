package openxml

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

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
	info, err := parseContainer(pkg, &Config{})
	if err != nil {
		return err
	}
	isWMLPart := wmlParts(info)
	for _, f := range pkg.File {
		if !isWMLPart(f.Name) {
			continue
		}
		data, err := readZipFile(f)
		if err != nil {
			return err
		}
		held, err := wmlHoldsRevisions(data)
		if err != nil {
			return fmt.Errorf("openxml: read %s: %w", f.Name, err)
		}
		if held {
			return &format.EditRefusedError{
				Capability: CapabilityTrackedChanges,
				Reason:     "the file contains tracked changes, and an edit would accept all of them; accept or reject them in Word first",
			}
		}
	}
	return nil
}

// wmlHoldsRevisions reports whether a WordprocessingML part holds a tracked
// change that an edit loses. It reads the part up to the first one.
func wmlHoldsRevisions(part []byte) (bool, error) {
	d := newRawDecoder(part)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if t, ok := tok.(xml.StartElement); ok && (isWML(t) || isWMLNoNS(t)) && isRevisionElement(t.Name.Local) {
			return true, nil
		}
	}
}

// isRevisionElement reports whether a WordprocessingML element of this name
// records a tracked change that an edit loses. The write accepts an insertion, a
// deletion, a move and a snapshot of the formatting before a change
// (wmlRevisionMarkupRE), and a paragraph it renders has no custom XML range. A
// tracked change of a table cell (cellIns, cellDel, cellMerge) stays in the
// cell's properties, so it is not one.
func isRevisionElement(local string) bool {
	switch local {
	case "ins", "del", "moveTo", "moveFrom",
		"moveToRangeStart", "moveToRangeEnd", "moveFromRangeStart", "moveFromRangeEnd",
		"customXmlInsRangeStart", "customXmlInsRangeEnd", "customXmlDelRangeStart", "customXmlDelRangeEnd",
		"customXmlMoveToRangeStart", "customXmlMoveToRangeEnd", "customXmlMoveFromRangeStart", "customXmlMoveFromRangeEnd":
		return true
	}
	return strings.HasSuffix(local, "Change")
}
