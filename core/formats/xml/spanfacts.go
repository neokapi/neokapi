package xml

import (
	"encoding/xml"
	"strings"

	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// spanFact is what the start tag of an inline element declares about its
// words: their language, their role, or both.
type spanFact struct {
	language string
	role     model.SpanRole
}

const (
	nsXHTML   = "http://www.w3.org/1999/xhtml"
	nsDocBook = "http://docbook.org/ns/docbook"
	// nsDITAArch is the namespace of the DITAArchVersion attribute that a DITA
	// document has on its root element.
	nsDITAArch = "http://dita.oasis-open.org/architecture/2005/"
)

// docBookRoles are the DocBook inline elements whose words play a role a span
// rule can target. The code ones are those that the DocBook stylesheets write
// as <code>, <kbd> or <samp>.
var docBookRoles = map[string]model.SpanRole{
	"quote":     model.SpanRoleQuotation,
	"citation":  model.SpanRoleCitation,
	"citetitle": model.SpanRoleCitation,

	"classname": model.SpanRoleCode, "code": model.SpanRoleCode, "command": model.SpanRoleCode,
	"computeroutput": model.SpanRoleCode, "constant": model.SpanRoleCode, "envar": model.SpanRoleCode,
	"exceptionname": model.SpanRoleCode, "filename": model.SpanRoleCode, "function": model.SpanRoleCode,
	"interfacename": model.SpanRoleCode, "literal": model.SpanRoleCode, "markup": model.SpanRoleCode,
	"methodname": model.SpanRoleCode, "option": model.SpanRoleCode, "parameter": model.SpanRoleCode,
	"prompt": model.SpanRoleCode, "returnvalue": model.SpanRoleCode, "sgmltag": model.SpanRoleCode,
	"structfield": model.SpanRoleCode, "structname": model.SpanRoleCode, "symbol": model.SpanRoleCode,
	"systemitem": model.SpanRoleCode, "tag": model.SpanRoleCode, "token": model.SpanRoleCode,
	"type": model.SpanRoleCode, "userinput": model.SpanRoleCode, "varname": model.SpanRoleCode,
}

// ditaRoles are the DITA phrase elements whose words play a role a span rule
// can target: <q>, <cite>, and the elements of the programming and software
// domains that hold code, names in code, and what a person types or a system
// prints.
var ditaRoles = map[string]model.SpanRole{
	"q":    model.SpanRoleQuotation,
	"cite": model.SpanRoleCitation,

	"apiname": model.SpanRoleCode, "cmdname": model.SpanRoleCode, "codeph": model.SpanRoleCode,
	"filepath": model.SpanRoleCode, "option": model.SpanRoleCode, "parmname": model.SpanRoleCode,
	"synph": model.SpanRoleCode, "systemoutput": model.SpanRoleCode, "userinput": model.SpanRoleCode,
	"varname": model.SpanRoleCode,
}

// vocabulary returns the role an element name has in one of the vocabularies
// the reader knows, "" for none.
type vocabulary func(name string) model.SpanRole

func docBook(name string) model.SpanRole { return docBookRoles[name] }
func dita(name string) model.SpanRole    { return ditaRoles[name] }

// vocabularyOfNamespace is the vocabulary of an element's namespace, nil for
// another one.
func vocabularyOfNamespace(uri string) vocabulary {
	switch uri {
	case nsXHTML:
		return spanmarkup.RoleOf
	case nsDocBook:
		return docBook
	}
	return nil
}

// vocabularyOfDoctype is the vocabulary whose public identifier a document
// type declaration has, nil for another one. DocBook 4 and DITA have no
// namespace, so the elements alone do not identify them.
func vocabularyOfDoctype(directive string) vocabulary {
	if !strings.HasPrefix(directive, "DOCTYPE") {
		return nil
	}
	switch {
	case strings.Contains(directive, "//DTD DocBook"):
		return docBook
	case strings.Contains(directive, "//DTD DITA"):
		return dita
	case strings.Contains(directive, "//DTD XHTML"):
		return spanmarkup.RoleOf
	}
	return nil
}

// noteVocabulary records the vocabulary of a document from its root element,
// when the document type declaration gave none.
func (s *xmlParseState) noteVocabulary(root xml.StartElement) {
	if s.vocabulary != nil {
		return
	}
	for _, a := range root.Attr {
		if a.Name.Space == nsDITAArch {
			s.vocabulary = dita
			return
		}
	}
}

// inlineFact reads what an inline element's start tag declares about its
// words: xml:lang, and the role that the element has in its vocabulary.
func (s *xmlParseState) inlineFact(t xml.StartElement, attrs map[string]string) spanFact {
	f := spanFact{language: spanmarkup.Language(attrs["xml:lang"])}
	v := vocabularyOfNamespace(t.Name.Space)
	if v == nil && t.Name.Space == "" {
		v = s.vocabulary
	}
	if v != nil {
		f.role = v(t.Name.Local)
	}
	return f
}

// noteFact keeps what the inline code id declares, for the block that the
// frame's runs become.
func (f *elementFrame) noteFact(id string, fact spanFact) {
	if fact == (spanFact{}) {
		return
	}
	if f.spanFacts == nil {
		f.spanFacts = map[string]spanFact{}
	}
	f.spanFacts[id] = fact
}

// markSpanFacts records the frame's span facts on the block made from its
// runs.
func (f *elementFrame) markSpanFacts(b *model.Block) {
	if len(f.spanFacts) == 0 {
		return
	}
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		fact := f.spanFacts[open.ID]
		b.MarkSpanLanguage(inner, fact.language)
		b.MarkSpanRole(inner, fact.role)
	})
}
