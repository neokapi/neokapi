package server

import (
	"context"
	"fmt"
	"net/http"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
)

// A preview push (#4487) carries a proposed change's content, and nothing
// else, into an overlay stream over main. It names the overlay and its
// origin: a GitHub pull request ("pr/<n>"), a GitLab merge request, or a
// named preview. The worker creates the overlay on the first preview, records
// the origin, and publishes source.preview.pushed instead of
// connector.push.completed, so nothing that drafts with AI hears of it. The
// reconciler recycles and checks an overlay's work and drafts none of it.
//
// A stream keeps the kind and the origin it was created with: a preview lands
// only in an overlay of its own origin, and a push that is not a preview never
// lands in an overlay.

// previewPushParts are the members of a commit body a preview may not carry:
// the declared context, the decision record, the edition writes and the
// context ledger, each of which writes the project rather than the stream.
var previewPushParts = []string{"contexts", "decisions", "writes", "context_objects"}

// pushStreamRefusal says why a push may not land on its stream, as an HTTP
// status and a message, or 0 when it may.
func (s *Server) pushStreamRefusal(ctx context.Context, m *pushCommitManifest, parts pushParts) (int, string) {
	if m.Preview {
		if !emptyJSON(m.Terms) {
			return http.StatusBadRequest, "a preview push carries content only, and this one carries terminology edits"
		}
		for _, key := range previewPushParts {
			if !emptyJSON(parts[key]) {
				return http.StatusBadRequest, "a preview push carries content only, and this one carries " + key
			}
		}
	}
	return s.streamKindRefusal(ctx, m.ProjectID, m.Stream, m.Preview, m.Origin)
}

// streamKindRefusal says why a push, a preview of the given origin or an
// ordinary one, may not land on its stream. The push's init and its commit
// both ask, so a refused push uploads nothing.
func (s *Server) streamKindRefusal(ctx context.Context, projectID, stream string, preview bool, origin *venue.OverlayOrigin) (int, string) {
	stream = bstore.RunStream(stream)
	if preview {
		if stream == mainStream {
			return http.StatusBadRequest, "a preview push lands in an overlay over main, never in main"
		}
		var o venue.OverlayOrigin
		if origin != nil {
			o = *origin
		}
		if err := o.Validate(); err != nil {
			return http.StatusBadRequest, err.Error()
		}
		if _, ok := s.ContentStore.(platstore.StreamBranchStore); !ok {
			return http.StatusBadRequest, "this server keeps no overlay streams, so it takes no preview push"
		}
	}
	if s.ContentStore == nil || stream == mainStream {
		return 0, ""
	}
	st, err := s.ContentStore.GetStream(ctx, projectID, stream)
	if err != nil || st == nil {
		return 0, "" // a new stream: the worker creates it with the push's kind
	}
	switch {
	case preview && !st.IsOverlay():
		return http.StatusConflict, fmt.Sprintf("stream %q is a branch stream, and a preview push lands only in an overlay", stream)
	case !preview && st.IsOverlay():
		return http.StatusConflict, fmt.Sprintf("stream %q is an overlay, which takes only a preview push: push to it with --preview", stream)
	case preview && st.Origin() != *origin:
		return http.StatusConflict, fmt.Sprintf("stream %q is the overlay of %s, and this preview is for %s", stream, st.Origin(), *origin)
	}
	return 0, ""
}
