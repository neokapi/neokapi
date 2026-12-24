// Package applink builds the addresses of the web app's pages that
// notifications, emails and pull request checks open. Each page has one
// function here, so a page that moves changes its address in one place.
//
// A link is a path from the app's root, such as "/acme/runs?project=x", and the
// app opens it as it stands. Absolute puts the app's origin in front of it for
// a reader who is outside the app.
//
// Stored notifications and sent emails keep the address they were written
// with. When a workspace changes its own, a notification gets the new one as it
// is read (At). A page that moves also needs a redirect from its old address in the
// app's route table, with a row in routes/index.test.ts.
package applink

import (
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// defaultStream is the stream a link names when its caller knows none.
const defaultStream = "main"

// Workspace is the workspace's own page. An empty workspace has no link.
func Workspace(ws string) string {
	if ws == "" {
		return ""
	}
	return "/" + url.PathEscape(ws)
}

// At is the page of link in the workspace with the slug ws. link is one of this
// package's links to a page of a workspace, written under another address.
func At(ws, link string) string {
	rest := strings.TrimPrefix(link, "/")
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		return Workspace(ws) + rest[i:]
	}
	return Workspace(ws)
}

// Join is where a person accepts an invite.
func Join(code string) string { return "/join/" + url.PathEscape(code) }

// Claim is where a person takes over a project made without an account.
func Claim(token string) string { return "/claim/" + url.PathEscape(token) }

// ConfirmEmail is where a person confirms a new email address.
func ConfirmEmail(token string) string {
	return "/account/confirm-email?token=" + url.QueryEscape(token)
}

// Tasks is the workspace's task board.
func Tasks(ws string) string { return in(Workspace(ws), "/tasks") }

// ChangeSet is the review queue opened on one change to the workspace's
// context.
func ChangeSet(ws, id string) string {
	return in(Workspace(ws), "/review?item="+url.QueryEscape("change:"+id))
}

// EmailSettings is where a person turns off the emails the workspace sends
// them.
func EmailSettings(ws string) string { return in(Workspace(ws), "/user-settings?show=emails") }

// Voice is the page that shows the workspace's voice scores over time.
func Voice(ws string) string { return in(Workspace(ws), "/context/voice/compliance") }

// Project is a project's documents on a stream. With no project it is the
// workspace's own page.
func Project(ws, project, stream string) string { return place(ws, "/content", project, stream) }

// ToTranslate is a project's documents with a text that is not translated into
// a language yet. With no language it is all of its documents.
func ToTranslate(ws, project, stream, locale string) string {
	link := Project(ws, project, stream)
	if ws == "" || project == "" || locale == "" {
		return link
	}
	return link + "&locale=" + url.QueryEscape(locale) + "&show=untranslated"
}

// Languages is the state of a project's languages on a stream.
func Languages(ws, project, stream string) string {
	return place(ws, "/content/languages", project, stream)
}

// Review is a project's review queue on a stream.
func Review(ws, project, stream string) string { return place(ws, "/review", project, stream) }

// SourceProposals is the review queue narrowed to the proposed source changes.
func SourceProposals(ws, project, stream string) string {
	if ws == "" || project == "" {
		return Workspace(ws)
	}
	return Review(ws, project, stream) + "&kind=source"
}

// Runs is a project's run history on a stream.
func Runs(ws, project, stream string) string { return place(ws, "/runs", project, stream) }

// Block is one block of a file, open in the editor beside its notes.
func Block(ws, project, stream, item, block string) string {
	if item == "" {
		return Project(ws, project, stream)
	}
	// The item is a path and keeps its slashes.
	parts := strings.Split(item, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	if project == "" {
		return Workspace(ws)
	}
	if stream == "" {
		stream = defaultStream
	}
	return in(Workspace(ws), "/p/"+url.PathEscape(project)+"/s/"+url.PathEscape(stream)+
		"/translate/"+strings.Join(parts, "/")+"?block="+url.QueryEscape(block))
}

// Document is a file of a project at one of its blocks, for whoever may read it.
func Document(ws, project, stream, item, block string) string {
	if ws == "" || project == "" || item == "" {
		return Project(ws, project, stream)
	}
	// A site at the root writes the path alone.
	site := passage.Site{Server: "/", Workspace: ws, Project: project, Stream: stream}
	return site.Link(passage.At(item, block, model.EditionKey{}))
}

// Absolute is the address a reader outside the app can open: link behind the
// app's origin. A link that already names its site, such as a pull request's,
// is returned as it is. The answer is "" for an empty link, and for a path when
// the deployment has not been told its origin.
func Absolute(origin, link string) string {
	if u, err := url.Parse(link); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
		return link
	}
	origin = strings.TrimSuffix(origin, "/")
	if origin == "" || !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//") {
		return ""
	}
	return origin + link
}

// place is a page of the workspace with a project and stream picked. The app
// leaves the default stream out of its addresses, and so does this.
func place(ws, page, project, stream string) string {
	if ws == "" || project == "" {
		return Workspace(ws)
	}
	link := in(Workspace(ws), page) + "?project=" + url.QueryEscape(project)
	if stream != "" && stream != defaultStream {
		link += "&stream=" + url.QueryEscape(stream)
	}
	return link
}

// in is a page of the workspace at base, or "" when there is no workspace.
func in(base, page string) string {
	if base == "" {
		return ""
	}
	return base + page
}
