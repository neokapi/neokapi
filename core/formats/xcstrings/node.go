package xcstrings

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/internal/jsonscan"
)

// scanPrefix names this format in the shared JSON scanner's error messages.
const scanPrefix = "xcstrings scanner"

// maxDepth bounds how deep an entry nests, so a hostile document cannot
// exhaust the stack. A real entry nests about ten levels.
const maxDepth = 200

// node is a JSON value with the bytes it was written in, so a document nobody
// changed is written back byte for byte, and one that was changed keeps every
// byte outside the change.
type node struct {
	typ    jsonscan.TokenType
	prefix string // the white space before it
	raw    string // a scalar or an array as written, empty for an object
	text   string // the text of a string

	members []*member // an object's, in their order
	outer   string    // the white space before the member an object is the value of
	indent  string    // the white space before a member added to it
	end     string    // the white space before its closing brace
}

// member is one member of an object. comma is the white space before the comma
// that follows it.
type member struct {
	prefix, raw, key, colon, comma string
	value                          *node
}

// tokens hands out the tokens of a document one by one.
type tokens func() (jsonscan.Token, error)

// unexpected is the error of a token the grammar has no place for.
func unexpected(t jsonscan.Token) error {
	if t.Type == jsonscan.EOF {
		return errors.New("xcstrings: the document ends too early")
	}
	return fmt.Errorf("xcstrings: unexpected %s", t.Raw)
}

// expect takes the next token, which must be of type typ.
func (next tokens) expect(typ jsonscan.TokenType) (jsonscan.Token, error) {
	t, err := next()
	if err == nil && t.Type != typ {
		err = unexpected(t)
	}
	return t, err
}

// value reads one value, depth objects inside the first.
func (next tokens) value(depth int) (*node, error) {
	t, err := next()
	if err != nil {
		return nil, err
	}
	n := &node{typ: t.Type, prefix: t.Prefix, raw: t.Raw, text: t.Value}
	switch t.Type {
	case jsonscan.String, jsonscan.Number, jsonscan.True, jsonscan.False, jsonscan.Null:
		return n, nil
	case jsonscan.ArrayStart:
		n.raw, err = next.array()
		return n, err
	case jsonscan.ObjectStart:
	default:
		return nil, unexpected(t)
	}
	if depth == maxDepth {
		return nil, errors.New("xcstrings: an entry nests too deep")
	}
	n.raw = ""
	end, err := next.members(func(m *member) (err error) {
		if m.value, err = next.value(depth + 1); err == nil {
			m.value.outer = m.prefix
			n.members = append(n.members, m)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	n.end = end.Prefix
	if len(n.members) > 0 {
		n.indent = n.members[0].prefix
	}
	return n, nil
}

// members walks the members of an object whose opening brace has been read. It
// calls fn after each colon, where fn reads the value. It returns the closing
// brace.
func (next tokens) members(fn func(*member) error) (jsonscan.Token, error) {
	t, err := next()
	if err != nil || t.Type == jsonscan.ObjectEnd {
		return t, err
	}
	for {
		if t.Type != jsonscan.String {
			return t, unexpected(t)
		}
		m := &member{prefix: t.Prefix, raw: t.Raw, key: t.Value}
		if t, err = next.expect(jsonscan.Colon); err != nil {
			return t, err
		}
		m.colon = t.Prefix
		if err = fn(m); err != nil {
			return t, err
		}
		if t, err = next(); err != nil || t.Type == jsonscan.ObjectEnd {
			return t, err
		}
		if t.Type != jsonscan.Comma {
			return t, unexpected(t)
		}
		m.comma = t.Prefix
		if t, err = next(); err != nil {
			return t, err
		}
	}
}

// object walks an object as members does, and writes its bytes to out, all but
// the values fn reads. out may be nil.
func (next tokens) object(out func(string), fn func(*member) error) error {
	if out == nil {
		out = func(string) {}
	}
	t, err := next.expect(jsonscan.ObjectStart)
	if err != nil {
		return err
	}
	out(t.Prefix + t.Raw)
	var last *member
	t, err = next.members(func(m *member) error {
		if last != nil {
			out(last.comma + ",")
		}
		last = m
		out(m.prefix + m.raw + m.colon + ":")
		return fn(m)
	})
	if err == nil {
		out(t.Prefix + t.Raw)
	}
	return err
}

// array reads the rest of an array whose opening bracket has been read, and
// returns it as written.
func (next tokens) array() (string, error) {
	var raw strings.Builder
	raw.WriteByte('[')
	for open := 1; open > 0; {
		t, err := next()
		if err != nil {
			return "", err
		}
		switch t.Type {
		case jsonscan.EOF:
			return "", unexpected(t)
		case jsonscan.ObjectStart, jsonscan.ArrayStart:
			open++
		case jsonscan.ObjectEnd, jsonscan.ArrayEnd:
			open--
		}
		raw.WriteString(t.Prefix)
		raw.WriteString(t.Raw)
	}
	return raw.String(), nil
}

// write writes the value through out. leaf takes over the writing of a value
// it returns true for, and may be nil.
func (n *node) write(out func(string), leaf func(*node) bool) {
	if leaf != nil && leaf(n) {
		return
	}
	out(n.prefix)
	if n.typ != jsonscan.ObjectStart {
		out(n.raw)
		return
	}
	out("{")
	for i, m := range n.members {
		if i > 0 {
			out(n.members[i-1].comma)
			out(",")
		}
		out(m.prefix)
		out(m.raw)
		out(m.colon)
		out(":")
		m.value.write(out, leaf)
	}
	out(n.end)
	out("}")
}

// get is the value of a member, nil where n is no object or lacks it.
func (n *node) get(key string) *node {
	if n == nil {
		return nil
	}
	if i := n.find(key); i >= 0 {
		return n.members[i].value
	}
	return nil
}

func (n *node) find(key string) int {
	return slices.IndexFunc(n.members, func(m *member) bool { return m.key == key })
}

// str is the text of a string member, and whether it is one.
func (n *node) str(key string) (string, bool) {
	v := n.get(key)
	if v == nil || v.typ != jsonscan.String {
		return "", false
	}
	return v.text, true
}

// isObject returns an error that names the value where it is no object.
func (n *node) isObject(name string) error {
	if n.typ == jsonscan.ObjectStart {
		return nil
	}
	return fmt.Errorf("%s is not an object", name)
}

// setText makes the string another one.
func (n *node) setText(text string) {
	n.raw, n.text = encodeJSONString(text), text
}

func object(members ...*member) *node {
	return &node{typ: jsonscan.ObjectStart, members: members}
}

func stringNode(text string) *node {
	n := &node{typ: jsonscan.String}
	n.setText(text)
	return n
}

func (n *node) clone() *node {
	c := *n
	c.members = make([]*member, len(n.members))
	for i, m := range n.members {
		cm := *m
		cm.value = m.value.clone()
		c.members[i] = &cm
	}
	return &c
}

// layout is how a document lays out its objects: the white space one level
// adds, and the white space around a colon. A document on one line has no unit.
type layout struct{ unit, colon, space string }

// xcode is the layout Xcode writes.
var xcode = layout{unit: "  ", colon: " ", space: " "}

// of is the layout of an object in a document laid out as l says: an object can
// be on one line in a document that has lines.
func (l layout) of(n *node) layout {
	if n == nil || len(n.members) == 0 {
		return l
	}
	m := n.members[0]
	l.colon, l.space = m.colon, m.value.prefix
	if !strings.Contains(n.indent, "\n") {
		l.unit = ""
	} else if u, ok := strings.CutPrefix(m.value.indent, n.indent); ok && u != "" {
		l.unit = u
	}
	return l
}

// put adds a member to an object, in front of the first that sorts after it,
// and lays its value out.
func (n *node) put(l layout, key string, value *node) *node {
	at := slices.IndexFunc(n.members, func(m *member) bool { return m.key > key })
	if at < 0 {
		at = len(n.members)
	}
	if at == 0 && len(n.members) == 0 {
		// An empty object has nothing that shows how its members stand.
		n.indent, n.end = n.outer+l.unit, n.outer
	}
	m := &member{prefix: n.indent, raw: encodeJSONString(key), key: key, colon: l.colon, value: value}
	n.members = slices.Insert(n.members, at, m)
	l.apply(value, n.indent)
	return value
}

// apply lays out a value whose own member has the white space outer before it.
func (l layout) apply(n *node, outer string) {
	n.prefix = l.space
	if n.typ != jsonscan.ObjectStart {
		return
	}
	n.outer, n.indent, n.end = outer, outer+l.unit, outer
	for _, m := range n.members {
		m.prefix, m.colon, m.comma = n.indent, l.colon, ""
		l.apply(m.value, n.indent)
	}
}
