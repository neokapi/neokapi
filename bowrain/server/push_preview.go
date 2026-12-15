package server

import (
	"context"
	"fmt"
	"net/http"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/host/venue/overlay"
)

// A preview push (#4487) carries a pull request's content, and nothing else,
// into the pull request's overlay stream over main, named "pr/<n>". The
// worker creates the overlay on the first preview and publishes
// source.preview.pushed instead of connector.push.completed, so nothing that
// drafts with AI hears of it. The reconciler recycles and checks an overlay's
// work and drafts none of it.
//
// A stream keeps the kind it was created with: a preview lands only in an
// overlay, and a push that is not a preview never lands in one, nor in a
// stream named like one.

// previewPushParts are the members of a commit body a preview may not carry:
// the declared context, the decision record, the edition writes and the
// context ledger, each of which writes the project rather than the stream.
var previewPushParts = []string{"contexts", "decisions", "writes", "context_objects"}

// pushStreamRefusal says why a push may not land on its stream, as an HTTP
// status and a message, or 0 when it may.
func (s *Server) pushStreamRefusal(ctx context.Context, m *pushCommitManifest, parts pushParts) (int, string) {
	stream := bstore.RunStream(m.Stream)
	if m.Preview {
		if m.PullRequest < 1 {
			return http.StatusBadRequest, "a preview push is for a pull request, and this one names none"
		}
		if want := overlay.StreamName(m.PullRequest); stream != want {
			return http.StatusBadRequest, fmt.Sprintf("a preview push for pull request %d lands in stream %q, and this one names %q", m.PullRequest, want, stream)
		}
		if !emptyJSON(m.Terms) {
			return http.StatusBadRequest, "a preview push carries content only, and this one carries terminology edits"
		}
		for _, key := range previewPushParts {
			if !emptyJSON(parts[key]) {
				return http.StatusBadRequest, "a preview push carries content only, and this one carries " + key
			}
		}
		if _, ok := s.ContentStore.(platstore.StreamBranchStore); !ok {
			return http.StatusBadRequest, "this server keeps no overlay streams, so it takes no preview push"
		}
	}
	if !m.Preview && overlay.IsStreamName(stream) {
		return http.StatusConflict, fmt.Sprintf("stream %q is named for a pull request's overlay, which only a preview push writes: push to it with --preview", stream)
	}
	if s.ContentStore == nil || stream == mainStream {
		return 0, ""
	}
	st, err := s.ContentStore.GetStream(ctx, m.ProjectID, stream)
	if err != nil || st == nil {
		return 0, "" // a new stream: the worker creates it with the push's kind
	}
	switch {
	case m.Preview && !st.IsOverlay():
		return http.StatusConflict, fmt.Sprintf("stream %q is a branch stream, and a preview push lands only in an overlay", stream)
	case !m.Preview && st.IsOverlay():
		return http.StatusConflict, fmt.Sprintf("stream %q is a pull request's overlay, which takes only a preview push: push to it with --preview", stream)
	}
	return 0, ""
}
