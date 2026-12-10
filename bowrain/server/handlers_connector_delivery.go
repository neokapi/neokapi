package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/forge"
)

// maxDeliveryBody bounds one delivery request: the files travel in it,
// base64 encoded.
const maxDeliveryBody = 64 << 20

// DeliveryRequest is the body of POST /:ws/connectors/:id/deliveries.
type DeliveryRequest struct {
	// Base is the commit of the connector's tracked branch the files were
	// made against.
	Base    string          `json:"base"`
	Message string          `json:"message"`
	Title   string          `json:"title"`
	Body    string          `json:"body"`
	Files   []DeliveredFile `json:"files"`
}

// DeliveredFile is one file of a delivery.
type DeliveredFile struct {
	Path string `json:"path"`
	// Content is the file's bytes, base64 encoded in JSON.
	Content []byte `json:"content"`
	Mode    string `json:"mode,omitempty"`
	Delete  bool   `json:"delete,omitempty"`
}

// HandleDeliverFiles delivers files a client produced through a forge
// connector: POST /:ws/connectors/:id/deliveries. The connector commits them
// on its delivery branch, based on the commit they were made against, and
// keeps one pull request from that branch open against the tracked branch.
// With `auth: app`, the commit and the pull request are the GitHub App's, so
// the repository's workflows run on it as they would for a person's.
func (s *Server) HandleDeliverFiles(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.Services == nil || s.Services.Connector == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	var req DeliveryRequest
	dec := json.NewDecoder(io.LimitReader(c.Request().Body, maxDeliveryBody+1))
	if err := dec.Decode(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, "the body is not a delivery: "+err.Error())
	}

	wsID, _ := c.Get("workspace_id").(string)
	conn, err := s.Services.Connector.Connector(wsID, connectorIDParam(c))
	if err != nil {
		return apiErr(c, http.StatusNotFound, "connector not found")
	}
	fc, ok := conn.(*connector.ForgeConnector)
	if !ok {
		return apiErr(c, http.StatusBadRequest, "only a forge connector delivers files")
	}

	files := make([]forge.FileChange, len(req.Files))
	for i, f := range req.Files {
		files[i] = forge.FileChange{Path: f.Path, Content: f.Content, Mode: f.Mode, Delete: f.Delete}
	}
	res, err := fc.DeliverFiles(c.Request().Context(), connector.FileDelivery{
		BaseSHA: req.Base, Files: files, Message: req.Message, Title: req.Title, Body: req.Body,
	})
	if errors.Is(err, connector.ErrDeliveryRefused) {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if err != nil {
		s.setConnectorLastError(c.Request().Context(), wsID, fc.ID(), err)
		return s.forgeUnreachable(c, "deliver files", err)
	}
	s.touchConnectorLastSync(c.Request().Context(), wsID, fc.ID())
	return c.JSON(http.StatusOK, res)
}
