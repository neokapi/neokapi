package server

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// HandleSyncWordings says which wordings the server never had as a translation
// into one language. A pull asks about the translations in a file before it puts
// the server's over them.
//
// POST /sync/:ref/wordings {"language": "nb", "wordings": [{"item", "unit", "hash"}, ...]}
//
// The answer {"never": [2, 5]} has the positions of those wordings in the
// request. The hash is venue.WordingHash. The history of a project covers all of
// its streams, so the stream makes no difference.
//
// With "here": true, for the translations that somebody corrected in a file, the
// response covers what each text itself had, on the stream and those it took its
// content over from. It then has "here": true as well.
func (s *Server) HandleSyncWordings(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	reader, ok := store.Capability[store.WordingReader](s.ContentStore)
	if !ok {
		return apiErr(c, http.StatusNotImplemented, "this server cannot look up earlier wordings")
	}
	var req struct {
		Language string               `json:"language"`
		Here     bool                 `json:"here"`
		Wordings []venue.AskedWording `json:"wordings"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, "invalid request body")
	}
	if req.Language == "" {
		return apiErr(c, http.StatusBadRequest, "language is required")
	}
	if len(req.Wordings) > venue.MaxAskedWordings {
		return apiErr(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("a request takes at most %d wordings", venue.MaxAskedWordings))
	}
	for _, w := range req.Wordings {
		if _, ok := wordingPrefix(w.Hash); !ok {
			return apiErr(c, http.StatusBadRequest, "a wording is named by its hash")
		}
	}
	if req.Here {
		had, err := reader.HadWordings(c.Request().Context(), c.Param("id"), streamParam(c), req.Language, req.Wordings)
		if err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusOK, map[string]any{"never": newAt(had), "here": true})
	}
	never, err := s.projectWordings.neverHad(c.Request().Context(), reader, c.Param("id"), req.Language, req.Wordings)
	if errors.Is(err, errWordingsPending) {
		return apiErr(c, http.StatusServiceUnavailable, venue.CodeWordingsPending)
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"never": never})
}
