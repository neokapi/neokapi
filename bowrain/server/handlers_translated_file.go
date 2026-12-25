package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// The server keeps no file a person uploads, only its texts. To get a document
// back in another language, the person gives the file again: the translations are
// written into it by the rules of a delivery to a repository, and the result is
// the answer. Neither file is stored, and nothing in them reaches a log.

// The headers of a translated file. They say how many texts the file has to
// translate, and how many of them are translated in it.
const (
	headerFileTexts      = "X-Bowrain-Texts"
	headerFileTranslated = "X-Bowrain-Translated"
)

// fileTranslation says what a file of a document would get in one language.
type fileTranslation struct {
	// Texts is how many texts the document has to translate, and Translated how
	// many of them have a translation that may leave the project.
	Texts      int `json:"texts"`
	Translated int `json:"translated"`
	// Waiting is how many of the others have a translation that waits for a
	// reviewer. It is zero in a project that ships without review.
	Waiting int `json:"waiting"`
	// Writable is false for a format whose files are only read.
	Writable bool `json:"writable"`
	// FileName is the name to save the translated file under.
	FileName string `json:"file_name"`
}

// itemInLanguage is one document of a project in one language, with the
// translations a delivery would write.
type itemInLanguage struct {
	doc    platconn.DocumentTranslation
	counts fileTranslation
	// translatable are the keys of the texts to translate.
	translatable map[string]bool
}

func (s *Server) itemInLanguage(ctx context.Context, proj *platstore.Project, stream string, item *platstore.Item, locale model.LocaleID) (itemInLanguage, error) {
	texts, err := s.readItemTexts(ctx, proj, stream, item)
	if err != nil {
		return itemInLanguage{}, err
	}
	turnedDown, err := readRejections(ctx, s.ContentStore, proj.ID, stream, []model.LocaleID{locale})
	if err != nil {
		return itemInLanguage{}, err
	}
	governed, held := workflowReviewEnabled(proj), turnedDown
	if governed {
		held = rejections{} // approved is all a delivery asks for
	}
	out := itemInLanguage{translatable: map[string]bool{}}
	out.counts.Writable = connector.WritesIntoFile(s.FormatRegistry, registry.FormatID(item.Format))
	out.doc, _ = texts.into(locale, governed, held)
	out.counts.FileName = translatedFileName(out.doc)
	for i, sb := range texts.blocks {
		if !sb.Block.AsksForTranslation() {
			continue
		}
		out.translatable[out.doc.Texts[i].Key] = true
		out.counts.Texts++
		switch {
		case len(out.doc.Texts[i].Translation) > 0:
			out.counts.Translated++
		case governed && targetPendingReview(sb.Block, locale, nil) && !turnedDown.reject(item.Name, sb, locale):
			out.counts.Waiting++
		}
	}

	// The order matters only to a document that says the same twice.
	seen := map[string]bool{}
	again := slices.ContainsFunc(out.doc.Texts, func(t platconn.TranslatedText) bool {
		was := seen[t.ContentHash]
		seen[t.ContentHash] = true
		return was
	})
	out.doc.Ordered = true
	if again {
		unplaced, err := s.unplacedItems(ctx, proj.ID, stream)
		if err != nil {
			return itemInLanguage{}, err
		}
		out.doc.Ordered = !unplaced[item.Name]
	}
	return out, nil
}

// requestedTranslation reads the document and the language a request names. It
// has answered the request when ok is false.
func (s *Server) requestedTranslation(c *echo.Context) (in itemInLanguage, ok bool, err error) {
	locale := c.QueryParam("locale")
	if err := s.requireLanguagePermission(c, platauth.PermViewContent, locale); err != nil {
		return in, false, err
	}
	if s.ContentStore == nil {
		return in, false, c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	name := fileParam(c)
	if name == "" {
		return in, false, c.JSON(http.StatusBadRequest, ErrorResponse{Error: "item is required"})
	}
	ctx, stream := c.Request().Context(), streamParam(c)
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil {
		return in, false, notFoundOr(c, err, "project")
	}
	if !slices.Contains(proj.TargetLanguages, model.LocaleID(locale)) {
		return in, false, c.JSON(http.StatusBadRequest, ErrorResponse{Error: "locale is not a language the project translates into"})
	}
	item, err := s.ContentStore.GetItem(ctx, proj.ID, stream, name)
	if err != nil {
		return in, false, notFoundOr(c, err, "item")
	}
	if in, err = s.itemInLanguage(ctx, proj, stream, item, model.LocaleID(locale)); err != nil {
		return in, false, serverErr(c, err)
	}
	return in, true, nil
}

// HandleGetFileTranslation says what a file of the document would get in a
// language, before anybody looks for the file.
//
// GET /:ws/:id/items/:ref/translated?item=guide.docx&locale=nb
func (s *Server) HandleGetFileTranslation(c *echo.Context) error {
	in, ok, err := s.requestedTranslation(c)
	if !ok {
		return err
	}
	return c.JSON(http.StatusOK, in.counts)
}

// HandleTranslateFile answers the file in the request with the document's
// translation written into it. The file is the document as it was uploaded,
// the one part named "files" of a multipart form.
//
// A file that doesn't have the document's texts, or has others, is refused with
// the counts, so that a person can decide: partial=true writes the texts that
// are the same and leaves the others in their own language.
//
// POST /:ws/:id/items/:ref/translated?item=guide.docx&locale=nb
func (s *Server) HandleTranslateFile(c *echo.Context) error {
	in, ok, err := s.requestedTranslation(c)
	if !ok {
		return err
	}
	nothing := func() error {
		return apiErr(c, http.StatusConflict, "nothing_translated", map[string]any{
			"texts": in.counts.Texts, "waiting": in.counts.Waiting,
		})
	}
	if !in.counts.Writable {
		return apiErr(c, http.StatusUnprocessableEntity, "file_only_read")
	}
	if in.counts.Translated == 0 {
		return nothing()
	}

	form, err := c.MultipartForm()
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "multipart form required"})
	}
	if len(form.File["files"]) > 1 {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "one file is required"})
	}
	files, answered, err := readMultipartUploads(c, form)
	if answered {
		return err
	}
	var original []byte
	for _, data := range files {
		original = data
	}

	ctx := c.Request().Context()
	file, err := connector.TranslateFile(ctx, s.FormatRegistry, in.doc, original)
	if bad, refused := errors.AsType[*connector.FileError](err); refused {
		// The reason may quote the file, so it goes nowhere.
		slog.InfoContext(ctx, "a file took no translation", "format", bad.Format, "read", bad.Read, "bytes", len(original))
		code := "file_unreadable"
		if bad.Read {
			code = "file_unwritable"
		}
		return apiErr(c, http.StatusUnprocessableEntity, code)
	}
	if err != nil {
		return serverErr(c, fmt.Errorf("translate a file of %s: %w", in.doc.Source, err))
	}

	missing := 0
	for _, key := range file.Missing {
		if in.translatable[key] {
			missing++
		}
	}
	whole := file.Texts == file.Known && missing == 0
	if file.Known == 0 || !whole && c.QueryParam("partial") != "true" {
		return apiErr(c, http.StatusConflict, "file_differs", map[string]any{
			"matched": file.Known, "in_file": file.Texts, "in_document": in.counts.Texts,
		})
	}
	if file.LeftOut == platconn.LeftOutOtherLanguage {
		return apiErr(c, http.StatusUnprocessableEntity, "file_in_other_language")
	}
	if file.Content == nil {
		return nothing()
	}

	h := c.Response().Header()
	h.Set(headerFileTexts, strconv.Itoa(file.Texts))
	h.Set(headerFileTranslated, strconv.Itoa(file.Translated))
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": in.counts.FileName}))
	h.Set("Cache-Control", "no-store")
	return c.Blob(http.StatusOK, "application/octet-stream", file.Content)
}

// translatedFileName names the file for a download, where the folders a
// delivery tells languages apart by are lost: guide.docx is guide.nb.docx.
func translatedFileName(doc platconn.DocumentTranslation) string {
	return targetPathFor(path.Base(doc.Source), string(doc.SourceLocale), string(doc.Locale))
}
