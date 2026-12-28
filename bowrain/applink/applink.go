// Package applink builds the addresses of the web app's pages that
// notifications, emails and pull request checks open. Each page has one
// function here, so a page that moves changes its address in one place.
//
// A link is a path from the app's root, such as "/acme/review?project=x", and the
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

	"github.com/neokapi/neokapi/core/passage"
)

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

// Home is a project's own page on a stream: what waits, what changed and how
// far each language is. With no project it is the workspace's.
func Home(ws, project, stream string) string { return place(ws, "", project, stream) }

// ChangeSet is the review queue opened on one change to the workspace's
// context.
func ChangeSet(ws, id string) string {
	return in(Workspace(ws), "/review?item="+url.QueryEscape("change:"+id))
}

// EmailSettings is where a person turns off the emails the workspace sends
// them.
func EmailSettings(ws string) string { return in(Workspace(ws), "/user-settings?show=emails") }

// Billing is where the owner subscribes, and where the plan of the workspace is.
func Billing(ws string) string { return in(Workspace(ws), "/settings/billing") }

// Voice is the page that shows the workspace's voice scores over time.
func Voice(ws string) string { return in(Workspace(ws), "/context/voice/compliance") }

// Project is a project's documents on a stream. With no project it is the
// workspace's own page.
func Project(ws, project, stream string) string { return place(ws, "/content", project, stream) }

// Language is a project's documents in one language, with how far each is. With
// no language it is the project's own page, which lists them.
func Language(ws, project, stream, locale string) string {
	if ws == "" || project == "" || locale == "" {
		return Home(ws, project, stream)
	}
	return Project(ws, project, stream) + "&locale=" + url.QueryEscape(locale)
}

// ToTranslate is a project's documents with a text that is not translated into
// a language yet. With no language it is all of its documents.
func ToTranslate(ws, project, stream, locale string) string {
	if ws == "" || project == "" || locale == "" {
		return Project(ws, project, stream)
	}
	return Language(ws, project, stream, locale) + "&show=untranslated"
}

// Review is a project's review queue on a stream. With no project it is the
// queue of every project.
func Review(ws, project, stream string) string {
	if project == "" {
		return in(Workspace(ws), "/review")
	}
	return place(ws, "/review", project, stream)
}

// SourceProposal is the review queue opened on one proposed change to the
// source, among the others.
func SourceProposal(ws, project, stream, id string) string {
	if ws == "" || project == "" {
		return Workspace(ws)
	}
	return Review(ws, project, stream) + "&kind=source&item=" + url.QueryEscape("source:"+id)
}

// Passage is a text of a project in its document, for whoever may read it: the
// block and the edition at names. A link is stored, mailed and written into a
// pull request, so it leaves out the words at names. An address of a document
// alone opens the document.
func Passage(ws, project, stream string, at passage.Address) string {
	if ws == "" || project == "" || at.Doc == "" {
		return Project(ws, project, stream)
	}
	// A site at the root writes the path alone.
	site := passage.Site{Server: "/", Workspace: ws, Project: project, Stream: stream}
	return site.Link(at.WholeBlock())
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
	if stream != "" && stream != passage.MainStream {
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
