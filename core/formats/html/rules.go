package html

import (
	_ "embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/format"
)

// The element and attribute rules say how the reader treats each element and
// attribute. They follow the rules of Okapi's HTML filter (okf_html), in the
// markup rule vocabulary the XML reader shares (format.MarkupRuleType). The
// reader's own rules are data, in rules.yaml; a recipe's `elements` and
// `attributes` replace them name by name. The bodies of the raw-text elements
// (script, style, noscript) are never parsed as HTML, so no rule reaches them.

//go:embed rules.yaml
var defaultRulesYAML []byte

// ElementRule says how the reader treats an element.
type ElementRule struct {
	// RuleTypes are the element rule types. INLINE: an inline code in the
	// text around it. TEXTUNIT: block level, never inline (inside an element
	// that cannot hold blocks, such as p, an element HTML reads as phrasing
	// stays a code). GROUP: a container, never one block. EXCLUDE: neither
	// text nor attributes are extracted; INCLUDE takes an element inside an
	// excluded one back, and EXCLUDE wins when both hold.
	// PRESERVE_WHITESPACE: the text keeps its white space. ATTRIBUTES_ONLY:
	// as in Okapi, no effect beyond the attribute rules.
	RuleTypes []format.MarkupRuleType

	// Conditions must all hold, on the element's own attributes, for the
	// rule's types to apply. INLINE applies whatever they say, so a start tag
	// and its end tag are read alike.
	Conditions []Condition

	// IDAttributes name the attributes whose value identifies the element,
	// in order of preference. The identifier anchors the structural name of
	// the element's blocks and is recorded as the block property "id".
	IDAttributes []string

	// TranslatableAttributes maps an attribute to the conditions under which
	// its value is a block of its own. The conditions are alternatives: one
	// is enough, and none means always.
	TranslatableAttributes map[string][]Condition

	// WritableAttributes and ReadOnlyAttributes map an attribute to the
	// conditions under which its value is recorded as a property of the
	// element's block.
	WritableAttributes map[string][]Condition
	ReadOnlyAttributes map[string][]Condition
}

// AttributeRule says how the reader treats an attribute on every element.
type AttributeRule struct {
	// RuleTypes are the attribute rule types: ATTRIBUTE_TRANS, ATTRIBUTE_ID,
	// ATTRIBUTE_WRITABLE and ATTRIBUTE_READONLY.
	RuleTypes []format.MarkupRuleType

	// AllElementsExcept and OnlyTheseElements limit the elements the rule
	// applies to. At most one of them is set.
	AllElementsExcept []string
	OnlyTheseElements []string

	// Conditions must all hold, on the element's attributes, for the rule to
	// apply.
	Conditions []Condition
}

// Condition tests an attribute of an element. EQUALS holds when the
// attribute is present and equals one of Values; NOT_EQUALS holds when it is
// absent or equals none of them; MATCHES holds when it is present and one of
// Values, a regular expression, matches the whole value. EQUALS and
// NOT_EQUALS ignore case, as in Okapi.
type Condition struct {
	Attribute string
	Op        format.MarkupConditionOp
	Values    []string

	patterns []*regexp.Regexp
}

// attrFunc looks up an attribute of the element a rule is tested on.
type attrFunc func(name string) (string, bool)

func (c *Condition) holds(attr attrFunc) bool {
	v, ok := attr(c.Attribute)
	switch c.Op {
	case format.MarkupEquals:
		return ok && slices.ContainsFunc(c.Values, func(want string) bool { return strings.EqualFold(v, want) })
	case format.MarkupNotEquals:
		return !ok || !slices.ContainsFunc(c.Values, func(want string) bool { return strings.EqualFold(v, want) })
	case format.MarkupMatches:
		return ok && slices.ContainsFunc(c.patterns, func(re *regexp.Regexp) bool { return re.MatchString(v) })
	}
	return false
}

// allHold reports whether every condition holds; true for none.
func allHold(conds []Condition, attr attrFunc) bool {
	for i := range conds {
		if !conds[i].holds(attr) {
			return false
		}
	}
	return true
}

// anyHolds reports whether one condition holds; true for none.
func anyHolds(conds []Condition, attr attrFunc) bool {
	if len(conds) == 0 {
		return true
	}
	for i := range conds {
		if conds[i].holds(attr) {
			return true
		}
	}
	return false
}

func (r *ElementRule) has(t format.MarkupRuleType) bool { return slices.Contains(r.RuleTypes, t) }

func (r *AttributeRule) has(t format.MarkupRuleType) bool { return slices.Contains(r.RuleTypes, t) }

// appliesTo reports whether the rule applies to the element named tag.
func (r *AttributeRule) appliesTo(tag string, attr attrFunc) bool {
	if len(r.OnlyTheseElements) > 0 && !slices.Contains(r.OnlyTheseElements, tag) {
		return false
	}
	if slices.Contains(r.AllElementsExcept, tag) {
		return false
	}
	return allHold(r.Conditions, attr)
}

// translatableAttributeOrder fixes the order in which the reader extracts the
// translatable attributes of one element, and so the numbering of their
// blocks. Attributes it does not list follow in document order.
var translatableAttributeOrder = []string{"title", "alt", "label", "placeholder", "value", "accesskey"}

// ruleSet is the resolved set of rules a reader applies: the defaults with a
// recipe's rules in place of theirs.
type ruleSet struct {
	elements          map[string]*ElementRule
	elementPatterns   []namedPattern[*ElementRule]
	attributes        map[string]*AttributeRule
	attributePatterns []namedPattern[*AttributeRule]

	// idAttributes are the attributes with an ATTRIBUTE_ID rule, by name.
	idAttributes []string

	// byTag and byAttr memoize rule lookups for the names in cacheable, a
	// finite set, so a document's made-up names cannot grow them.
	byTag  sync.Map // tag → []*ElementRule
	byAttr sync.Map // attribute → []*AttributeRule
}

// cacheable reports whether a lookup for name may be memoized: the name has a
// rule of its own, or it is one of the element and attribute names HTML
// defines.
func cacheable[R any](name string, named map[string]R) bool {
	if _, ok := named[name]; ok {
		return true
	}
	return atom.Lookup([]byte(name)) != 0
}

// namedPattern is a rule whose name is a regular expression, written in
// single quotes ('.*').
type namedPattern[R any] struct {
	name string
	re   *regexp.Regexp
	rule R
}

// ruleMaps are element and attribute rules by name.
type ruleMaps struct {
	elements   map[string]*ElementRule
	attributes map[string]*AttributeRule
}

// defaultRuleMaps are the rules of rules.yaml.
var defaultRuleMaps = sync.OnceValue(func() ruleMaps {
	var raw map[string]any
	if err := yaml.Unmarshal(defaultRulesYAML, &raw); err != nil {
		panic(fmt.Sprintf("html: rules.yaml: %v", err))
	}
	elements, err := parseElementRules("elements", raw["elements"])
	if err != nil {
		panic(fmt.Sprintf("html: rules.yaml: %v", err))
	}
	attributes, err := parseAttributeRules("attributes", raw["attributes"])
	if err != nil {
		panic(fmt.Sprintf("html: rules.yaml: %v", err))
	}
	return ruleMaps{elements, attributes}
})

// defaultRules is the rule set of a config that sets no rules.
var defaultRules = sync.OnceValue(func() *ruleSet {
	m := defaultRuleMaps()
	return newRuleSet(m.elements, m.attributes, nil, nil)
})

// newRuleSet resolves the default rules with the recipe's in their place,
// name by name.
func newRuleSet(defElements map[string]*ElementRule, defAttributes map[string]*AttributeRule,
	elements map[string]*ElementRule, attributes map[string]*AttributeRule,
) *ruleSet {
	rs := &ruleSet{elements: map[string]*ElementRule{}, attributes: map[string]*AttributeRule{}}
	for name, r := range mergeRules(defElements, elements) {
		if re := patternOf(name); re != nil {
			rs.elementPatterns = append(rs.elementPatterns, namedPattern[*ElementRule]{name, re, r})
			continue
		}
		rs.elements[name] = r
	}
	for name, r := range mergeRules(defAttributes, attributes) {
		if re := patternOf(name); re != nil {
			rs.attributePatterns = append(rs.attributePatterns, namedPattern[*AttributeRule]{name, re, r})
			continue
		}
		rs.attributes[name] = r
		if r.has(format.MarkupAttributeID) {
			rs.idAttributes = append(rs.idAttributes, name)
		}
	}
	sort.Slice(rs.elementPatterns, func(i, j int) bool { return rs.elementPatterns[i].name < rs.elementPatterns[j].name })
	sort.Slice(rs.attributePatterns, func(i, j int) bool { return rs.attributePatterns[i].name < rs.attributePatterns[j].name })
	sort.Strings(rs.idAttributes)
	return rs
}

func mergeRules[R any](defaults, overrides map[string]R) map[string]R {
	out := make(map[string]R, len(defaults)+len(overrides))
	maps.Copy(out, defaults)
	maps.Copy(out, overrides)
	return out
}

// isPattern reports whether a rule name is a regular expression in single
// quotes.
func isPattern(name string) bool {
	return len(name) >= 2 && name[0] == '\'' && name[len(name)-1] == '\''
}

// patternOf compiles a quoted rule name, or returns nil for a plain one. The
// parser has already refused a pattern that does not compile.
func patternOf(name string) *regexp.Regexp {
	if !isPattern(name) {
		return nil
	}
	return regexp.MustCompile("^(?:" + name[1:len(name)-1] + ")$")
}

// elementRules returns the rules for an element: its own, then the patterns
// that match its name.
func (rs *ruleSet) elementRules(tag string) []*ElementRule {
	if v, ok := rs.byTag.Load(tag); ok {
		return v.([]*ElementRule)
	}
	var out []*ElementRule
	if r := rs.elements[tag]; r != nil {
		out = append(out, r)
	}
	for _, p := range rs.elementPatterns {
		if p.re.MatchString(tag) {
			out = append(out, p.rule)
		}
	}
	if cacheable(tag, rs.elements) {
		rs.byTag.Store(tag, out)
	}
	return out
}

func (rs *ruleSet) attributeRules(name string) []*AttributeRule {
	if v, ok := rs.byAttr.Load(name); ok {
		return v.([]*AttributeRule)
	}
	var out []*AttributeRule
	if r := rs.attributes[name]; r != nil {
		out = append(out, r)
	}
	for _, p := range rs.attributePatterns {
		if p.re.MatchString(name) {
			out = append(out, p.rule)
		}
	}
	if cacheable(name, rs.attributes) {
		rs.byAttr.Store(name, out)
	}
	return out
}

// inline reports whether an element is an inline code.
func (rs *ruleSet) inline(tag string) bool {
	for _, r := range rs.elementRules(tag) {
		if r.has(format.MarkupInline) {
			return true
		}
	}
	return false
}

// inlineNode reports whether a parsed node is an element that is an inline
// code.
func (rs *ruleSet) inlineNode(n *html.Node) bool {
	return n.Type == html.ElementNode && rs.inline(n.Data)
}

// hasIncludedDescendant reports whether an element below n is included
// (INCLUDE), so an excluded inline element around it cannot be one code.
func (rs *ruleSet) hasIncludedDescendant(n *html.Node) bool {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if excluded, set := rs.exclusion(child.Data, nodeAttr(child)); set && !excluded {
			return true
		}
		if rs.hasIncludedDescendant(child) {
			return true
		}
	}
	return false
}

// holds reports whether a rule of the given type applies to the element.
func (rs *ruleSet) holds(tag string, attr attrFunc, t format.MarkupRuleType) bool {
	for _, r := range rs.elementRules(tag) {
		if r.has(t) && allHold(r.Conditions, attr) {
			return true
		}
	}
	return false
}

// group reports whether a GROUP rule applies to the element.
func (rs *ruleSet) group(tag string, attr attrFunc) bool {
	return rs.holds(tag, attr, format.MarkupGroup)
}

// preserveWhitespace reports whether a PRESERVE_WHITESPACE rule applies.
func (rs *ruleSet) preserveWhitespace(tag string, attr attrFunc) bool {
	return rs.holds(tag, attr, format.MarkupPreserveWhitespace)
}

// exclusion reports whether the element is excluded (EXCLUDE) or included
// (INCLUDE); set is false when neither rule applies, and the element keeps
// the state of its parent.
func (rs *ruleSet) exclusion(tag string, attr attrFunc) (excluded, set bool) {
	if rs.holds(tag, attr, format.MarkupExclude) {
		return true, true
	}
	if rs.holds(tag, attr, format.MarkupInclude) {
		return false, true
	}
	return false, false
}

// attributeHas reports whether the attribute of the element carries the
// rule: an element rule that maps it (through attrsOf) under conditions that
// hold, or an attribute rule of type t that applies to the element.
func (rs *ruleSet) attributeHas(tag, name string, attr attrFunc, attrsOf func(*ElementRule) map[string][]Condition, t format.MarkupRuleType) bool {
	for _, r := range rs.elementRules(tag) {
		if conds, ok := attrsOf(r)[name]; ok && anyHolds(conds, attr) {
			return true
		}
	}
	for _, r := range rs.attributeRules(name) {
		if r.has(t) && r.appliesTo(tag, attr) {
			return true
		}
	}
	return false
}

func translatableOf(r *ElementRule) map[string][]Condition { return r.TranslatableAttributes }
func writableOf(r *ElementRule) map[string][]Condition     { return r.WritableAttributes }
func readOnlyOf(r *ElementRule) map[string][]Condition     { return r.ReadOnlyAttributes }

// translatable reports whether the attribute's value is a block of its own.
func (rs *ruleSet) translatable(tag, name string, attr attrFunc) bool {
	return rs.attributeHas(tag, name, attr, translatableOf, format.MarkupAttributeTrans)
}

// translatableAttributes returns the translatable attributes among names (the
// element's attributes, each once, in document order) in extraction order.
func (rs *ruleSet) translatableAttributes(tag string, names []string, attr attrFunc) []string {
	var out []string
	for _, name := range names {
		if rs.translatable(tag, name, attr) {
			out = append(out, name)
		}
	}
	rank := func(name string) int {
		if i := slices.Index(translatableAttributeOrder, name); i >= 0 {
			return i
		}
		return len(translatableAttributeOrder)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// elementID returns the element's identifier: the first non-empty value of
// its rule's id attributes, then of the attributes with an ATTRIBUTE_ID rule.
func (rs *ruleSet) elementID(tag string, attr attrFunc) string {
	for _, r := range rs.elementRules(tag) {
		for _, name := range r.IDAttributes {
			if v, ok := attr(name); ok && v != "" {
				return v
			}
		}
	}
	for _, name := range rs.idAttributes {
		if v, ok := attr(name); ok && v != "" && rs.attributes[name].appliesTo(tag, attr) {
			return v
		}
	}
	return ""
}

// properties returns the block properties of an element: its identifier as
// "id", and the value of each writable or read-only attribute among names.
func (rs *ruleSet) properties(tag string, names []string, attr attrFunc) map[string]string {
	props := make(map[string]string)
	if id := rs.elementID(tag, attr); id != "" {
		props["id"] = id
	}
	for _, name := range names {
		if name == "id" {
			continue
		}
		v, ok := attr(name)
		if !ok || v == "" {
			continue
		}
		if rs.attributeHas(tag, name, attr, writableOf, format.MarkupAttributeWritable) ||
			rs.attributeHas(tag, name, attr, readOnlyOf, format.MarkupAttributeReadOnly) {
			props[name] = v
		}
	}
	return props
}

// nodeAttr looks up an attribute of a parsed element; the first one of a
// name wins, as the HTML parser keeps it.
func nodeAttr(n *html.Node) attrFunc {
	return newAttrIndex(n.Attr, true).get
}

// nodeAttrNames returns the names of a parsed element's attributes, each once,
// in document order.
func nodeAttrNames(n *html.Node) []string {
	return newAttrIndex(n.Attr, true).names()
}

// tokenAttr looks up an attribute of a start tag; the first one of a name
// wins.
func tokenAttr(attrs []html.Attribute) attrFunc {
	return newAttrIndex(attrs, false).get
}

// tokenAttrNames returns the names of a start tag's attributes, each once, in
// document order.
func tokenAttrNames(attrs []html.Attribute) []string {
	return newAttrIndex(attrs, false).names()
}

// smallAttrCount is the attribute count up to which an attrIndex scans the
// attributes rather than indexing them.
const smallAttrCount = 16

// attrIndex answers lookups over an element's attributes. Past smallAttrCount
// attributes it holds an index, so asking for every attribute of an element
// stays linear in the attribute count.
type attrIndex struct {
	attrs       []html.Attribute
	noNamespace bool
	// first maps a name to the position of its first attribute; nil while
	// the element has at most smallAttrCount attributes.
	first map[string]int
}

// newAttrIndex indexes attrs. With noNamespace, attributes in a namespace are
// left out.
func newAttrIndex(attrs []html.Attribute, noNamespace bool) *attrIndex {
	x := &attrIndex{attrs: attrs, noNamespace: noNamespace}
	if len(attrs) > smallAttrCount {
		x.first = make(map[string]int, len(attrs))
		for i, a := range attrs {
			if !x.skip(a) {
				if _, seen := x.first[a.Key]; !seen {
					x.first[a.Key] = i
				}
			}
		}
	}
	return x
}

func (x *attrIndex) skip(a html.Attribute) bool { return x.noNamespace && a.Namespace != "" }

// position returns the position of the first attribute of a name, or -1.
func (x *attrIndex) position(name string) int {
	if x.first != nil {
		if i, ok := x.first[name]; ok {
			return i
		}
		return -1
	}
	for i, a := range x.attrs {
		if a.Key == name && !x.skip(a) {
			return i
		}
	}
	return -1
}

func (x *attrIndex) get(name string) (string, bool) {
	if i := x.position(name); i >= 0 {
		return x.attrs[i].Val, true
	}
	return "", false
}

// names returns the attribute names, each once, in document order.
func (x *attrIndex) names() []string {
	names := make([]string, 0, len(x.attrs))
	for i, a := range x.attrs {
		if !x.skip(a) && x.position(a.Key) == i {
			names = append(names, a.Key)
		}
	}
	return names
}

// --- Parsing ---

var elementRuleTypes = []format.MarkupRuleType{
	format.MarkupTextUnit, format.MarkupInline, format.MarkupExclude, format.MarkupInclude,
	format.MarkupGroup, format.MarkupAttributesOnly, format.MarkupPreserveWhitespace,
}

var attributeRuleTypes = []format.MarkupRuleType{
	format.MarkupAttributeTrans, format.MarkupAttributeID,
	format.MarkupAttributeWritable, format.MarkupAttributeReadOnly,
}

var conditionOps = []format.MarkupConditionOp{format.MarkupEquals, format.MarkupNotEquals, format.MarkupMatches}

// parseElementRules reads an `elements` map: element name (or a quoted
// regular expression) to rule. A name with no rule removes the default one.
func parseElementRules(key string, val any) (map[string]*ElementRule, error) {
	m, err := ruleMap(key, val)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ElementRule, len(m))
	for name, v := range m {
		path := key + "." + name
		name, err := ruleName(path, name)
		if err != nil {
			return nil, err
		}
		fields, err := ruleMap(path, v)
		if err != nil {
			return nil, err
		}
		rule := &ElementRule{}
		for field, fv := range fields {
			fpath := path + "." + field
			switch field {
			case "rule_types":
				if rule.RuleTypes, err = ruleTypes(fpath, fv, elementRuleTypes); err != nil {
					return nil, err
				}
			case "conditions":
				if rule.Conditions, err = conditionList(fpath, fv); err != nil {
					return nil, err
				}
			case "id_attributes":
				if rule.IDAttributes, err = nameList(fpath, fv); err != nil {
					return nil, err
				}
			case "translatable_attributes":
				if rule.TranslatableAttributes, err = attributeConditions(fpath, fv); err != nil {
					return nil, err
				}
			case "writable_localizable_attributes":
				if rule.WritableAttributes, err = attributeConditions(fpath, fv); err != nil {
					return nil, err
				}
			case "read_only_localizable_attributes":
				if rule.ReadOnlyAttributes, err = attributeConditions(fpath, fv); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("%s: unknown key %q", path, field)
			}
		}
		out[name] = rule
	}
	return out, nil
}

// parseAttributeRules reads an `attributes` map: attribute name (or a quoted
// regular expression) to rule.
func parseAttributeRules(key string, val any) (map[string]*AttributeRule, error) {
	m, err := ruleMap(key, val)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*AttributeRule, len(m))
	for name, v := range m {
		path := key + "." + name
		name, err := ruleName(path, name)
		if err != nil {
			return nil, err
		}
		fields, err := ruleMap(path, v)
		if err != nil {
			return nil, err
		}
		rule := &AttributeRule{}
		for field, fv := range fields {
			fpath := path + "." + field
			switch field {
			case "rule_types":
				if rule.RuleTypes, err = ruleTypes(fpath, fv, attributeRuleTypes); err != nil {
					return nil, err
				}
			case "all_elements_except":
				if rule.AllElementsExcept, err = nameList(fpath, fv); err != nil {
					return nil, err
				}
			case "only_these_elements":
				if rule.OnlyTheseElements, err = nameList(fpath, fv); err != nil {
					return nil, err
				}
			case "conditions":
				if rule.Conditions, err = conditionList(fpath, fv); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("%s: unknown key %q", path, field)
			}
		}
		if len(rule.AllElementsExcept) > 0 && len(rule.OnlyTheseElements) > 0 {
			return nil, fmt.Errorf("%s: all_elements_except and only_these_elements exclude each other", path)
		}
		out[name] = rule
	}
	return out, nil
}

// ruleMap reads a map value; no value is an empty map.
func ruleMap(key string, val any) (map[string]any, error) {
	switch v := val.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		return v, nil
	default:
		return nil, fmt.Errorf("%s: expected a map, got %T", key, val)
	}
}

// ruleName lowercases a plain name and checks that a quoted one compiles.
func ruleName(key, name string) (string, error) {
	if !isPattern(name) {
		return strings.ToLower(name), nil
	}
	if _, err := regexp.Compile("^(?:" + name[1:len(name)-1] + ")$"); err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return name, nil
}

func nameList(key string, val any) ([]string, error) {
	names, err := format.StringList(key, val)
	if err != nil {
		return nil, err
	}
	for i := range names {
		names[i] = strings.ToLower(names[i])
	}
	return names, nil
}

func ruleTypes(key string, val any, allowed []format.MarkupRuleType) ([]format.MarkupRuleType, error) {
	names, err := format.StringList(key, val)
	if err != nil {
		return nil, err
	}
	out := make([]format.MarkupRuleType, 0, len(names))
	for i, n := range names {
		t := format.MarkupRuleType(strings.ToUpper(n))
		if !slices.Contains(allowed, t) {
			return nil, fmt.Errorf("%s[%d]: unknown rule type %q (expected one of %s)", key, i, n, joinTypes(allowed))
		}
		out = append(out, t)
	}
	return out, nil
}

func joinTypes[T ~string](ts []T) string {
	s := make([]string, len(ts))
	for i, t := range ts {
		s[i] = string(t)
	}
	return strings.Join(s, ", ")
}

// conditionList reads one condition, [attribute, operator, value], or a list
// of them. The value is one value or a list of values.
func conditionList(key string, val any) ([]Condition, error) {
	list, ok := val.([]any)
	if !ok {
		if ss, isStrings := val.([]string); isStrings {
			list = make([]any, len(ss))
			for i, s := range ss {
				list[i] = s
			}
		} else {
			return nil, fmt.Errorf("%s: expected [attribute, operator, value], got %T", key, val)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	if _, nested := list[0].([]any); !nested {
		c, err := condition(key, list)
		if err != nil {
			return nil, err
		}
		return []Condition{c}, nil
	}
	out := make([]Condition, 0, len(list))
	for i, item := range list {
		triple, ok := item.([]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d]: expected [attribute, operator, value], got %T", key, i, item)
		}
		c, err := condition(fmt.Sprintf("%s[%d]", key, i), triple)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func condition(key string, triple []any) (Condition, error) {
	if len(triple) != 3 {
		return Condition{}, fmt.Errorf("%s: expected [attribute, operator, value], got %d items", key, len(triple))
	}
	attr, ok := triple[0].(string)
	if !ok || attr == "" {
		return Condition{}, fmt.Errorf("%s: the attribute must be a name, got %v", key, triple[0])
	}
	opName, ok := triple[1].(string)
	op := format.MarkupConditionOp(strings.ToUpper(opName))
	if !ok || !slices.Contains(conditionOps, op) {
		return Condition{}, fmt.Errorf("%s: unknown operator %v (expected one of %s)", key, triple[1], joinTypes(conditionOps))
	}
	c := Condition{Attribute: strings.ToLower(attr), Op: op}
	switch v := triple[2].(type) {
	case []any:
		for _, item := range v {
			s, err := scalar(key, item)
			if err != nil {
				return Condition{}, err
			}
			c.Values = append(c.Values, s)
		}
	case []string:
		c.Values = append(c.Values, v...)
	default:
		s, err := scalar(key, v)
		if err != nil {
			return Condition{}, err
		}
		c.Values = []string{s}
	}
	if op == format.MarkupMatches {
		for _, v := range c.Values {
			re, err := regexp.Compile("^(?:" + v + ")$")
			if err != nil {
				return Condition{}, fmt.Errorf("%s: %w", key, err)
			}
			c.patterns = append(c.patterns, re)
		}
	}
	return c, nil
}

// scalar reads a condition value. YAML reads an unquoted true, or 3, as a
// boolean or a number; either is compared as the text it was written as.
func scalar(key string, v any) (string, error) {
	switch s := v.(type) {
	case string:
		return s, nil
	case bool, int, int64, float64:
		return fmt.Sprint(s), nil
	default:
		return "", fmt.Errorf("%s: expected a value, got %T", key, v)
	}
}

// attributeConditions reads the attributes of an element rule: a list of
// names, or a map of name to the conditions under which the rule applies to
// it (one condition, or a list of alternatives).
func attributeConditions(key string, val any) (map[string][]Condition, error) {
	if m, ok := val.(map[string]any); ok {
		out := make(map[string][]Condition, len(m))
		for name, cv := range m {
			var conds []Condition
			if cv != nil {
				var err error
				if conds, err = conditionList(key+"."+name, cv); err != nil {
					return nil, err
				}
			}
			out[strings.ToLower(name)] = conds
		}
		return out, nil
	}
	names, err := nameList(key, val)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]Condition, len(names))
	for _, n := range names {
		out[n] = nil
	}
	return out, nil
}
