package openxml

import (
	"bytes"
	"encoding/xml"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

const relTypeNumbering = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering"

// listLevels is how many levels a numbering definition has (ECMA-376-1 §17.9.6).
const listLevels = 9

// numRef is what a paragraph or a style says about its numbering
// (<w:pPr><w:numPr>). numID is empty where it sets none, and "0" where it turns
// the numbering off. level is -1 where it sets none.
type numRef struct {
	numID string
	level int
	// set reports whether there is a numPr at all.
	set bool
}

// off reports whether r turns a numbering off.
func (r numRef) off() bool { return r.numID == "0" }

// listLevel is one level of a numbering definition (<w:lvl>).
type listLevel struct {
	start  int
	format string // w:numFmt
	text   string // w:lvlText, with %1 to %9 for the numbers of the levels
	// restart is the level, counted from 1, whose paragraphs start this level
	// again, and 0 for one that counts on (w:lvlRestart).
	restart int
	// legal writes the numbers of all levels as decimals (w:isLgl).
	legal bool
	// style is the paragraph style whose paragraphs are at this level.
	style string
}

// abstractList is a numbering definition (<w:abstractNum>). The lists that refer
// to one count together.
type abstractList struct {
	levels [listLevels]listLevel
	// styleLink is the numbering style that the definition is of, and
	// numStyleLink the one whose definition applies in place of its own.
	styleLink, numStyleLink string
}

// listOverride is what a list changes in a level of its definition
// (<w:lvlOverride>).
type listOverride struct {
	start    int // -1 when it sets none
	level    listLevel
	hasLevel bool
}

// numberedList is a list that paragraphs refer to (<w:num>).
type numberedList struct {
	abstract  string
	overrides map[int]listOverride
	// definition is the numbering definition that applies (resolve).
	definition *abstractList
}

// wordLists are the numbering definitions of a document, and the numbering that
// its styles set.
type wordLists struct {
	lists     map[string]*numberedList
	abstracts map[string]*abstractList
	styles    map[string]*rawStyle
}

// readWordLists reads numbering.xml. It keeps what it has when the XML is
// malformed.
func readWordLists(numberingXML []byte, styles map[string]*rawStyle) *wordLists {
	w := &wordLists{lists: map[string]*numberedList{}, abstracts: map[string]*abstractList{}, styles: styles}
	var order []string
	d := xml.NewDecoder(bytes.NewReader(numberingXML))
	for {
		tok, err := d.Token()
		if err != nil {
			w.resolve(order)
			return w
		}
		t, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch t.Name.Local {
		case "abstractNum":
			// An error is met again by the next token, which ends the reading.
			id := attrLocalVal(t, "abstractNumId")
			order = append(order, id)
			_ = w.readAbstract(d, id)
		case "num":
			_ = w.readList(d, attrLocalVal(t, "numId"))
		}
	}
}

// children calls f for each child of the element whose start tag d has just read.
// f reads the child up to its end tag.
func children(d *xml.Decoder, f func(xml.StartElement) error) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := f(t); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

func (w *wordLists) readAbstract(d *xml.Decoder, id string) error {
	a := &abstractList{}
	for i := range a.levels {
		a.levels[i] = newListLevel(i)
	}
	w.abstracts[id] = a
	return children(d, func(t xml.StartElement) error {
		switch t.Name.Local {
		case "styleLink":
			a.styleLink = attrLocalVal(t, "val")
		case "numStyleLink":
			a.numStyleLink = attrLocalVal(t, "val")
		case "lvl":
			i, level, err := readListLevel(d, t)
			if err == nil && i >= 0 {
				a.levels[i] = level
			}
			return err
		}
		return d.Skip()
	})
}

func (w *wordLists) readList(d *xml.Decoder, id string) error {
	list := &numberedList{overrides: map[int]listOverride{}}
	err := children(d, func(t xml.StartElement) error {
		switch t.Name.Local {
		case "abstractNumId":
			list.abstract = attrLocalVal(t, "val")
		case "lvlOverride":
			at := levelIndex(attrLocalVal(t, "ilvl"))
			o := listOverride{start: -1}
			err := children(d, func(t xml.StartElement) error {
				switch t.Name.Local {
				case "startOverride":
					if n, err := strconv.Atoi(attrLocalVal(t, "val")); err == nil {
						o.start = n
					}
				case "lvl":
					_, level, err := readListLevel(d, t)
					o.level, o.hasLevel = level, true
					return err
				}
				return d.Skip()
			})
			if at >= 0 {
				list.overrides[at] = o
			}
			return err
		}
		return d.Skip()
	})
	w.lists[id] = list
	return err
}

// levelIndex is a w:ilvl value, and -1 for one that is no level.
func levelIndex(value string) int {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n >= listLevels {
		return -1
	}
	return n
}

// newListLevel is the level at index i as it is where the file sets nothing.
func newListLevel(i int) listLevel { return listLevel{format: "decimal", restart: i} }

// maxWrappers bounds how deep a level is read into mc:AlternateContent, which has
// a choice or a fallback in it.
const maxWrappers = 4

// maxLevelText bounds the text of a level, which each item repeats. A longer one is
// read as a level without a number.
const maxLevelText = 255

// readListLevel reads a <w:lvl> up to its end tag, and returns it with its index.
// A level without an index, as some programs write it, is the first one.
func readListLevel(d *xml.Decoder, start xml.StartElement) (int, listLevel, error) {
	index := attrLocalVal(start, "ilvl")
	i := levelIndex(index)
	if index == "" {
		i = 0
	}
	level := newListLevel(max(i, 0))
	formatRead, wrappers := false, 0
	var read func(t xml.StartElement) error
	read = func(t xml.StartElement) error {
		value := attrLocalVal(t, "val")
		switch t.Name.Local {
		case "start":
			level.start, _ = strconv.Atoi(value)
		case "numFmt":
			// Word writes a format of its own first, and a common one after it
			// for other programs. The first is the one that Word shows.
			if !formatRead {
				level.format, formatRead = value, true
			}
		case "lvlText":
			if len(value) <= maxLevelText {
				level.text = value
			}
		case "lvlRestart":
			if n, err := strconv.Atoi(value); err == nil {
				level.restart = n
			}
		case "isLgl":
			level.legal = value != "0" && value != "false" && value != "off"
		case "pStyle":
			level.style = value
		case "AlternateContent", "Choice", "Fallback":
			if wrappers < maxWrappers {
				wrappers++
				defer func() { wrappers-- }()
				return children(d, read)
			}
		}
		return d.Skip()
	}
	err := children(d, read)
	return i, level, err
}

// resolve finds the definition of each list. One that links to a numbering style
// has the definition of that style.
func (w *wordLists) resolve(order []string) {
	byStyle := map[string]*abstractList{}
	for _, id := range order {
		if a := w.abstracts[id]; a.styleLink != "" && byStyle[a.styleLink] == nil {
			byStyle[a.styleLink] = a
		}
	}
	for _, list := range w.lists {
		list.definition = w.abstracts[list.abstract]
		if list.definition == nil || list.definition.numStyleLink == "" {
			continue
		}
		if linked := byStyle[list.definition.numStyleLink]; linked != nil {
			list.definition = linked
		}
	}
}

// ofParagraph is the list that a paragraph is in, by its own numbering or else by
// the one of its style, and its level there. The list is nil for a paragraph
// without a numbering.
func (w *wordLists) ofParagraph(own numRef, styleID string) (*numberedList, int) {
	if own.off() {
		return nil, 0
	}
	inherited, from := w.ofStyle(styleID)
	id := own.numID
	if id == "" {
		id = inherited.numID
	}
	list := w.lists[id]
	if list == nil || list.definition == nil {
		return nil, 0
	}
	level := own.level
	if level < 0 && own.numID == "" {
		level = list.definition.levelOfStyle(from, inherited.level)
	}
	return list, max(level, 0)
}

// ofStyle is the numbering that a style sets, its own or an inherited one, and the
// style that sets it.
func (w *wordLists) ofStyle(id string) (numRef, string) {
	for range maxStyleLinks {
		s := w.styles[id]
		if s == nil {
			break
		}
		if s.num.numID != "" {
			return s.num, id
		}
		id = s.basedOn
	}
	return numRef{level: -1}, ""
}

// levelOfStyle is the level of the paragraphs of a style: the one that the
// definition links to it, or else set, the one that the style itself has.
func (a *abstractList) levelOfStyle(styleID string, set int) int {
	for i, level := range a.levels {
		if level.style == styleID {
			return i
		}
	}
	return set
}

// listCounter counts the paragraphs of the lists in one part.
type listCounter struct {
	lists  *wordLists
	counts map[*abstractList]*levelCounts
	// started are the levels whose start override a list has used.
	started map[startedLevel]bool
}

type startedLevel struct {
	list  *numberedList
	level int
}

// levelCounts is the number of the last paragraph of each level, and whether there
// was one since the level started again.
type levelCounts struct {
	number [listLevels]int
	open   [listLevels]bool
}

// newListCounter returns nil for a document without lists.
func newListCounter(lists *wordLists) *listCounter {
	if lists == nil {
		return nil
	}
	return &listCounter{lists: lists, counts: map[*abstractList]*levelCounts{}, started: map[startedLevel]bool{}}
}

// next counts a paragraph and returns the number that Word shows before it. It is
// empty for a paragraph without a numbering, for a bullet, and for a kind of
// number that is not known here. Each paragraph of a part counts, also an empty
// one and a heading. A paragraph whose mark is deleted is a part of the next one.
func (c *listCounter) next(styleID, rawParaProps string) string {
	if c == nil || paragraphHasDeletedMark(rawParaProps) {
		return ""
	}
	list, at := c.lists.ofParagraph(paragraphNumbering(rawParaProps), styleID)
	if list == nil {
		return ""
	}
	n := c.counts[list.definition]
	if n == nil {
		n = &levelCounts{}
		c.counts[list.definition] = n
	}
	levels := list.definition.levels
	for i, o := range list.overrides {
		if o.hasLevel {
			levels[i] = o.level
		}
	}
	override, has := list.overrides[at]
	first := startedLevel{list, at}
	switch {
	case has && override.start >= 0 && !c.started[first]:
		c.started[first] = true
		n.number[at] = override.start
	case n.open[at]:
		n.number[at]++
	default:
		n.number[at] = levels[at].start
	}
	n.open[at] = true
	for i := at + 1; i < listLevels; i++ {
		if at < levels[i].restart {
			n.open[i] = false
		}
	}
	return numberText(levels, n, at)
}

// numberText is the text of the level at, with the numbers of the levels in it.
func numberText(levels [listLevels]listLevel, n *levelCounts, at int) string {
	level := levels[at]
	if level.format == "bullet" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(level.text); i++ {
		if level.text[i] != '%' || i+1 >= len(level.text) || level.text[i+1] < '1' || level.text[i+1] > '9' {
			b.WriteByte(level.text[i])
			continue
		}
		i++
		of := int(level.text[i] - '1')
		if of > at {
			continue
		}
		number, format := n.number[of], levels[of].format
		if !n.open[of] {
			number = levels[of].start
		}
		if level.legal && format != "none" {
			format = "decimal"
		}
		text, ok := wordNumber(format, number)
		if !ok {
			return ""
		}
		b.WriteString(text)
	}
	return strings.TrimSpace(b.String())
}

// wordNumber writes n in a number format of Word (ECMA-376-1 §17.18.59). ok is false
// for a format that is not known here, such as one in words.
func wordNumber(format string, n int) (text string, ok bool) {
	switch format {
	case "none":
		return "", true
	case "decimal":
		return strconv.Itoa(n), true
	case "decimalZero":
		if n >= 0 && n < 10 {
			return "0" + strconv.Itoa(n), true
		}
		return strconv.Itoa(n), true
	case "lowerRoman":
		return model.NumberLowerRoman.Number(n), true
	case "upperRoman":
		return model.NumberUpperRoman.Number(n), true
	case "lowerLetter":
		return wordLetter('a', n)
	case "upperLetter":
		return wordLetter('A', n)
	}
	return "", false
}

// maxLetters bounds the repetition of a letter, which a crafted file can ask for.
const maxLetters = 30

// wordLetter writes n as a letter from first. After z, Word repeats it: aa, bb.
func wordLetter(first byte, n int) (string, bool) {
	if n < 1 || n > 26*maxLetters {
		return "", false
	}
	return strings.Repeat(string(first+byte((n-1)%26)), (n-1)/26+1), true
}

// paragraphNumbering reads the numbering in the properties of a paragraph. Those
// before a tracked change (w:pPrChange) are not its own.
func paragraphNumbering(rawParaProps string) numRef {
	ref := numRef{level: -1}
	if !paraHasNumbering(rawParaProps) {
		return ref
	}
	d := xml.NewDecoder(strings.NewReader(rawParaProps))
	if _, err := d.Token(); err != nil {
		return ref
	}
	_ = children(d, func(t xml.StartElement) error {
		if t.Name.Local != "numPr" {
			return d.Skip()
		}
		ref.set = true
		return children(d, func(t xml.StartElement) error {
			switch t.Name.Local {
			case "numId":
				ref.numID = attrLocalVal(t, "val")
			case "ilvl":
				ref.level = levelIndex(attrLocalVal(t, "val"))
			}
			return d.Skip()
		})
	})
	return ref
}
