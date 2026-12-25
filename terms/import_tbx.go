package terms

import (
	"cmp"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
)

// TBXImportOptions controls how a TBX document is interpreted.
type TBXImportOptions struct {
	// DefaultStatus is applied to terms that carry no recognizable status note.
	// When empty, model.TermApproved is used.
	DefaultStatus model.TermStatus
	// Domain assigns a fallback domain to concepts that do not declare a
	// subjectField descrip of their own.
	Domain string
	// Source sets the TermSource for imported concepts ("terminology" or
	// "brand_vocabulary"). Empty leaves it unset.
	Source termtypes.TermSource
}

// --- Permissive XML structures covering both TBX dialects ---------------------
//
// TBX-Basic / TBX v3:  <tbx><text><body><conceptEntry><langSec><termSec><term>
// Legacy MARTIF/2008:  <martif><text><body><termEntry><langSet><tig|ntig><term>
//
// The structs below tolerate either root and either entry/lang/term nesting,
// so a single decode pass handles both dialects.

type tbxDocument struct {
	XMLName xml.Name    `xml:"tbx"`
	Text    tbxTextBody `xml:"text"`
}

type tbxMartif struct {
	XMLName xml.Name    `xml:"martif"`
	Text    tbxTextBody `xml:"text"`
}

type tbxTextBody struct {
	Body tbxBody `xml:"body"`
}

type tbxBody struct {
	// conceptEntry (TBX v3) and termEntry (MARTIF) are both collected.
	ConceptEntries []tbxEntry `xml:"conceptEntry"`
	TermEntries    []tbxEntry `xml:"termEntry"`
}

// tbxEntry models both <conceptEntry> and <termEntry>.
type tbxEntry struct {
	ID string `xml:"id,attr"`
	// concept-level descriptions: <descrip type="definition">, type="subjectField"
	Descrips    []tbxDescrip    `xml:"descrip"`
	DescripGrps []tbxDescripGrp `xml:"descripGrp"`
	// Both langSec (TBX v3) and langSet (MARTIF) are captured.
	LangSecs []tbxLangSec `xml:"langSec"`
	LangSets []tbxLangSec `xml:"langSet"`
}

// tbxDescripGrp wraps a descrip in MARTIF concept entries.
type tbxDescripGrp struct {
	Descrips []tbxDescrip `xml:"descrip"`
}

type tbxDescrip struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// tbxLangSec models both <langSec> and <langSet>.
type tbxLangSec struct {
	Lang string `xml:"lang,attr"` // xml:lang attribute
	// termSec (TBX v3); tig / ntig (MARTIF). All captured.
	TermSecs []tbxTermSec `xml:"termSec"`
	Tigs     []tbxTermSec `xml:"tig"`
	Ntigs    []tbxTermSec `xml:"ntig"`
}

// tbxTermSec models <termSec>, <tig> and <ntig>.
type tbxTermSec struct {
	Term      string        `xml:"term"`
	TermNotes []tbxTermNote `xml:"termNote"`
	// MARTIF ntig nests term + notes inside a <termGrp>.
	TermGrp *tbxTermGrp `xml:"termGrp"`
	// MARTIF descripGrp can also carry termNotes at this level.
	Descrips []tbxDescrip `xml:"descrip"`
}

type tbxTermGrp struct {
	Term      string        `xml:"term"`
	TermNotes []tbxTermNote `xml:"termNote"`
}

type tbxTermNote struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// ImportTBX reads a TBX (ISO 30042) document and imports its concepts.
// It detects the dialect from the root element (<tbx> for TBX-Basic/v3,
// <martif> for legacy TBX 2008/MARTIF) and maps each conceptEntry/termEntry
// to a terms store Concept. The terms are added to those of the store
// (ImportResult).
func ImportTBX(ctx context.Context, tb Terminology, reader io.Reader, opts TBXImportOptions) (ImportResult, error) {
	rows, err := ParseTBX(reader, opts)
	if err != nil {
		return ImportResult{}, err
	}
	return writeRows(ctx, tb, rows)
}

// ParseTBX reads a TBX document into concepts, without writing any. An
// entry's id is its conceptEntry or termEntry id, or ImportID of its first
// term when it has none.
func ParseTBX(reader io.Reader, opts TBXImportOptions) ([]ImportRow, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read TBX: %w", err)
	}

	entries, err := decodeTBX(data)
	if err != nil {
		return nil, err
	}

	defaultStatus := opts.DefaultStatus
	if defaultStatus == "" {
		defaultStatus = model.TermApproved
	}

	var rows []ImportRow
	for position, entry := range entries {
		concept := termtypes.Concept{
			ID:     strings.TrimSpace(entry.ID),
			Domain: opts.Domain,
			Source: opts.Source,
		}

		// Concept-level descriptions (definition, subjectField).
		for _, d := range collectConceptDescrips(entry) {
			switch strings.ToLower(strings.TrimSpace(d.Type)) {
			case "definition":
				if v := strings.TrimSpace(d.Value); v != "" {
					concept.Definition = v
				}
			case "subjectfield":
				if v := strings.TrimSpace(d.Value); v != "" {
					concept.Domain = v
				}
			case strings.ToLower(tbxDoNotTranslateDescripType):
				concept.DoNotTranslate = strings.EqualFold(strings.TrimSpace(d.Value), "true")
			case strings.ToLower(tbxAdvisoryDescripType):
				concept.Advisory = strings.EqualFold(strings.TrimSpace(d.Value), "true")
			case strings.ToLower(tbxTextScopeDescripType):
				concept.SetTextScope(strings.TrimSpace(d.Value))
			}
		}

		var assumed []bool
		for _, lang := range append(append([]tbxLangSec{}, entry.LangSecs...), entry.LangSets...) {
			locale := model.LocaleID(strings.TrimSpace(lang.Lang))
			for _, ts := range collectTermSecs(lang) {
				term := buildTerm(ts, locale)
				if term.Text == "" {
					continue
				}
				assumed = append(assumed, term.Status == "")
				term.Status = cmp.Or(term.Status, defaultStatus)
				concept.Terms = append(concept.Terms, term)
			}
		}

		if len(concept.Terms) == 0 {
			// Skip entries that yielded no usable terms.
			continue
		}
		row := rowOf(position+1, concept)
		row.assumed = assumed
		rows = append(rows, row)
	}
	return rows, nil
}

// decodeTBX parses the document under either supported root element.
func decodeTBX(data []byte) ([]tbxEntry, error) {
	root := detectRoot(data)
	switch root {
	case "tbx":
		var doc tbxDocument
		if err := xml.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("parse TBX document: %w", err)
		}
		return append(append([]tbxEntry{}, doc.Text.Body.ConceptEntries...), doc.Text.Body.TermEntries...), nil
	case "martif":
		var doc tbxMartif
		if err := xml.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("parse MARTIF document: %w", err)
		}
		return append(append([]tbxEntry{}, doc.Text.Body.TermEntries...), doc.Text.Body.ConceptEntries...), nil
	default:
		return nil, fmt.Errorf("unrecognized TBX root element %q (expected <tbx> or <martif>)", root)
	}
}

// detectRoot returns the local name of the first start element, validating the
// XML is at least well-formed up to the root.
func detectRoot(data []byte) string {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name.Local
		}
	}
}

// collectConceptDescrips gathers concept-level descrips, flattening any
// descripGrp wrappers used by MARTIF.
func collectConceptDescrips(entry tbxEntry) []tbxDescrip {
	descrips := append([]tbxDescrip{}, entry.Descrips...)
	for _, grp := range entry.DescripGrps {
		descrips = append(descrips, grp.Descrips...)
	}
	return descrips
}

// collectTermSecs gathers all term sections in a language section across the
// TBX v3 (termSec) and MARTIF (tig/ntig) spellings.
func collectTermSecs(lang tbxLangSec) []tbxTermSec {
	secs := append([]tbxTermSec{}, lang.TermSecs...)
	secs = append(secs, lang.Tigs...)
	secs = append(secs, lang.Ntigs...)
	return secs
}

// buildTerm converts a parsed term section into a terms store Term, without a status
// when the section gives none.
func buildTerm(ts tbxTermSec, locale model.LocaleID) termtypes.Term {
	text := strings.TrimSpace(ts.Term)
	notes := ts.TermNotes
	// MARTIF ntig nests the term and notes within a termGrp.
	if ts.TermGrp != nil {
		if text == "" {
			text = strings.TrimSpace(ts.TermGrp.Term)
		}
		notes = append(notes, ts.TermGrp.TermNotes...)
	}

	term := termtypes.Term{
		Text:   text,
		Locale: locale,
	}

	for _, n := range notes {
		val := strings.TrimSpace(n.Value)
		if val == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(n.Type)) {
		case "partofspeech", "grammaticalcategory":
			term.PartOfSpeech = val
		case "grammaticalgender", "gender":
			term.Gender = val
		case "administrativestatus", "normativeauthorization", "status":
			if s := parseTBXStatus(val); s != "" {
				term.Status = s
			}
		case "usagenote", "note", "geographicalusage":
			if term.Note == "" {
				term.Note = val
			}
		case strings.ToLower(tbxFormNoteType):
			term.Forms = append(term.Forms, val)
		}
	}

	return term
}

// tbxFormNoteType is the local termNote a term's declared surface form travels
// in, one note per form. TBX has no data category for an inflected form: its
// termType "variant" names another designation of the concept, which a form is
// not. The x- prefix marks a category private to this producer, and a reader
// that does not know it skips the note, as ImportTBX does with every note it
// does not recognise.
const tbxFormNoteType = "x-surfaceForm"

// tbxDoNotTranslateDescripType is the local concept descrip the do-not-translate
// flag travels in, with the value "true". TBX has no data category for a
// designation that stays the same string in every language. The x- prefix marks
// a category private to this producer, and a reader that does not know it skips
// the descrip.
const tbxDoNotTranslateDescripType = "x-doNotTranslate"

// tbxAdvisoryDescripType is the local concept descrip that marks a concept's
// rules advisory: a use of its forbidden terms reports without failing.
const tbxAdvisoryDescripType = "x-advisory"

// tbxTextScopeDescripType is the local concept descrip that names where in a
// text the concept's rules apply (Concept.TextScope): prose, code or heading.
const tbxTextScopeDescripType = "x-textScope"

// parseTBXStatus maps TBX administrativeStatus / normativeAuthorization values
// (and a few plain status spellings) onto the terms store status vocabulary.
func parseTBXStatus(s string) model.TermStatus {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "preferredterm-admn-sts", "preferred", "preferredterm", "standardizedterm":
		return model.TermPreferred
	case "admittedterm-admn-sts", "admitted", "admittedterm":
		return model.TermAdmitted
	case "approvedterm-admn-sts", "approved", "approvedterm":
		return model.TermApproved
	case "deprecatedterm-admn-sts", "deprecated", "deprecatedterm":
		return model.TermDeprecated
	case "supersededterm-admn-sts", "superseded", "supersededterm":
		// No distinct "superseded" status in the terms store vocabulary;
		// the closest semantic match is "deprecated".
		return model.TermDeprecated
	case "forbiddenterm-admn-sts", "forbidden", "forbiddenterm", "prohibited":
		return model.TermForbidden
	case "proposedterm-admn-sts", "proposed", "proposedterm":
		return model.TermProposed
	default:
		return ""
	}
}
