package html

import (
	"strconv"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// A block's Name is its structural address in the DOM: the element path from
// the document root, not the order the reader reached it in. The reconciler
// (reconcile.Identify) folds the name into the block's context hash. A name
// that counted blocks as they went past would move every name below a deleted
// paragraph. See core/model/structural.go.

// The steps of an HTML path. An element's identifier (its `id`, under the
// default rules) is the step, and the path stops climbing there: the name
// nav-id/a#2 survives its subtree moving. Otherwise the step is the tag name
// with an ordinal among the parent's children of that tag. The first such
// child has none. The ordinal is spelled with model.NameOrdinalSeparator, the
// marker kdiff reads as "this side encodes position". `html`, `head` and `body` are
// dropped, so the DOM path, which sees the parser's synthesized wrappers, and
// the tokenizer path agree. A text node's step is `text()`.

// implicitStructureTags are the elements dropped from a path. The HTML parser
// synthesizes them when the source omits them, so including them would make a
// fragment and a full document name the same paragraph differently.
var implicitStructureTags = map[atom.Atom]bool{
	atom.Html: true,
	atom.Head: true,
	atom.Body: true,
}

// textStepName is the step for a text node, in XPath's spelling, since a text node
// is exactly what it means.
const textStepName = "text()"

// ordinalStep renders one path step, suffixing the ordinal only past the first
// occurrence.
func ordinalStep(name string, ordinal int) string {
	name = model.SharedStep(name)
	if ordinal > 1 {
		return name + model.NameOrdinalSeparator + strconv.Itoa(ordinal)
	}
	return name
}

// idStep renders the step for an element carrying an id. The `-id` suffix marks
// the step as a natural key rather than a tag name, and keeps a page whose
// element is `<p id="p">` from naming it the same as a bare second `<p>`.
func idStep(id string) string { return model.SharedStep(id) + "-id" }

// domNamer names the nodes of one parsed document. A node's ordinal depends on
// every preceding sibling. Counting them on each call makes naming every child
// of a flat parent cost O(siblings²), and a page with 250,000 paragraphs under
// <body> takes minutes. domNamer numbers all children of a parent in one pass,
// the first time any of them is named, and keeps the result. Naming a whole
// document is then linear in its size.
//
// The zero value is ready to use. The DOM must not change while a domNamer is
// in use, since the kept ordinals describe the tree as it was first seen.
type domNamer struct {
	ordinals map[*html.Node]int
	indexed  map[*html.Node]bool
	// scans counts the sibling-list passes made, so a test can assert that each
	// parent is scanned once.
	scans int
	// rules gives an element's identifier; nil is the default rules.
	rules *ruleSet
}

// id returns an element's identifier under the rules (see ruleSet.elementID).
func (d *domNamer) id(n *html.Node) string {
	rs := d.rules
	if rs == nil {
		rs = defaultRules()
	}
	return rs.elementID(n.Data, nodeAttr(n))
}

// ordinalKey is the name a node is counted under among its siblings: its tag
// for an element, textStepName for a text node, and "" for any other node,
// which takes no ordinal.
func ordinalKey(n *html.Node) string {
	switch n.Type {
	case html.TextNode:
		return textStepName
	case html.ElementNode:
		return n.Data
	default:
		return ""
	}
}

// ordinal returns n's 1-based position among its siblings with the same
// ordinal key.
func (d *domNamer) ordinal(n *html.Node) int {
	parent := n.Parent
	if parent == nil {
		key := ordinalKey(n)
		ordinal := 1
		for sib := n.PrevSibling; sib != nil; sib = sib.PrevSibling {
			if ordinalKey(sib) == key {
				ordinal++
			}
		}
		return ordinal
	}
	if !d.indexed[parent] {
		if d.ordinals == nil {
			d.ordinals = map[*html.Node]int{}
			d.indexed = map[*html.Node]bool{}
		}
		d.scans++
		counts := map[string]int{}
		for c := parent.FirstChild; c != nil; c = c.NextSibling {
			if key := ordinalKey(c); key != "" {
				counts[key]++
				d.ordinals[c] = counts[key]
			}
		}
		d.indexed[parent] = true
	}
	return d.ordinals[n]
}

// step returns the path step for one DOM node.
func (d *domNamer) step(n *html.Node) string {
	if n.Type == html.TextNode {
		return ordinalStep(textStepName, d.ordinal(n))
	}
	if id := d.id(n); id != "" {
		return idStep(id)
	}
	return ordinalStep(n.Data, d.ordinal(n))
}

// path returns the structural name for a DOM node: its step, prefixed by the
// steps of its ancestors up to the document root or the nearest id anchor.
func (d *domNamer) path(n *html.Node) string {
	if n == nil {
		return ""
	}
	var steps []string
	for cur := n; cur != nil && cur.Type != html.DocumentNode; cur = cur.Parent {
		if cur != n && cur.Type == html.ElementNode && implicitStructureTags[cur.DataAtom] {
			continue
		}
		steps = append(steps, d.step(cur))
		if cur.Type == html.ElementNode && d.id(cur) != "" {
			break
		}
	}
	reverse(steps)
	return model.StructuralPath(steps...)
}

// attributePath names a block extracted from an element's attribute, so a
// translatable `alt` and the element's own text never share an address.
func (d *domNamer) attributePath(n *html.Node, attrKey string) string {
	return d.path(n) + "@" + attrKey
}

// pathFrame is one open element on the tokenizer path. The tokenizer has no DOM
// to climb, so the path is kept as elements open and close.
type pathFrame struct {
	tag string
	// interactive is the element or the nearest one around it that a link may not
	// go inside, "" for none.
	interactive string
	// path is the steps down to the element from the nearest id anchor or the root,
	// the same composition domNamer.path performs on the DOM side, and steps is how
	// many they are.
	path  string
	steps int
	// childOrdinals counts this element's children by name. The counts live
	// on the parent, which is exactly what scopes an ordinal to it. counts is
	// where on pathStack that is: the element itself, or for one that takes no
	// step in a path, the element around it, -1 for the document.
	childOrdinals map[string]int
	counts        int
	// excluded says that the texts in the element are not for translation, and
	// preserveWS that the white space directly in it is kept.
	excluded, preserveWS bool
}

func (f *pathFrame) reserveOrdinal(name string) int {
	if f.childOrdinals == nil {
		f.childOrdinals = map[string]int{}
	}
	f.childOrdinals[name]++
	return f.childOrdinals[name]
}

// pushPath records an element that stays open: a container whose end the main
// loop will see. An element consumed whole (a leaf block, a script body) is
// never an ancestor of anything and must not be pushed.
//
// An element that nothing on the page ends, such as `<b>`, stays open here until
// the element around it ends. A path has at most as many steps as a page can be
// deep, and an element further in has the path of the one around it.
func (s *tokenReaderState) pushPath(tag string, a atom.Atom, id, step string, excluded, preserveWS bool) {
	f := pathFrame{}
	if n := len(s.pathStack); n > 0 {
		f = s.pathStack[n-1]
	}
	f.tag, f.childOrdinals, f.counts, f.excluded, f.preserveWS = tag, nil, len(s.pathStack), excluded, preserveWS
	if interactiveTag(a) {
		f.interactive = a.String()
	}
	switch {
	case id != "":
		f.path, f.steps = model.StructuralPath(step), 1
	case !implicitStructureTags[a] && f.steps < safeio.DefaultMaxDepth:
		f.path, f.steps = joinPath(f.path, step), f.steps+1
	}
	s.pathStack = append(s.pathStack, f)
	s.open = append(s.open, elementOf[a])
}

// pushInLeaf records a leaf block that is being read, or an element that opens in
// it. It takes no step in a path. Such an element stays open past the leaf only
// where a block stands in an inline element, as in `<div><a><h3>`: the heading is
// a block of its own, named as if the `<div>` had ended before it.
func (s *tokenReaderState) pushInLeaf(tag string, a atom.Atom, preserveWS bool) {
	f := pathFrame{counts: -1}
	if n := len(s.pathStack); n > 0 {
		f = s.pathStack[n-1]
	}
	f.tag, f.childOrdinals, f.excluded, f.preserveWS = tag, nil, false, preserveWS
	s.pathStack = append(s.pathStack, f)
	s.open = append(s.open, elementOf[a])
}

// popPath takes the end tag of an element. The end tag of a block ends what is
// open in it too. Any other one ends only the innermost element, and closes
// nothing when that is another one.
func (s *tokenReaderState) popPath(tag string, a atom.Atom) {
	if s.endsBlock(tag, a) {
		s.popTo(s.open.endedByEnd(a))
	} else if n := len(s.pathStack); n > 0 && s.pathStack[n-1].tag == tag {
		s.popTo(n - 1)
	}
}

// popTo closes the open elements from at on. -1 closes none.
func (s *tokenReaderState) popTo(at int) {
	if at >= 0 && at < len(s.pathStack) {
		s.pathStack, s.open = s.pathStack[:at], s.open[:at]
	}
}

// endsBlock reports whether the end tag also ends what is open in its element.
func (s *tokenReaderState) endsBlock(tag string, a atom.Atom) bool {
	return elementOf[a]&blockEnds != 0 && !s.rules.inline(tag)
}

// excluded reports whether the innermost open element is not for translation.
func (s *tokenReaderState) excluded() bool {
	n := len(s.pathStack)
	return n > 0 && s.pathStack[n-1].excluded
}

// structuralName composes the path of the innermost open element with more steps.
func (s *tokenReaderState) structuralName(step ...string) string {
	if n := len(s.pathStack); n > 0 {
		return joinPath(s.pathStack[n-1].path, step...)
	}
	return model.StructuralPath(step...)
}

// joinPath adds steps to a path.
func joinPath(path string, step ...string) string {
	rest := model.StructuralPath(step...)
	if path == "" || rest == "" {
		return path + rest
	}
	return path + model.PathSeparator + rest
}

// reserveStep assigns tag's sibling ordinal under the innermost open element
// (or at document level) and returns the step. It must be called once per start
// tag, in document order.
func (s *tokenReaderState) reserveStep(tag, id string) string {
	ordinal := s.reserveOrdinal(tag)
	if id != "" {
		return idStep(id)
	}
	return ordinalStep(tag, ordinal)
}

// reserveOrdinal counts one more child named name under the innermost open
// element, or at document level when nothing is open.
func (s *tokenReaderState) reserveOrdinal(name string) int {
	if n := len(s.pathStack); n > 0 {
		if at := s.pathStack[n-1].counts; at >= 0 {
			return s.pathStack[at].reserveOrdinal(name)
		}
	}
	if s.rootOrdinals == nil {
		s.rootOrdinals = map[string]int{}
	}
	s.rootOrdinals[name]++
	return s.rootOrdinals[name]
}

// textStep names a text run by its position among its parent's text runs, so
// text elsewhere in the document cannot move it.
func (s *tokenReaderState) textStep() string {
	return ordinalStep(textStepName, s.reserveOrdinal(textStepName))
}

// inlineChildName names an inline element consumed INSIDE a leaf block: an
// `<img alt>` within a `<p>`. Such an element never becomes an open ancestor,
// so the enclosing leaf block is the tightest structure available to scope it
// to, and its ordinal is counted there and reset with each leaf block.
func (s *tokenReaderState) inlineChildName(tag string, attrs []html.Attribute) string {
	step := ""
	if id := s.cfg.rules().elementID(tag, tokenAttr(attrs)); id != "" {
		step = idStep(id)
	} else {
		if s.leafOrdinals == nil {
			s.leafOrdinals = map[string]int{}
		}
		s.leafOrdinals[tag]++
		step = ordinalStep(tag, s.leafOrdinals[tag])
	}
	return s.structuralName(s.currentStep, step)
}

func reverse(s []string) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
