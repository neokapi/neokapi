package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/passage"
)

// maxPassageRequestBytes bounds the body of a request for a passage: an
// address with some words in it.
const maxPassageRequestBytes = 64 << 10

// HandleReadPassage answers with a place in its document (kapi.passage/v1):
// the block the address names, inside the component, the section or the
// stretch of the document a reader meets it in, or a page of the document
// around it. Each unit has its role, its runs in the document's own edition
// and in the one asked for, and the revision an operation sends back. The
// marks are the terms, findings, proposals, decisions, changes and notes
// recorded about those units.
//
// The body is a passage.Request. The address can hold words from the content,
// so it travels in the body and never in the URL, which is logged. Its
// document names the item by its path. A container reaches 80 blocks either
// side of the block, and a page of a document holds limit units, 100 when none
// is given and at most 500; before and after are the cursors to the rest.
//
// A document or a block that is not in the stream answers 404, as one the
// caller may not see does, and so does an edition in a language the project
// does not write, with the ones it does. A cursor whose block has gone is
// refused stale (409).
//
// POST /:ws/projects/:id/streams/:stream/passages/read
func (s *Server) HandleReadPassage(c *echo.Context) error {
	proj, err := s.readProject(c)
	if proj == nil {
		return err
	}
	var q passage.Request
	if ce := decodePassageRequest(c, &q); ce != nil {
		return refuseRead(c, ce)
	}
	ctx := c.Request().Context()
	userID, _ := c.Get("user_id").(string)
	by := &passageReaderOf{userID: userID, holds: callerHolds(c)}
	p, err := s.passageReader(ctx, proj, unescapeParam(c.Param("stream")), c.Param("ws"), by, q).Read(ctx, q)
	return answerRead(c, p, err)
}

// decodePassageRequest reads the body into q, and returns the refusal of a
// body that is no request. The refusal quotes nothing of the body, which can
// hold content.
func decodePassageRequest(c *echo.Context, q *passage.Request) *change.Error {
	err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxPassageRequestBytes)).Decode(q)
	if err == nil {
		return nil
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &change.Error{Code: change.CodeBudgetExceeded, Message: fmt.Sprintf("a request is at most %d bytes", maxPassageRequestBytes)}
	}
	if ce, ok := errors.AsType[*change.Error](err); ok {
		return ce
	}
	return &change.Error{Code: change.CodeInvalid, Message: "the request is not one for a passage: " + err.Error()}
}
