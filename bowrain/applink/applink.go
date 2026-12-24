// Package applink builds the addresses of the web app's pages that
// notifications, emails and pull request checks open. Each page has one
// function here, so a page that moves changes its address in one place.
//
// A link is a path from the app's root, such as "/acme/p/x/s/main/runs", and
// the app opens it as it stands. Absolute puts the app's origin in front of it
// for a reader who is outside the app.
package applink

import (
	"net/url"
	"strings"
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

// Tasks is the workspace's task board.
func Tasks(ws string) string { return in(Workspace(ws), "/tasks") }

// ChangeSet is the page one change to the workspace's context is decided on.
func ChangeSet(ws, id string) string {
	return in(Workspace(ws), "/context/changes/"+url.PathEscape(id))
}

// Voice is the page that shows the workspace's voice scores over time.
func Voice(ws string) string { return in(Workspace(ws), "/context/dashboard") }

// Project is a project's own page on a stream. With no project it is the
// workspace's.
func Project(ws, project, stream string) string { return stage(ws, project, stream, "") }

// Languages is the state of a project's languages on a stream.
func Languages(ws, project, stream string) string { return stage(ws, project, stream, "/languages") }

// Review is a project's review queue on a stream.
func Review(ws, project, stream string) string { return stage(ws, project, stream, "/review") }

// SourceProposals is the review queue opened on the proposed source changes.
func SourceProposals(ws, project, stream string) string {
	return stage(ws, project, stream, "/review?proposals=true")
}

// Runs is a project's run history on a stream.
func Runs(ws, project, stream string) string { return stage(ws, project, stream, "/runs") }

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
	return stage(ws, project, stream, "/translate/"+strings.Join(parts, "/")+"?block="+url.QueryEscape(block))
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

// stage is a page of a project on a stream.
func stage(ws, project, stream, page string) string {
	if project == "" {
		return Workspace(ws)
	}
	if stream == "" {
		stream = defaultStream
	}
	return in(Workspace(ws), "/p/"+url.PathEscape(project)+"/s/"+url.PathEscape(stream)+page)
}

// in is a page of the workspace at base, or "" when there is no workspace.
func in(base, page string) string {
	if base == "" {
		return ""
	}
	return base + page
}
