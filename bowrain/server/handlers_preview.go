package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/editor"
	htmlformat "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/venue"
)

// HandleRenderDocumentPreview returns a full HTML preview of one item, in the
// edition the locale parameter names: the document's own when it names none.
// A block nobody has translated shows the document's own wording. An edition
// in a language the project does not write answers 404.
// GET /:ws/:id/preview/:ref?item=…&locale=nb
//
// The markup is the reader's own rendering where the format has one, else one
// built from the stored BlockIndex, else a list of the stored blocks.
//
// The response is document-derived HTML and is served sandboxed. See sandboxCSP:
// this route sits on the authenticated /:ws group, so it shares an origin with
// the application, and the markup it returns is reproduced verbatim from an
// uploaded document rather than escaped. Reproducing the markup is the
// feature.
func (s *Server) HandleRenderDocumentPreview(c *echo.Context) error {
	// Set before any branch: every response from this route is sandboxed, so
	// the guarantee cannot be lost by an early return added later.
	applySandboxCSP(c)
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	fname := fileParam(c)
	ctx := c.Request().Context()

	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	edition, err := model.ParseEditionKey(strings.TrimSpace(c.QueryParam("locale")))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	stream := streamParamWithProject(c, proj)

	item, err := s.ContentStore.GetItem(ctx, pid, stream, fname)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("item %q not found in project", fname)})
	}
	if !(&streamPassages{proj: proj}).writes(edition) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: passage.NoEdition(fname, edition, nil).Message})
	}

	preview := s.sourcePreview(ctx, pid, stream, item)
	if preview != "" && !edition.IsZero() {
		content, err := s.editionHTML(ctx, pid, stream, item.Name, edition)
		if err != nil {
			return serverErr(c, err)
		}
		preview = editor.PreviewInEdition(preview, content)
	}
	return c.HTML(http.StatusOK, preview)
}

// sourcePreview is an item's preview in the document's own edition, and empty
// when the item has nothing to show.
func (s *Server) sourcePreview(ctx context.Context, pid, stream string, item *store.Item) string {
	// Best: the reader's own rendering.
	if item.PreviewHTML != "" {
		return item.PreviewHTML
	}

	// Then one from the stored BlockIndex. StoreItem's empty default, "{}",
	// gives a page with no blocks, which would hide the block list.
	if item.BlockIndex != "" && item.BlockIndex != "{}" {
		if preview := editor.BuildPreviewFromBlockIndex(item.BlockIndex); strings.Contains(preview, "<kat-block") {
			return preview
		}
	}

	// Last, a list of the stored blocks.
	blocks, err := s.ContentStore.GetBlocks(ctx, store.BlockQuery{
		ProjectID: pid, Stream: stream, ItemName: item.Name, Order: store.BlockOrderDocument,
	})
	if err != nil || len(blocks) == 0 {
		return ""
	}
	return store.BlockListPreview(blocks)
}

// previewBatch is how many blocks a preview reads at a time for an edition.
const previewBatch = 200

// editionHTML is the content of one edition of an item as inline HTML, by the
// key the preview marks each block with. A block with no such edition is left
// out. The blocks are read in batches, and only their rendered text is kept.
func (s *Server) editionHTML(ctx context.Context, pid, stream, item string, k model.EditionKey) (map[string]string, error) {
	out := map[string]string{}
	err := store.EachBlockBatch(ctx, s.ContentStore, store.BlockQuery{ProjectID: pid, Stream: stream, ItemName: item}, previewBatch,
		func(blocks []*venue.StoredBlock) error {
			for _, sb := range blocks {
				if sb == nil || sb.Block == nil {
					continue
				}
				if e, ok := sb.Block.Edition(k); ok && len(e.Runs) > 0 {
					out[change.BlockKey(sb.Block)] = htmlformat.InlineHTML(e.Runs)
				}
			}
			return nil
		})
	return out, err
}

// renderedByFormat reports whether a stored preview is the format's own
// rendering of the document and not a listing of its blocks.
func renderedByFormat(preview string) bool {
	return preview != "" && !strings.Contains(preview, editor.GenericPreviewMark)
}

// HandleRenderBlockHTML returns the rendered HTML for a single block.
// If a locale query param is provided and a translation exists, the target text
// is returned; otherwise the source HTML (or plain source text) is returned.
// GET /editor/projects/:pid/blocks/:bid/html?locale=xx
//
// Served sandboxed for the same reason as the document preview, and with one
// more: the target text is whatever a translator submitted, so this response
// can carry markup that no document ever contained.
func (s *Server) HandleRenderBlockHTML(c *echo.Context) error {
	// Set before any branch, as in HandleRenderDocumentPreview.
	applySandboxCSP(c)
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}

	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	bid := c.Param("bid")
	targetLocale := c.QueryParam("locale")
	stream := streamParam(c)
	ctx := c.Request().Context()

	sb, err := s.ContentStore.GetBlock(ctx, pid, stream, bid)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("block %q not found", bid)})
	}

	// Return target translation if available.
	if targetLocale != "" {
		if text := sb.Block.TargetText(model.LocaleID(targetLocale)); text != "" {
			return c.HTML(http.StatusOK, text)
		}
	}

	// Try the block index for HTML-enriched source.
	item, err := s.ContentStore.GetItem(ctx, pid, stream, sb.ItemName)
	if err == nil && item.BlockIndex != "" {
		var blockIndex editor.BlockIndex
		if err := json.Unmarshal([]byte(item.BlockIndex), &blockIndex); err == nil {
			b := blockIndex.BlockByID(bid)
			if b != nil && b.SourceHTML != "" {
				return c.HTML(http.StatusOK, b.SourceHTML)
			}
		}
	}

	return c.HTML(http.StatusOK, sb.Block.SourceText())
}
