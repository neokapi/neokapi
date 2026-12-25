// How the texts of a page look: the attributes HTML has for it, the style sheets
// of the page and the style of each element, as far as they say something about
// a text's colour, background, alignment and size. It is recorded beside the text
// and never written back. Both readers use this file. The DOM reader asks for the
// style of a node, and the tokenizer reader keeps the open elements.

package html

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/neokapi/neokapi/core/formats/internal/css"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// paint is a colour of the page. One that is not known is a picture, a gradient,
// or a colour the page works out itself. A known one with no colour is the
// default.
type paint struct {
	known bool
	color model.Color
	// seen says of a background that somebody sees where it begins: it is another
	// one than the page has, or it covers one that is.
	seen bool
}

// style is what holds for the text directly in an element. It does not change
// once it is made, so elements that look the same share one.
type style struct {
	css.Element
	a   atom.Atom
	ink paint
	// size is in pixels, and base the size the text is measured against, 0 for the
	// one of the page.
	size, base float64
	// align is a value of text-align, "" for none. byAttribute says that an
	// attribute or a <center> set it, which a table inside does not take over.
	align       string
	byAttribute bool
	rtl         bool
	// ground is the nearest background inside the cell, or on a text in no cell,
	// and cell the one of the cell. Either is nil where there is none.
	ground, cell *paint
	// link is a text in a link. Its colour is the one links have, and is left out,
	// but a button is a link with a background of its own.
	link, button bool
	// code is a text in <pre>, <code> and the like, whose look follows from its
	// role.
	code bool
}

// pageLooks is what a page says of the look of its texts. A nil one says nothing.
type pageLooks struct {
	cascade css.Cascade
	root    *style
	// kept are the styles made so far, by the element around them and their tag.
	kept  map[styleKey]*style
	nodes map[*html.Node]*style
	// rem is the size on <html> and body the one on <body>, ink the colour and
	// ground the background of the page.
	rem, body float64
	ink       model.Color
	ground    model.Color
	// common is the grey or black most of the text has, and size the size texts are
	// measured against. A message often states both on every cell and not on the
	// page.
	common model.Color
	size   float64
}

type styleKey struct {
	parent *style
	tag    string
}

// mostKept is how many styles are kept for each kind of key, and longestTag the
// longest tag that is a key to one.
const mostKept, longestTag = 10000, 1000

// headingSizes is how large HTML shows a heading against the text around it.
var headingSizes = map[atom.Atom]float64{atom.H1: 2, atom.H2: 1.5, atom.H3: 1.17, atom.H4: 1, atom.H5: 0.83, atom.H6: 0.67}

// fontSizes are the seven sizes of <font>, in pixels.
var fontSizes = [...]float64{10, 13, 16, 18, 24, 32, 48}

// newPageLooks reads the style sheets of a page and finds out how most of its
// text looks. sheet gives a style sheet the page links to, nil for one that is
// not at hand, and is nil itself where none is. budget is the one of the book
// the page is in, nil for a page on its own.
func newPageLooks(content []byte, sheet func(href string) *css.Sheet, budget *css.Budget) *pageLooks {
	if sheet == nil && !mayHaveLooks(content) {
		return nil
	}
	if budget == nil {
		budget = &css.Budget{}
	}
	p := &pageLooks{
		root: &style{ink: paint{known: true}, size: css.RootSize}, rem: css.RootSize, body: css.RootSize,
		kept: map[styleKey]*style{}, nodes: map[*html.Node]*style{},
	}
	p.cascade.Budget = budget
	p.readSheets(content, sheet)
	if len(p.cascade.Sheets) == 0 && !mayHaveLooks(content) {
		return nil
	}
	if !p.readCommon(content) {
		return nil
	}
	return p
}

// mayHaveLooks reports whether a page can say anything about its looks. Most of
// the pages a program writes say nothing, and they are not read twice.
func mayHaveLooks(content []byte) bool {
	for _, word := range []string{"style", "align", "color", "background", "<font", "<center", "<small", "<big"} {
		if indexBytesInsensitive(content, []byte(word)) >= 0 {
			return true
		}
	}
	return false
}

func (p *pageLooks) readSheets(content []byte, sheet func(href string) *css.Sheet) {
	if indexBytesInsensitive(content, []byte("<style")) < 0 && indexBytesInsensitive(content, []byte("<link")) < 0 {
		return
	}
	add := func(s *css.Sheet) {
		if s != nil && !slices.Contains(p.cascade.Sheets, s) {
			p.cascade.Sheets = append(p.cascade.Sheets, s)
		}
	}
	eachToken(content, func(z *html.Tokenizer, tt html.TokenType) {
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			return
		}
		name, hasAttr := z.TagName()
		a := atom.Lookup(name)
		if a != atom.Style && a != atom.Link {
			return
		}
		var attrs []html.Attribute
		if hasAttr {
			attrs = collectTokenAttrs(z)
		}
		if !css.Everywhere(getTokenAttr(attrs, "media")) || len(p.cascade.Sheets) == mostSheets {
			return
		}
		if a == atom.Style {
			if tt == html.StartTagToken && z.Next() == html.TextToken {
				add(css.Parse(string(z.Raw()), p.cascade.Budget))
			}
			return
		}
		rel := strings.Fields(strings.ToLower(getTokenAttr(attrs, "rel")))
		if sheet != nil && len(rel) == 1 && rel[0] == "stylesheet" {
			add(sheet(getTokenAttr(attrs, "href")))
		}
	})
}

// mostSheets is how many style sheets of a page are read. The rules for an element
// are looked up in each of them.
const mostSheets = 100

// readCommon goes through the page once and finds out what most of its text
// looks like. It is false for a page that leaves too much open.
func (p *pageLooks) readCommon(content []byte) bool {
	const most = 1000
	sizes, inks := map[float64]int{}, map[model.Color]int{}
	all := 0
	open := openStyles{page: p}
	eachToken(content, func(z *html.Tokenizer, tt html.TokenType) {
		if open.page == nil {
			return
		}
		switch tt {
		case html.TextToken:
			s := open.top()
			n := len(bytes.TrimSpace(z.Raw()))
			if n == 0 || s.code || nonTranslatableElements[s.a] || s.a == atom.Title {
				return
			}
			if _, ok := sizes[s.size]; s.base == 0 && (ok || len(sizes) < most) {
				sizes[s.size] += n
				all += n
			}
			if _, ok := inks[s.ink.color]; ok || len(inks) < most {
				inks[s.ink.color] += n
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := bytes.Clone(z.Raw())
			name, hasAttr := z.TagName()
			tag := string(name)
			open.start(raw, tag, func() attrFunc {
				if !hasAttr {
					return tokenAttr(nil)
				}
				return tokenAttr(collectTokenAttrs(z))
			})
			if tt == html.SelfClosingTagToken {
				open.end(tag)
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			open.end(string(name))
		}
	})
	if open.page == nil {
		return false
	}
	p.size = p.body
	if size, ok := mostOf(sizes, cmp.Compare[float64]); ok && sizes[p.body] < all/4 {
		p.size = size
	}
	if ink, ok := mostOf(inks, func(a, b model.Color) int { return cmp.Compare(a.Value, b.Value) }); ok && grey(ink) {
		p.common = ink
	}
	return true
}

// mostOf is the key with the largest count, the first in order of two alike.
func mostOf[K comparable](counts map[K]int, order func(a, b K) int) (best K, ok bool) {
	for k, n := range counts {
		if !ok || n > counts[best] || n == counts[best] && order(k, best) < 0 {
			best, ok = k, true
		}
	}
	return best, ok
}

// grey reports whether a colour is black, white, or a grey with no more than a
// hint of a colour. It is what a page writes its text in without meaning
// anything by it.
func grey(c model.Color) bool {
	r, g, b, ok := c.Components()
	return ok && int(max(r, g, b))-int(min(r, g, b)) <= 40
}

// light reports whether a page with that background is a light one.
func light(c model.Color) bool {
	r, g, b, ok := c.Components()
	return !ok || int(r)*3+int(g)*6+int(b) > 1280
}

// eachToken goes through the tokens of a page.
func eachToken(content []byte, take func(*html.Tokenizer, html.TokenType)) {
	z := html.NewTokenizer(bytes.NewReader(content))
	z.SetMaxBuf(0)
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return
		}
		take(z, tt)
	}
}

// element is the style of an element inside parent. raw is its start tag, and
// read gives its attributes, which are asked for only once for the same tag in
// the same place.
func (p *pageLooks) element(parent *style, raw, tag string, read func() attrFunc) *style {
	key := styleKey{parent, raw}
	if s, ok := p.kept[key]; ok {
		return s
	}
	s := p.compute(parent, strings.ToLower(tag), read())
	if len(p.kept) < mostKept && len(raw) <= longestTag {
		p.kept[key] = s
	}
	return s
}

// code is the style inside an inline code, by the tag it stands for.
func (p *pageLooks) code(parent *style, raw string) *style {
	key := styleKey{parent, raw}
	if s, ok := p.kept[key]; ok {
		return s
	}
	z := html.NewTokenizer(strings.NewReader(raw))
	if tt := z.Next(); tt != html.StartTagToken && tt != html.SelfClosingTagToken {
		return parent
	}
	name, hasAttr := z.TagName()
	return p.element(parent, raw, string(name), func() attrFunc {
		if !hasAttr {
			return tokenAttr(nil)
		}
		return tokenAttr(collectTokenAttrs(z))
	})
}

// node is the style of a node in a parsed page, or of the element it stands in.
// html.Parse refuses a tree deeper than safeio.DefaultMaxDepth.
func (p *pageLooks) node(n *html.Node) *style {
	if p == nil {
		return nil
	}
	if n == nil || n.Type == html.DocumentNode {
		return p.root
	}
	if s, ok := p.nodes[n]; ok {
		return s
	}
	s := p.node(n.Parent)
	if n.Type == html.ElementNode {
		s = p.compute(s, n.Data, nodeAttr(n))
		if len(p.nodes) == mostKept {
			clear(p.nodes)
		}
		p.nodes[n] = s
	}
	return s
}

// ground is a background while the declarations of an element are read.
type ground struct {
	color   *paint
	picture bool
}

// compute works out the style of an element: what HTML gives it, over that its
// attributes, over those the style sheets, and over all of them its own style.
func (p *pageLooks) compute(parent *style, tag string, attr attrFunc) *style {
	get := func(name string) string { v, _ := attr(name); return strings.TrimSpace(v) }
	s := *parent
	s.a = atom.Lookup([]byte(tag))
	around := &parent.Element
	if parent == p.root {
		around = nil
	}
	s.Element = css.NewElement(tag, get("id"), get("class"), around)

	var behind ground
	cell := s.a == atom.Td || s.a == atom.Th
	switch s.a {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		s.size *= headingSizes[s.a]
	case atom.Small:
		s.size, _ = css.ParseSize("smaller", s.size, p.rem)
	case atom.Big:
		s.size, _ = css.ParseSize("larger", s.size, p.rem)
	case atom.Pre, atom.Code, atom.Kbd, atom.Samp, atom.Tt:
		s.code = true
	case atom.A:
		if get("href") != "" {
			s.link, s.button = true, false
		}
	case atom.Center:
		s.align, s.byAttribute = "center", true
	case atom.Table:
		if s.byAttribute {
			s.align, s.byAttribute = "", false
		}
	case atom.Font:
		s.setInk(get("color"), parent)
		s.setFontSize(get("size"))
	}
	switch s.a {
	case atom.P, atom.Div, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Td, atom.Th, atom.Tr, atom.Thead, atom.Tbody, atom.Tfoot:
		if v := strings.ToLower(get("align")); s.setAlign(v, parent) {
			s.byAttribute = true
		}
	}
	switch s.a {
	case atom.Body, atom.Table, atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Td, atom.Th:
		behind.setColor(get("bgcolor"))
		behind.picture = get("background") != ""
		if s.a == atom.Body {
			s.setInk(get("text"), parent)
		}
	}
	switch strings.ToLower(get("dir")) {
	case "rtl":
		s.rtl = true
	case "ltr":
		s.rtl = false
	}

	for _, d := range p.cascade.For(&s.Element, get("style")) {
		v := strings.ToLower(d.Value)
		switch d.Property {
		case "color":
			s.setInk(v, parent)
		case "background":
			color, picture := css.BackgroundColor(v)
			behind = ground{picture: picture}
			behind.setColor(color)
		case "background-color":
			behind.setColor(v)
		case "background-image":
			behind.picture = v != "none" && v != "initial" && v != "unset"
		case "font", "font-size":
			if d.Property == "font" {
				v, _ = css.FontSize(v)
			}
			if size, ok := css.ParseSize(v, parent.size, p.rem); ok {
				s.size = size
			}
		case "text-align":
			if s.setAlign(v, parent) {
				s.byAttribute = false
			}
		case "direction":
			if v == "rtl" || v == "ltr" {
				s.rtl = v == "rtl"
			}
		}
	}

	if _, ok := headingSizes[s.a]; ok {
		// A heading is large because it is one, and its role says so.
		s.base = s.size
	}
	own := behind.color
	if behind.picture {
		own = &paint{}
	}
	if own != nil {
		under := cmp.Or(parent.ground, parent.cell)
		own.seen = !own.known || under != nil && under.seen || own.color != p.ground && !(own.color == white && light(p.ground))
	}
	if s.a == atom.Html || s.a == atom.Body {
		// The background of the page is behind everything, and so is its colour.
		if s.a == atom.Html {
			p.rem = s.size
		}
		p.body = s.size
		if own != nil {
			p.ground = own.color
		}
		p.ink = s.ink.color
		return &s
	}
	if own != nil && s.link {
		s.button = true
	}
	switch {
	case cell:
		s.cell = cmp.Or(own, s.ground, s.cell)
		s.ground = nil
	case own != nil:
		s.ground = own
	}
	return &s
}

func (s *style) setInk(v string, parent *style) {
	v = strings.ToLower(v)
	switch v {
	case "":
		return
	case "inherit", "unset", "currentcolor":
		s.ink = parent.ink
		return
	case "initial", "windowtext", "canvastext":
		s.ink = paint{known: true}
		return
	}
	if c, ok := parseColor(v); ok {
		// How much of what is behind a text shows through it is left out. One that
		// nobody sees has its colour from something else, such as a picture.
		s.ink = paint{known: c.Alpha > 0}
		if s.ink.known {
			s.ink.color = model.RGB(c.R, c.G, c.B)
		}
	} else if strings.Contains(v, "(") {
		s.ink = paint{}
	}
}

func (g *ground) setColor(v string) {
	v = strings.ToLower(v)
	switch v {
	case "":
		return
	case "initial", "unset", "inherit", "window", "canvas":
		g.color = nil
		return
	}
	c, ok := parseColor(v)
	switch {
	case ok && c.Alpha <= 0:
		g.color = nil
	case ok && c.Alpha >= 1:
		g.color = &paint{known: true, color: model.RGB(c.R, c.G, c.B)}
	case ok, strings.Contains(v, "("), v == "currentcolor":
		g.color = &paint{}
	}
}

// parseColor reads a colour of CSS, or of an attribute, which may leave out the
// "#".
func parseColor(v string) (css.Color, bool) {
	if c, ok := css.ParseColor(v); ok {
		return c, true
	}
	if len(v) == 6 {
		return css.ParseColor("#" + v)
	}
	return css.Color{}, false
}

// setFontSize takes the size of a <font>, one of seven or a step from the third.
func (s *style) setFontSize(v string) {
	if v == "" {
		return
	}
	step := 0
	if v[0] == '+' || v[0] == '-' {
		step = 3
	}
	n := 0
	for _, c := range []byte(strings.TrimLeft(v, "+-")) {
		if c < '0' || c > '9' || n > 100 {
			return
		}
		n = n*10 + int(c-'0')
	}
	if v[0] == '-' {
		n = -n
	}
	s.size = fontSizes[min(max(step+n, 1), len(fontSizes))-1]
}

// setAlign takes a value of text-align or of an align attribute, and reports
// whether it is one.
func (s *style) setAlign(v string, parent *style) bool {
	for _, prefix := range []string{"-webkit-", "-moz-"} {
		v = strings.TrimPrefix(v, prefix)
	}
	switch v {
	case "left", "right", "center", "justify", "start", "end":
		s.align = v
	case "middle":
		s.align = "center"
	case "initial":
		s.align = ""
	case "inherit", "unset":
		s.align = parent.align
	default:
		return false
	}
	return true
}

// alignment is the alignment by the direction of the text.
func (s *style) alignment() model.Align {
	switch {
	case s.align == "center":
		return model.AlignCenter
	case s.align == "justify":
		return model.AlignJustify
	case s.align == "end", s.align == "right" && !s.rtl, s.align == "left" && s.rtl:
		return model.AlignEnd
	}
	return ""
}

// over is the colour to record for a background on another one, none where nobody
// sees it. White on a light page is the sheet the text of many pages stands on.
func (g *paint) over(behind *paint) model.Color {
	if g == nil || !g.seen || behind != nil && behind.known && behind.color == g.color {
		return model.Color{}
	}
	return g.color
}

var white, black = model.RGB(255, 255, 255), model.RGB(0, 0, 0)

// plain reports whether a text in the colour c says nothing: it is the one most
// of the text has, or black or white with no background that is recorded.
func (p *pageLooks) plain(c, under model.Color) bool {
	return c == p.ink || c == p.common || under == (model.Color{}) && (c == white || c == black)
}

// cellColor is the colour of the cell s is, or stands in.
func (p *pageLooks) cellColor(s *style) model.Color {
	if p == nil {
		return model.Color{}
	}
	return s.cell.over(nil)
}

// mark records on b, which stands directly in an element with the style s, how
// it looks. The elements inside it are its codes. The parts of a text that leaves
// more than mostOpen of them open say nothing.
func (p *pageLooks) mark(b *model.Block, s *style) {
	if p == nil {
		return
	}
	whole := model.AppearanceAnnotation{Align: s.alignment(), CellBackground: s.cell.over(nil), Background: s.ground.over(s.cell)}

	type opened struct {
		id string
		*style
	}
	open := []opened{{"", s}}
	var looks []model.Look
	end := 0
	for _, r := range b.SourceRuns() {
		if len(open) > mostOpen {
			looks = nil
			break
		}
		t := open[len(open)-1].style
		switch {
		case r.PcOpen != nil:
			if strings.HasPrefix(r.PcOpen.Data, "<") {
				t = p.code(t, r.PcOpen.Data)
			}
			open = append(open, opened{r.PcOpen.ID, t})
		case r.PcClose != nil:
			for i := len(open) - 1; i > 0; i-- {
				if open[i].id == r.PcClose.ID {
					open = open[:i]
					break
				}
			}
		case r.Ph != nil:
			tag, ends := loneTag(r.Ph)
			if ends {
				for i := len(open) - 1; i > 0; i-- {
					if open[i].id == "" && open[i].Tag == tag {
						open = open[:i]
						break
					}
				}
			} else if tag != "" {
				open = append(open, opened{"", p.code(t, r.Ph.Data)})
			}
		case r.Text != nil:
			end += utf8.RuneCountInString(r.Text.Text)
			look := p.look(t, s)
			if n := len(looks); n > 0 && looks[n-1] == (model.Look{End: looks[n-1].End, Color: look.Color, Background: look.Background, Size: look.Size}) {
				looks[n-1].End = end
				continue
			}
			look.End = end
			looks = append(looks, look)
		}
	}
	b.MarkAppearance(whole, looks)
}

// loneTag is the element whose start or end tag a code stands for, where the
// reader does not pair the two. It is "" for every other code, and for an
// element that holds nothing.
func loneTag(ph *model.PlaceholderRun) (tag string, ends bool) {
	if !strings.HasPrefix(ph.Data, "<") || strings.Count(ph.Data, "<") != 1 {
		return "", false
	}
	tag, ok := strings.CutPrefix(ph.SubType, "html:")
	if a := atom.Lookup([]byte(tag)); !ok || a == 0 || selfClosingElements[a] {
		return "", false
	}
	return tag, strings.HasPrefix(ph.Data, "</")
}

// markCell records on b, the text of an attribute, only the colour of its cell.
// Every text of a cell has it.
func (p *pageLooks) markCell(b *model.Block, s *style) {
	b.MarkAppearance(model.AppearanceAnnotation{CellBackground: p.cellColor(s)}, nil)
}

// look is how a text with the style t looks in a block with the style s.
func (p *pageLooks) look(t, s *style) model.Look {
	var look model.Look
	if t.code {
		return look
	}
	look.Size = model.SizeAgainst(t.size / cmp.Or(t.base, p.size))
	under := cmp.Or(t.ground, t.cell)
	if t.ground != s.ground {
		look.Background = t.ground.over(cmp.Or(s.ground, s.cell))
	}
	if under != nil && !under.known || !t.ink.known || t.ink.color == (model.Color{}) || t.link && !t.button {
		return look
	}
	seen := look.Background
	if seen == (model.Color{}) {
		seen = cmp.Or(s.ground.over(s.cell), s.cell.over(nil))
	}
	if !p.plain(t.ink.color, seen) {
		look.Color = t.ink.color
	}
	return look
}

// openStyles follows the open elements of a page that is read tag by tag, with
// the end tags HTML lets a page leave out. Once more than mostOpen of them are
// open, the page is nil and the rest of it says nothing.
type openStyles struct {
	page *pageLooks
	open []*style
}

// mostOpen is how many elements can be open at once, which is also how deep a
// page can be. A browser closes some elements by rules that openStyles does not
// follow, so more of them can seem open here. The most in 449 real pages and books
// is 39.
const mostOpen = safeio.DefaultMaxDepth

func (o *openStyles) top() *style {
	if n := len(o.open); n > 0 {
		return o.open[n-1]
	}
	return o.page.root
}

// mark records how b looks, which stands directly in the innermost open element.
func (o *openStyles) mark(b *model.Block) {
	if o.page != nil {
		o.page.mark(b, o.top())
	}
}

// markCell records on b, the text of an attribute, only the colour of its cell.
func (o *openStyles) markCell(b *model.Block) {
	if o.page != nil {
		o.page.markCell(b, o.top())
	}
}

func (o *openStyles) cellColor() model.Color {
	if o.page == nil {
		return model.Color{}
	}
	return o.page.cellColor(o.top())
}

// endsBefore says which open elements the start of an element ends, and where the
// search for them stops (HTML §13.1.2.4).
var endsBefore = map[atom.Atom]struct{ ends, within []atom.Atom }{
	atom.Li:    {[]atom.Atom{atom.Li}, []atom.Atom{atom.Ul, atom.Ol, atom.Menu, atom.Dir}},
	atom.Dt:    {[]atom.Atom{atom.Dt, atom.Dd}, []atom.Atom{atom.Dl}},
	atom.Dd:    {[]atom.Atom{atom.Dt, atom.Dd}, []atom.Atom{atom.Dl}},
	atom.Td:    {[]atom.Atom{atom.Td, atom.Th}, []atom.Atom{atom.Tr}},
	atom.Th:    {[]atom.Atom{atom.Td, atom.Th}, []atom.Atom{atom.Tr}},
	atom.Tr:    {[]atom.Atom{atom.Tr}, []atom.Atom{atom.Thead, atom.Tbody, atom.Tfoot}},
	atom.Thead: {[]atom.Atom{atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Caption}, nil},
	atom.Tbody: {[]atom.Atom{atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Caption}, nil},
	atom.Tfoot: {[]atom.Atom{atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Caption}, nil},
}

// start opens an element. raw is its start tag, and read gives its attributes.
func (o *openStyles) start(raw []byte, tag string, read func() attrFunc) {
	if o.page == nil {
		return
	}
	a := atom.Lookup([]byte(strings.ToLower(tag)))
	if rule, ok := endsBefore[a]; ok {
		o.close(rule.within, rule.ends...)
	} else if pImplicitClosers[a] {
		o.close([]atom.Atom{atom.Td, atom.Th, atom.Caption, atom.Button, atom.Object}, atom.P)
	}
	if selfClosingElements[a] {
		return
	}
	if len(o.open) == mostOpen {
		o.page, o.open = nil, nil
		return
	}
	o.open = append(o.open, o.page.element(o.top(), string(raw), tag, read))
}

// end closes the innermost element with that name, and what is open in it.
func (o *openStyles) end(tag string) {
	if o.page == nil {
		return
	}
	tag = strings.ToLower(tag)
	inTable := false
	switch atom.Lookup([]byte(tag)) {
	case atom.Table, atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Td, atom.Th, atom.Caption:
		inTable = true
	}
	for i, s := range slices.Backward(o.open) {
		if s.Tag == tag {
			o.open = o.open[:i]
			return
		}
		// The end of an element outside of a cell does not reach into it.
		if s.a == atom.Table || !inTable && (s.a == atom.Td || s.a == atom.Th || s.a == atom.Caption) {
			return
		}
	}
}

// close ends the innermost of the elements in ends, unless one in within or a
// table stands between.
func (o *openStyles) close(within []atom.Atom, ends ...atom.Atom) {
	cut := len(o.open)
	for i, s := range slices.Backward(o.open) {
		if s.a == atom.Table || slices.Contains(within, s.a) {
			break
		}
		if slices.Contains(ends, s.a) {
			cut = i
		}
	}
	o.open = o.open[:cut]
}
