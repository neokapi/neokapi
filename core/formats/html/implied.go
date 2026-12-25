package html

import "golang.org/x/net/html/atom"

// HTML lets a page leave out many end tags: `<li>` ends the item before it, and
// `</ul>` ends the item that is open in it (HTML §13.1.2.4 and §13.2.6.4). These
// are the rules for a page that is read tag by tag. The parser behind the DOM
// reader follows the same ones.

// elements is a set of the elements that the rules name. One that they don't name is
// in no set.
type elements uint64

const (
	elAddress elements = 1 << iota
	elApplet
	elArticle
	elAside
	elBlockquote
	elBody
	elButton
	elCaption
	elCenter
	elColgroup
	elDatalist
	elDd
	elDetails
	elDialog
	elDir
	elDiv
	elDl
	elDt
	elFieldset
	elFigcaption
	elFigure
	elFooter
	elForm
	elHead
	elHeader
	elHeading // h1 to h6
	elHgroup
	elHTML
	elLi
	elListing
	elMain
	elMarquee
	elMenu
	elNav
	elObject
	elOl
	elOptgroup
	elOption
	elP
	elPre
	elRb
	elRp
	elRt
	elRtc
	elRuby
	elSearch
	elSection
	elSelect
	elSummary
	elTable
	elTbody
	elTd
	elTemplate
	elTfoot
	elTh
	elThead
	elTr
	elUl
)

var elementOf = map[atom.Atom]elements{
	atom.Address: elAddress, atom.Applet: elApplet, atom.Article: elArticle, atom.Aside: elAside,
	atom.Blockquote: elBlockquote, atom.Body: elBody, atom.Button: elButton, atom.Caption: elCaption,
	atom.Center: elCenter, atom.Colgroup: elColgroup, atom.Datalist: elDatalist, atom.Dd: elDd,
	atom.Details: elDetails, atom.Dialog: elDialog, atom.Dir: elDir, atom.Div: elDiv, atom.Dl: elDl,
	atom.Dt: elDt, atom.Fieldset: elFieldset, atom.Figcaption: elFigcaption, atom.Figure: elFigure,
	atom.Footer: elFooter, atom.Form: elForm, atom.Head: elHead, atom.Header: elHeader, atom.H1: elHeading,
	atom.H2: elHeading, atom.H3: elHeading, atom.H4: elHeading, atom.H5: elHeading, atom.H6: elHeading,
	atom.Hgroup: elHgroup, atom.Html: elHTML, atom.Li: elLi, atom.Listing: elListing, atom.Main: elMain,
	atom.Marquee: elMarquee, atom.Menu: elMenu, atom.Nav: elNav, atom.Object: elObject, atom.Ol: elOl,
	atom.Optgroup: elOptgroup, atom.Option: elOption, atom.P: elP, atom.Pre: elPre, atom.Rb: elRb,
	atom.Rp: elRp, atom.Rt: elRt, atom.Rtc: elRtc, atom.Ruby: elRuby, atom.Search: elSearch,
	atom.Section: elSection, atom.Select: elSelect, atom.Summary: elSummary, atom.Table: elTable,
	atom.Tbody: elTbody, atom.Td: elTd, atom.Template: elTemplate, atom.Tfoot: elTfoot, atom.Th: elTh,
	atom.Thead: elThead, atom.Tr: elTr, atom.Ul: elUl,
}

const (
	cells     = elTd | elTh | elCaption | elColgroup
	sections  = elThead | elTbody | elTfoot
	rubyParts = elRb | elRp | elRt | elRtc

	// blockEnds are the elements whose end tag ends everything that is open in
	// them. The end tag of any other element ends only that one, and only when it
	// is the innermost.
	blockEnds = elAddress | elApplet | elArticle | elAside | elBlockquote | elBody | elCaption | elCenter |
		elColgroup | elDd | elDetails | elDialog | elDir | elDiv | elDl | elDt | elFieldset | elFigcaption |
		elFigure | elFooter | elForm | elHead | elHeader | elHeading | elHgroup | elHTML | elLi | elListing |
		elMain | elMarquee | elMenu | elNav | elObject | elOl | elOptgroup | elOption | elP | elPre | elRuby |
		elSearch | elSection | elSelect | elSummary | elTable | elTbody | elTd | elTfoot | elTh | elThead |
		elTr | elUl

	// scopeStops are the elements an end tag inside of them doesn't reach out of,
	// unless it is the end tag of a part of the table around it.
	scopeStops = elApplet | elCaption | elHTML | elMarquee | elObject | elTable | elTd | elTemplate | elTh
	tableStops = elTable | elTemplate | elHTML
	// buttonStops are the ones a paragraph's end tag doesn't reach out of.
	buttonStops = scopeStops | elButton
	itemStops   = scopeStops | elOl | elUl
	// impliedEnds are the elements that end by themselves where the form around
	// them ends.
	impliedEnds = elDd | elDt | elLi | elOptgroup | elOption | elP | rubyParts
	// startStops keep a list item open around them when the next one starts.
	startStops = (blockEnds | elButton) &^ (elAddress | elDiv | elP | elOption | elOptgroup | elRuby)
)

// pClosers are the start tags that end an open `<p>`.
var pClosers = map[atom.Atom]bool{
	atom.Address: true, atom.Article: true, atom.Aside: true, atom.Blockquote: true, atom.Center: true,
	atom.Dd: true, atom.Details: true, atom.Dialog: true, atom.Dir: true, atom.Div: true, atom.Dl: true,
	atom.Dt: true, atom.Fieldset: true, atom.Figcaption: true, atom.Figure: true, atom.Footer: true,
	atom.Form: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Header: true, atom.Hgroup: true, atom.Hr: true, atom.Li: true, atom.Listing: true, atom.Main: true,
	atom.Menu: true, atom.Nav: true, atom.Ol: true, atom.P: true, atom.Plaintext: true, atom.Pre: true,
	atom.Search: true, atom.Section: true, atom.Summary: true, atom.Table: true, atom.Ul: true, atom.Xmp: true,
}

// reach is how many open elements a tag is looked up in. A page can open as many
// as it has tags, and each tag would go through all of them.
const reach = 512

// openElements are the elements that are open, outermost first.
type openElements []elements

// innermost is where the innermost of the elements named stands, unless one of
// stops is open in it, and -1 for none.
func (o openElements) innermost(named, stops elements) int {
	for i := len(o) - 1; i >= max(0, len(o)-reach); i-- {
		if o[i]&named != 0 {
			return i
		}
		if o[i]&stops != 0 {
			return -1
		}
	}
	return -1
}

// outermost is where the outermost of the elements named stands inside of the
// innermost of stops, and -1 for none.
func (o openElements) outermost(named, stops elements) int {
	at := -1
	for i := len(o) - 1; i >= max(0, len(o)-reach) && o[i]&stops == 0; i-- {
		if o[i]&named != 0 {
			at = i
		}
	}
	return at
}

// inTable is where the outermost of the parts stands that are open in the
// innermost table. Outside of a table there is none.
func (o openElements) inTable(parts elements) int {
	if o.innermost(tableStops, 0) < 0 {
		return -1
	}
	return o.outermost(parts, tableStops)
}

// endedByStart is where the outermost element stands that the start tag of a
// ends, and -1 when it ends none.
func (o openElements) endedByStart(a atom.Atom) int {
	at := -1
	switch e := elementOf[a]; e {
	case elLi:
		at = o.innermost(elLi, startStops)
	case elDt, elDd:
		at = o.innermost(elDt|elDd, startStops)
	case elOption:
		return o.innermost(elOption, elSelect|elOptgroup|elDatalist)
	case elOptgroup:
		return o.outermost(elOption|elOptgroup, elSelect)
	case elRb, elRp, elRt, elRtc:
		return o.innermost(rubyParts, elRuby)
	case elTd, elTh:
		return o.inTable(cells)
	case elTr:
		return o.inTable(cells | elTr)
	case elThead, elTbody, elTfoot, elCaption, elColgroup:
		return o.inTable(cells | elTr | sections)
	case elBody:
		return o.innermost(elHead, 0)
	case elHeading:
		if n := len(o) - 1; n >= 0 && o[n] == elHeading {
			return n
		}
	}
	if at < 0 && pClosers[a] {
		at = o.innermost(elP, buttonStops)
	}
	return at
}

// endedByEnd is where the element stands that the end tag of a, one of
// blockEnds, ends with everything in it, and -1 for a tag that ends none.
func (o openElements) endedByEnd(a atom.Atom) int {
	e := elementOf[a]
	switch e {
	case elP:
		return o.innermost(elP, buttonStops)
	case elLi:
		return o.innermost(elLi, itemStops)
	case elTd, elTh, elCaption, elColgroup, elTr, elThead, elTbody, elTfoot, elTable:
		return o.innermost(e, tableStops)
	case elHead:
		return o.innermost(elHead, 0)
	case elHTML, elBody:
		// Everything is in the body, also on a page that leaves out its tags.
		return max(o.innermost(e, 0), 0)
	case elForm:
		// An element that needs an end tag of its own stays open.
		form := o.innermost(elForm, scopeStops)
		if form < 0 {
			return -1
		}
		at := len(o)
		for at > form+1 && o[at-1]&impliedEnds != 0 {
			at--
		}
		switch at {
		case form + 1:
			return form
		case len(o):
			return -1
		}
		return at
	}
	return o.innermost(e, scopeStops)
}
