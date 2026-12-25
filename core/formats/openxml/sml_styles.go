package openxml

import (
	"archive/zip"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// cellStyles resolves a worksheet cell's style index to the number-format
// code it displays through (ECMA-376 Part 1 §18.8.10 cellXfs, §18.8.31
// numFmts), together with the workbook's date epoch.
//
// A cell carries `s`, an index into the stylesheet's cellXfs; the xf at that
// index names a numFmtId; the id is either a custom code declared under
// numFmts or one of the built-in ids of §18.8.30. The font, the fill and the
// alignment of the same xf say how the cell looks (sml_appearance.go).
type cellStyles struct {
	// numFmts maps a custom numFmtId to its format code.
	numFmts map[int]string
	// xfs holds the entries of cellXfs, by style index, and fonts and fills what
	// they name by number.
	xfs   []cellXf
	fonts []smlFont
	fills []smlFill
	// palette is the workbook's own colours, by number, nil for the usual ones.
	palette []model.Color
	theme   theme
	looks   memo[int, cellLook]
	// date1904 is the workbook's epoch switch (<workbookPr date1904="1"/>).
	date1904 bool
}

// formatCode returns the number-format code for a cell style index: the
// custom code the xf names, the built-in code for a built-in id, and General
// for an index or id the stylesheet does not carry. ok is false when the id
// is a built-in the renderer has no invariant code for (the East Asian and
// Thai calendar ids), so the caller shows the stored value.
func (s *cellStyles) formatCode(styleIdx string) (code string, ok bool) {
	if s == nil || styleIdx == "" {
		return numFmtGeneral, true
	}
	idx, err := strconv.Atoi(strings.TrimSpace(styleIdx))
	if err != nil || idx < 0 || idx >= len(s.xfs) {
		return numFmtGeneral, true
	}
	return s.numFmtCode(s.xfs[idx].numFmt)
}

// numFmtCode resolves a numFmtId: custom declarations win over the built-in
// table, as the stylesheet may redefine a built-in id.
func (s *cellStyles) numFmtCode(id int) (string, bool) {
	if code, ok := s.numFmts[id]; ok {
		return code, true
	}
	if code, ok := builtInNumFmt(id); ok {
		return code, true
	}
	return numFmtGeneral, false
}

// parseCellStyles reads the workbook's stylesheet and epoch. A workbook with
// no stylesheet yields a resolver that answers General for every cell.
func parseCellStyles(zr *zip.Reader, info *containerInfo) *cellStyles {
	s := &cellStyles{numFmts: map[int]string{}}
	s.date1904 = parseDate1904(zr, info.mainDocumentPart)
	if f := zipFileByName(zr, info.related(info.mainDocumentPart, relTypeTheme)); f != nil {
		if data, err := readZipFile(f); err == nil {
			s.theme = parseTheme(data)
		}
	}

	f := zipFileByName(zr, info.related(info.mainDocumentPart, relTypeStyles))
	if f == nil {
		return s
	}
	rc, err := safeio.DefaultZipLimits.OpenXML(f)
	if err != nil {
		return s
	}
	defer rc.Close()
	s.parseStylesheet(rc)
	return s
}

// parseStylesheet collects the number formats, fonts, fills, cell formats and
// palette of a stylesheet part. Other lists hold the same elements and are
// skipped: a cell's `s` indexes cellXfs and never cellStyleXfs, and a <dxf> is part
// of a conditional format. A malformed part keeps whatever was read before the
// error.
func (s *cellStyles) parseStylesheet(r io.Reader) {
	d := xml.NewDecoder(r)
	// list is the list being read, one of those below, or "".
	list := ""
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) || err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if list == "" {
				switch t.Name.Local {
				case "numFmts", "fonts", "fills", "cellXfs", "indexedColors":
					list = t.Name.Local
				}
				continue
			}
			if !s.readEntry(list, t.Name.Local, attrsOf(t)) {
				list = "" // the rest of the list is passed over
			}
		case xml.EndElement:
			if t.Name.Local == list {
				list = ""
			}
		}
	}
}

// mostStyles is how many entries of a list of the stylesheet are kept. Excel
// takes no more than 65,490 cell formats.
const mostStyles = 1 << 16

// readEntry takes one element of a list of the stylesheet, or of an entry of it,
// and reports whether there is room for more.
func (s *cellStyles) readEntry(list, name string, a attrs) bool {
	number := func(name string) int {
		n, err := strconv.Atoi(a(name))
		if err != nil {
			return 0
		}
		return n
	}
	switch list {
	case "numFmts":
		if id, err := strconv.Atoi(a("numFmtId")); err == nil && name == "numFmt" {
			s.numFmts[id] = a("formatCode")
		}
	case "fonts":
		if name == "font" {
			if len(s.fonts) == mostStyles {
				return false
			}
			s.fonts = append(s.fonts, smlFont{})
		} else if n := len(s.fonts); n > 0 {
			s.fonts[n-1].read(name, a)
		}
	case "fills":
		if name == "fill" {
			if len(s.fills) == mostStyles {
				return false
			}
			s.fills = append(s.fills, smlFill{})
		} else if n := len(s.fills); n > 0 {
			switch f := &s.fills[n-1]; name {
			case "patternFill":
				f.pattern = cmp.Or(a("patternType"), "none")
			case "fgColor":
				f.fore = readSMLColor(a)
			case "bgColor":
				f.by = readSMLColor(a)
			}
		}
	case "cellXfs":
		if name == "xf" {
			if len(s.xfs) == mostStyles {
				return false
			}
			s.xfs = append(s.xfs, cellXf{numFmt: number("numFmtId"), font: number("fontId"), fill: number("fillId")})
		} else if n := len(s.xfs); n > 0 && name == "alignment" {
			s.xfs[n-1].align, s.xfs[n-1].order = a("horizontal"), a("readingOrder")
		}
	case "indexedColors":
		if name == "rgbColor" {
			s.palette = append(s.palette, readSMLColor(a).value)
			return len(s.palette) < smlSystemText
		}
	}
	return true
}

// workbookPrRE finds the workbook properties element; date1904 is one of its
// attributes.
var workbookPrRE = regexp.MustCompile(`<workbookPr\b[^>]*>`)

// parseDate1904 reads the epoch switch from the workbook part. Absent element,
// absent attribute, or an unreadable part all mean the 1900 system.
func parseDate1904(zr *zip.Reader, workbook string) bool {
	f := zipFileByName(zr, workbook)
	if f == nil {
		return false
	}
	data, err := safeio.DefaultZipLimits.ReadXML(f)
	if err != nil {
		return false
	}
	tag := workbookPrRE.Find(data)
	if tag == nil {
		return false
	}
	return xsdBoolean(attrFromTag(string(tag), "date1904"))
}

// xsdBoolean reads an XML Schema boolean: "1" and "true" are true.
func xsdBoolean(v string) bool {
	switch strings.TrimSpace(v) {
	case "1", "true":
		return true
	}
	return false
}

// epoch1904 reports the workbook's date system; a workbook without a
// stylesheet resolver counts from 1900.
func (s *cellStyles) epoch1904() bool {
	return s != nil && s.date1904
}
