package server

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
)

// blobUploadLimit bounds one picture, video or sound sent through the server,
// in bytes (1 GB).
const blobUploadLimit = 1_000_000_000

// blobUploadRoute is the route of HandleBlobUpload, as the router names it.
const blobUploadRoute = "/api/v1/:ws/:id/sync/:ref/blobs/:key"

// limitBodies refuses a request whose body is over requestBodyLimit. A blob has
// a limit of its own (blobUploadLimit), because HandleBlobUpload stores it as it
// arrives and never holds it in memory.
func limitBodies() echo.MiddlewareFunc {
	return middleware.BodyLimitWithConfig(middleware.BodyLimitConfig{
		LimitBytes: requestBodyLimit,
		Skipper: func(c *echo.Context) bool {
			return c.Request().Method == http.MethodPut && c.Path() == blobUploadRoute
		},
	})
}

// HandleBlobUpload stores the request's body under a key, on a server whose
// store signs no upload URLs. The upload-URL requests return this route there
// (grantBlobUpload).
//
// PUT /sync/:ref/blobs/:key
//
// It needs the permission that the upload-URL requests need. The body is stored
// only when its SHA-256 is the key, so no upload can change a stored blob.
func (s *Server) HandleBlobUpload(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageAssets); err != nil {
		return err
	}
	if s.BlobStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "blob store not configured")
	}
	store, ok := s.BlobStore.(blobverify.StreamUploader)
	if !ok {
		return apiErr(c, http.StatusNotFound, "this server's file storage takes uploads at the address that upload-url returns")
	}
	key := c.Param("key")
	if !isContentHash(key) {
		return apiErr(c, http.StatusBadRequest, "key is not a sha256 digest")
	}
	const tooLarge = "a picture, a video or a sound can have at most 1 GB"
	if c.Request().ContentLength > blobUploadLimit {
		return apiErr(c, http.StatusRequestEntityTooLarge, tooLarge)
	}

	body := http.MaxBytesReader(c.Response(), c.Request().Body, blobUploadLimit)
	err := store.UploadStream(c.Request().Context(), key, body)
	if _, over := errors.AsType[*http.MaxBytesError](err); over {
		return apiErr(c, http.StatusRequestEntityTooLarge, tooLarge)
	}
	if errors.Is(err, blobverify.ErrContentMismatch) {
		return apiErr(c, http.StatusBadRequest, "the content does not match the key")
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
