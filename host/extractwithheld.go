package host

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/termtext"
)

// An extracted file goes to somebody outside the project. Under a redaction
// policy the redact step replaces the values in each text and its translations,
// and a text can still show one: in a note, in the data of an inline code, or
// written with formatting inside. So extract looks through each unit as it is
// about to be written, leaves out a unit that holds a value, and names it by
// its place in the file.

// extractCheck looks for withheld values in what an extract writes.
type extractCheck struct {
	egress *redaction.Egress
	// found holds the values withheld from the file, which an id is searched
	// for as it is written.
	found *redaction.FoundValues
	// format is the format of the extracted file, xliff2 or po.
	format string
}

// newExtractCheck returns a check under policy that also finds the values the
// vault at vaultPath keeps for doc, the document the extract is made from.
func newExtractCheck(policy *redaction.Policy, vaultPath, doc, format string) (*extractCheck, error) {
	vault, err := redaction.OpenFileVault(vaultPath)
	if err != nil {
		return nil, err
	}
	found := &redaction.FoundValues{}
	tokens := map[string]redaction.RedactedValue{}
	for _, rv := range vault.All() {
		if rv.Doc != doc {
			continue
		}
		found.Add(rv.Value(), rv.Category)
		// Only the token: a value is found by the detectors, and what a file
		// shows as a token holds none.
		tokens[rv.Disp] = redaction.RedactedValue{Token: rv.Token, Disp: rv.Disp}
	}
	dets := redaction.Detectors{found}
	if policy.Detector != nil {
		dets = append(dets, policy.Detector)
	}
	return &extractCheck{
		egress: redaction.NewEgress(
			&redaction.Policy{Detector: dets, Options: policy.Options, Locale: policy.Locale},
			&redaction.SecretAnnotation{Values: tokens}),
		found:  found,
		format: format,
	}, nil
}

// keep returns the blocks whose unit holds no withheld value, and the others.
// render writes blocks as the extracted file. A translation the content memory
// filled in is taken out of a unit first, since the unit can go without it.
func (c *extractCheck) keep(ctx context.Context, blocks []*model.Block, render func([]*model.Block) ([]byte, error), withoutPrefill func(*model.Block) bool) (kept, left []*model.Block, err error) {
	holds := func(b ...*model.Block) (bool, error) {
		raw, err := render(b)
		if err != nil {
			return false, err
		}
		return c.holds(ctx, raw)
	}
	held, err := holds(blocks...)
	if err != nil || !held {
		return blocks, nil, err
	}
	// What the file says of itself: the path of the source, first of all.
	if held, err = holds(); err != nil {
		return nil, nil, err
	}
	if held {
		return nil, nil, errors.New("the path of the file holds a value a redaction rule withholds, and an extract carries the path. kapi wrote no extract of this file")
	}
	for _, b := range blocks {
		held, err := holds(b)
		if err != nil {
			return nil, nil, err
		}
		if held && withoutPrefill(b) {
			if held, err = holds(b); err != nil {
				return nil, nil, err
			}
		}
		if held {
			left = append(left, b)
			continue
		}
		kept = append(kept, b)
	}
	return kept, left, nil
}

// holds reports whether raw, a file as it would be written, holds a value.
func (c *extractCheck) holds(ctx context.Context, raw []byte) (bool, error) {
	read := xliffTexts
	if c.format == extractFormatPO {
		read = poTexts
	}
	texts, names, err := read(raw)
	if err != nil {
		return false, fmt.Errorf("read the extract back: %w", err)
	}
	for _, n := range names {
		ms, err := c.found.Detect(ctx, n, "")
		if err != nil {
			return false, fmt.Errorf("redaction: %w", err)
		}
		if len(ms) > 0 {
			return true, nil
		}
		texts = append(texts, madeID.ReplaceAllString(n, ""))
	}
	for _, t := range texts {
		if strings.TrimSpace(t) == "" {
			continue
		}
		held, err := c.egress.Holds(ctx, t)
		if err != nil {
			return false, fmt.Errorf("redaction: %w", err)
		}
		if held {
			return true, nil
		}
	}
	return false, nil
}

// madeID is an id kapi made: a number after a few letters (tu12, s1), or a hash.
// It is left out of a name before the policy reads it, since a rule about
// numbers says nothing of an id.
var madeID = regexp.MustCompile(`\b[a-z]{0,3}\d{1,6}\b|\b[0-9a-f]{12,}\b`)

// xliffMarkup lists the attributes that hold what the format or kapi says and
// nothing of the content. Every other attribute is read as text.
var xliffMarkup = map[string]bool{
	"version": true, "srcLang": true, "trgLang": true, "translate": true, "state": true, "subState": true,
	"type": true, "subType": true, "subTypeStart": true, "subTypeEnd": true,
	"canCopy": true, "canDelete": true, "canOverlap": true, "canReorder": true, "canResegment": true,
	"dataRef": true, "dataRefStart": true, "dataRefEnd": true, "copyOf": true, "isolated": true,
	"order": true, "appliesTo": true, "priority": true, "annotates": true, "hex": true,
	"dir": true, "srcDir": true, "trgDir": true, "dataDir": true, "dataDirStart": true, "dataDirEnd": true, "space": true, "lang": true,
}

// xliffNames lists the attributes that hold an id.
var xliffNames = map[string]bool{"id": true, "startRef": true, "ref": true}

// xliffTexts returns every text an XLIFF 2 file holds, and its ids and paths. The
// text of a source, a target, a note and the data of a code is returned whole,
// without the codes in it, and piece by piece as well. The sources and the
// targets of a unit are returned joined too, since a segment can end inside a
// value.
func xliffTexts(raw []byte) (texts, names []string, err error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	type element struct {
		name string
		// kapi marks what kapi writes for itself: ids and hashes, and in one
		// note the path of the source.
		kapi, path bool
		text       strings.Builder
	}
	var open []*element
	unit := map[string]string{}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return texts, names, nil
		}
		if err != nil {
			return nil, nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			el := &element{name: t.Name.Local, kapi: len(open) > 0 && open[len(open)-1].kapi}
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns" || a.Name.Local == "xmlns" || xliffMarkup[a.Name.Local]:
				case xliffNames[a.Name.Local]:
					names = append(names, a.Value)
					el.path = a.Value == xliff2.FileNoteIDSourceFile
				default:
					el.kapi = el.kapi || a.Name.Local == "category" && a.Value == xliff2.FileNoteCategoryKapi
					texts = append(texts, a.Value)
				}
			}
			// A placeholder that shows a token ends a text for a search: what
			// stands on its two sides belongs to no one value.
			if t.Name.Local == "ph" {
				for _, o := range open {
					o.text.WriteRune('\uFFFC')
				}
			}
			open = append(open, el)
		case xml.CharData:
			for _, o := range open {
				o.text.Write(t)
			}
			if len(open) > 0 && !open[len(open)-1].kapi {
				texts = append(texts, string(t))
			}
		case xml.EndElement:
			if len(open) == 0 {
				continue
			}
			el := open[len(open)-1]
			open = open[:len(open)-1]
			switch el.name {
			case "source", "target":
				unit[el.name] += el.text.String()
			case "unit":
				texts = append(texts, unit["source"], unit["target"])
				clear(unit)
			}
			switch {
			case el.kapi:
				if el.path {
					names = append(names, el.text.String())
				}
			case el.name == "source" || el.name == "target" || el.name == "data" || el.name == "note":
				texts = append(texts, el.text.String())
			}
		}
	}
}

// poTexts returns every text a PO file WritePOExtract wrote holds, and its ids
// and paths.
func poTexts(raw []byte) (texts, names []string, _ error) {
	var quoted strings.Builder
	flush := func() {
		if quoted.Len() > 0 {
			texts = append(texts, quoted.String())
			quoted.Reset()
		}
	}
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimRight(line, "\r\n")
		if comment, ok := strings.CutPrefix(line, "#"); ok {
			flush()
			comment = strings.TrimLeft(comment, ".,:| ")
			switch name, value, _ := strings.Cut(comment, " "); name + " " {
			case poSourceFileCommentPrefix, poBlockCommentPrefix:
				names = append(names, value)
			case poBatchIDCommentPrefix, poSourceHashCommentPrefix, poIfMatchCommentPrefix, poBasisCommentPrefix:
			default:
				texts = append(texts, comment)
			}
			continue
		}
		// A keyword begins an entry's next text, and a line that is a quoted
		// string alone goes on with the one before it.
		at := strings.IndexByte(line, '"')
		if at != 0 {
			flush()
		}
		if at < 0 {
			continue
		}
		quoted.WriteString(POUnquote(line[at:]))
	}
	flush()
	return texts, names, nil
}

// maxTextsNamed bounds how many texts a warning names.
const maxTextsNamed = 10

// writeWithheldWarning reports the texts extract left out of the extract of
// source into locale because they still hold a withheld value, by their places
// in source.
func writeWithheldWarning(w io.Writer, source string, locale model.LocaleID, places []int) {
	named := make([]string, 0, maxTextsNamed+1)
	for i, p := range places {
		if i == maxTextsNamed {
			named = append(named, fmt.Sprintf("and %d more", len(places)-i))
			break
		}
		named = append(named, strconv.Itoa(p))
	}
	fmt.Fprintf(w, "Warning: extract: %s → %s: left out %d of its texts (by number: %s): each still holds a value a redaction rule withholds. "+
		"kapi merge leaves them as they are\n", termtext.Path(source), termtext.Path(string(locale)), len(places), strings.Join(named, ", "))
}
