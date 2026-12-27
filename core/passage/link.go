package passage

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Site is where a project's content is served: a server, a workspace, a
// project in it and one of the project's streams.
type Site struct {
	// Server is the server's origin, such as https://content.example.com.
	Server string
	// Workspace is the workspace's slug.
	Workspace string
	// Project is the project's id.
	Project string
	// Stream is the stream, MainStream when empty.
	Stream string
}

// MainStream is the stream a link names when none is given.
const MainStream = "main"

// linkMark is the path segment before the document in a link.
const linkMark = "at"

// Link is the one link that opens a on s, on the web, on a phone and on a
// desktop:
//
//	<server>/<workspace>/p/<project>/s/<stream>/at/<document>?block=…&edition=…#words=…&occurrence=…
//
// The words are content, so they travel in the fragment, which a browser sends
// to no server. A page can still read the fragment: a client that opens a link
// takes it out of the address before it reports the address anywhere.
//
// Each part is percent-encoded, and the parts the address does not name are
// left out. It is empty when s names no server, workspace or project, or a no
// document.
func (s Site) Link(a Address) string {
	if s.Server == "" || s.Workspace == "" || s.Project == "" || a.Doc == "" {
		return ""
	}
	stream := s.Stream
	if stream == "" {
		stream = MainStream
	}
	segments := []string{s.Workspace, "p", s.Project, "s", stream, linkMark}
	segments = append(segments, strings.Split(a.Doc, "/")...)
	var b strings.Builder
	b.WriteString(strings.TrimRight(s.Server, "/"))
	for _, seg := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(seg))
	}
	sep := byte('?')
	add := func(name, value string) {
		if value == "" {
			return
		}
		b.WriteByte(sep)
		b.WriteString(name)
		b.WriteByte('=')
		// A space is %20 rather than +, so the link reads the same in a path
		// and in a query.
		b.WriteString(strings.ReplaceAll(url.QueryEscape(value), "+", "%20"))
		sep = '&'
	}
	add("block", a.Block)
	add("edition", a.EditionText())
	sep = '#'
	add("words", a.Words)
	if a.Occurrence > 0 {
		add("occurrence", strconv.Itoa(a.Occurrence))
	}
	return b.String()
}

// ParseLink reads a link Site.Link wrote. It returns a *change.Error with
// CodeInvalid for any other URL.
func ParseLink(raw string) (Site, Address, error) {
	refuse := func(message string) (Site, Address, error) {
		return Site{}, Address{}, &change.Error{Code: change.CodeInvalid, Field: "link", Message: message}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return refuse("the link is no web address")
	}
	segments := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i, seg := range segments {
		if segments[i], err = url.PathUnescape(seg); err != nil {
			return refuse("the link's path does not decode")
		}
	}
	if len(segments) < 7 || segments[1] != "p" || segments[3] != "s" || segments[5] != linkMark {
		return refuse("the link has no place in a project")
	}
	site := Site{
		Server:    (&url.URL{Scheme: u.Scheme, Host: u.Host}).String(),
		Workspace: segments[0], Project: segments[2], Stream: segments[4],
	}
	q := u.Query()
	edition, err := model.ParseEditionKey(q.Get("edition"))
	if err != nil {
		return refuse("the link has no valid edition: " + err.Error())
	}
	a := At(strings.Join(segments[6:], "/"), q.Get("block"), edition)
	exact, err := url.ParseQuery(u.EscapedFragment())
	if err != nil {
		return refuse("the link's words do not decode")
	}
	a.Words = exact.Get("words")
	if n := exact.Get("occurrence"); n != "" {
		if a.Occurrence, err = strconv.Atoi(n); err != nil {
			return refuse("the link's occurrence is no number")
		}
	}
	if err := a.Validate(); err != nil {
		return Site{}, Address{}, err
	}
	return site, a, nil
}
