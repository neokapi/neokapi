package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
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

// pushRefusal is why a push may not land: an HTTP status, a stable code from
// host/venue/client (Push*Code) and a sentence. A zero status lets it land.
type pushRefusal struct {
	status int
	code   string
	msg    string
}

// write answers the request with the refusal: the sentence in "error" and the
// code in "code".
func (r pushRefusal) write(c *echo.Context) error {
	return apiErr(c, r.status, r.msg, map[string]any{"code": r.code})
}

// codeStreamLookupFailed is the stable code for a stream that could not be
// read.
const codeStreamLookupFailed = "stream_lookup_failed"

// streamUnavailable answers a push whose stream could not be read with a 503
// that asks for another try, and logs the cause.
func streamUnavailable(c *echo.Context, err error) error {
	if resp, ok := unavailableErr(c, err); ok {
		return resp
	}
	slog.ErrorContext(c.Request().Context(), "the stream of a push could not be read",
		"path", c.Path(), "reference", apierror.RequestID(c), "error", err)
	return apiErr(c, http.StatusServiceUnavailable, codeStreamLookupFailed)
}

// pushStreamRefusal says why a push may not land on its stream, or a zero
// refusal when it may. It returns an error when the stream could not be read.
func (s *Server) pushStreamRefusal(ctx context.Context, m *pushCommitManifest, parts pushParts) (pushRefusal, error) {
	if m.Preview {
		if !emptyJSON(m.Terms) {
			return pushRefusal{http.StatusBadRequest, apiclient.PushPreviewContentOnlyCode,
				"a preview push carries content only, and this one carries terminology edits"}, nil
		}
		for _, key := range previewPushParts {
			if !emptyJSON(parts[key]) {
				return pushRefusal{http.StatusBadRequest, apiclient.PushPreviewContentOnlyCode,
					"a preview push carries content only, and this one carries " + key}, nil
			}
		}
	}
	return s.streamKindRefusal(ctx, m.ProjectID, m.Stream, m.Preview, m.Origin)
}

// streamKindRefusal says why a push, a preview of the given origin or an
// ordinary one, may not land on its stream. The push's init and its commit
// both ask, so a refused push uploads nothing. It returns an error when the
// stream could not be read.
func (s *Server) streamKindRefusal(ctx context.Context, projectID, stream string, preview bool, origin *venue.OverlayOrigin) (pushRefusal, error) {
	stream = bstore.RunStream(stream)
	if preview {
		if stream == mainStream {
			return pushRefusal{http.StatusBadRequest, apiclient.PushPreviewTargetCode,
				"a preview push lands in an overlay over main, never in main"}, nil
		}
		var o venue.OverlayOrigin
		if origin != nil {
			o = *origin
		}
		if err := o.Validate(); err != nil {
			return pushRefusal{http.StatusBadRequest, apiclient.PushPreviewTargetCode, err.Error()}, nil
		}
		if _, ok := s.ContentStore.(platstore.StreamBranchStore); !ok {
			return pushRefusal{http.StatusBadRequest, apiclient.PushPreviewTargetCode,
				"this server keeps no overlay streams, so it takes no preview push"}, nil
		}
	}
	if s.ContentStore == nil || stream == mainStream {
		return pushRefusal{}, nil
	}
	st, err := s.ContentStore.GetStream(ctx, projectID, stream)
	if errors.Is(err, sql.ErrNoRows) {
		return pushRefusal{}, nil // a new stream: the worker creates it with the push's kind
	}
	if err != nil {
		return pushRefusal{}, fmt.Errorf("read the kind of stream %s: %w", stream, err)
	}
	switch {
	case preview && !st.IsOverlay():
		return pushRefusal{http.StatusConflict, apiclient.PushPreviewTargetCode,
			fmt.Sprintf("stream %q is a branch stream, and a preview push lands only in an overlay", stream)}, nil
	case !preview && st.IsOverlay():
		return pushRefusal{http.StatusConflict, apiclient.PushOverlayNeedsPreviewCode,
			fmt.Sprintf("stream %q is an overlay, which takes only a preview push: push to it with --preview", stream)}, nil
	case preview && st.Origin() != *origin:
		return pushRefusal{http.StatusConflict, apiclient.PushPreviewTargetCode,
			fmt.Sprintf("stream %q is the overlay of %s, and this preview is for %s", stream, st.Origin(), *origin)}, nil
	}
	return pushRefusal{}, nil
}
