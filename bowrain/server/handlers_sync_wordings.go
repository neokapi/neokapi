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
func (s *Server) HandleSyncWordings(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	reader, ok := store.Capability[store.WordingReader](s.ContentStore)
	if !ok {
		return apiErr(c, http.StatusNotImplemented, "this server does not say which wordings it has had")
	}
	var req struct {
		Language string               `json:"language"`
		Wordings []venue.AskedWording `json:"wordings"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, "invalid request body")
	}
	if req.Language == "" {
		return apiErr(c, http.StatusBadRequest, "language is required")
	}
	if len(req.Wordings) > venue.MaxAskedWordings {
		return apiErr(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("a request asks about at most %d wordings", venue.MaxAskedWordings))
	}
	for _, w := range req.Wordings {
		if _, ok := wordingPrefix(w.Hash); !ok {
			return apiErr(c, http.StatusBadRequest, "a wording is named by its hash")
		}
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
