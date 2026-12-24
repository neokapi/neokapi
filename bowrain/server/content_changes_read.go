package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
)

// maxChangeReadBytes bounds the body of a read, describe or history request.
const maxChangeReadBytes = 1 << 20

// The bounds of a protocol read. A read names one item, and a page holds at
// most maxProtocolReadLimit of its blocks, so no read holds a project whole or
// answers with more than one page of an item.
const (
	defaultProtocolReadLimit = change.DefaultReadLimit
	maxProtocolReadLimit     = change.MaxReadLimit
)

// changeReadRefusal is how a read, describe or history request the change
// service refused is answered: the message and code every error body carries,
// and the refusal whole (kapi.change/v1's error), with the field at fault and
// any candidates.
type changeReadRefusal struct {
	Error   string        `json:"error"`
	Code    string        `json:"code"`
	Refusal *change.Error `json:"refusal"`
}

// refuseRead answers a refusal with the status its code maps to.
func refuseRead(c *echo.Context, ce *change.Error) error {
	return c.JSON(ce.Code.HTTPStatus(), changeReadRefusal{Error: ce.Message, Code: string(ce.Code), Refusal: ce})
}

// readProject resolves the project a protocol read addresses, after the
// caller's permission to view its content is checked. It answers the request
// itself when it cannot, and then returns nil.
func (s *Server) readProject(c *echo.Context) (*store.Project, error) {
	if s.ContentStore == nil {
		return nil, refuseRead(c, &change.Error{Code: change.CodeUnreachable, Message: "the content store is not configured"})
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return nil, err
	}
	proj, err := s.ContentStore.GetProject(c.Request().Context(), projectParam(c))
	if err != nil || proj == nil {
		return nil, refuseRead(c, &change.Error{Code: change.CodeNotFound, Message: "project not found"})
	}
	return proj, nil
}

// readService is the change service over the stream a protocol read addresses
// (readProject). It answers the request itself when it cannot resolve one, and
// then returns nil.
func (s *Server) readService(c *echo.Context) (*change.Service, error) {
	proj, err := s.readProject(c)
	if proj == nil {
		return nil, err
	}
	return s.streamReadService(proj, unescapeParam(c.Param("stream"))), nil
}

// streamReadService is the change service over one stream of proj, for reads:
// it holds no policy, commit check or recorder, which only a change set needs.
func (s *Server) streamReadService(proj *store.Project, stream string) *change.Service {
	home := &changes.Home{
		Store:        s.ContentStore,
		ProjectID:    proj.ID,
		Stream:       stream,
		SourceLocale: proj.DefaultSourceLanguage,
		Locales:      proj.TargetLanguages,
		Registry:     s.FormatRegistry,
	}
	return changes.NewService(home, s.FormatRegistry)
}

// decodeReadBody decodes a read, describe or history request into v. It
// answers the request itself when the body is not one, and then returns false.
func decodeReadBody(c *echo.Context, v any) (bool, error) {
	err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxChangeReadBytes)).Decode(v)
	if err == nil {
		return true, nil
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return false, refuseRead(c, &change.Error{Code: change.CodeBudgetExceeded,
			Message: fmt.Sprintf("a request is at most %d bytes", maxChangeReadBytes)})
	}
	return false, refuseRead(c, &change.Error{Code: change.CodeInvalid, Message: "the request is not JSON: " + err.Error()})
}

// answerRead answers a read, describe or history: its result, or the refusal
// the change service gave.
func answerRead[T any](c *echo.Context, out *T, err error) error {
	if err != nil {
		if ce, ok := errors.AsType[*change.Error](err); ok {
			return refuseRead(c, ce)
		}
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// clampReadLimit is the page size a read asks for, within the route's bounds:
// defaultProtocolReadLimit for none, and at most maxProtocolReadLimit.
func clampReadLimit(limit int) int {
	switch {
	case limit <= 0:
		return defaultProtocolReadLimit
	case limit > maxProtocolReadLimit:
		return maxProtocolReadLimit
	}
	return limit
}

// HandleReadChanges reads a page of one item's blocks as the change protocol
// shows them (kapi.change/v1 read): each block's reference, the revision to
// send as if_match, its text in placeholder form, its codes, structures and
// translations, and the operations it accepts. The body is a read request
// ({doc, blocks, editions, cursor, limit}); doc names the item by its path and
// is required. A page holds limit blocks, 100 when none is given and at most
// 1000; next continues the read. A cursor from a page of an item that has
// changed since is refused stale (409). blocks names at most 1000 blocks.
//
// POST /:ws/projects/:id/streams/:stream/changes/read
func (s *Server) HandleReadChanges(c *echo.Context) error {
	svc, err := s.readService(c)
	if svc == nil {
		return err
	}
	var q change.ReadRequest
	if ok, err := decodeReadBody(c, &q); !ok {
		return err
	}
	if len(q.Blocks) > maxProtocolReadLimit {
		return refuseRead(c, &change.Error{Code: change.CodeInvalid, Field: "blocks",
			Message: fmt.Sprintf("a read names at most %d blocks; read the rest on another request", maxProtocolReadLimit)})
	}
	q.Limit = clampReadLimit(q.Limit)
	page, err := svc.Read(c.Request().Context(), q)
	return answerRead(c, page, err)
}

// HandleDescribeChanges says what the stream accepts for a format (kapi.change/v1
// describe): the operations every item of the format takes and what its writer
// can write. The body names a format, or an item by its path, whose format is
// described.
//
// POST /:ws/projects/:id/streams/:stream/changes/describe
func (s *Server) HandleDescribeChanges(c *echo.Context) error {
	svc, err := s.readService(c)
	if svc == nil {
		return err
	}
	var q change.DescribeRequest
	if ok, err := decodeReadBody(c, &q); !ok {
		return err
	}
	desc, err := svc.Describe(c.Request().Context(), q)
	return answerRead(c, desc, err)
}

// HandleChangeHistory lists the recorded changes to one translation of a block,
// most recent first (kapi.change/v1 history), beside the revision it holds
// now. The body names the edition by its reference ({ref: {doc, block,
// edition}}) and a limit, 50 when none is given and at most 500. The stream
// records the history of translations; the source's history lists nothing.
//
// POST /:ws/projects/:id/streams/:stream/changes/history
func (s *Server) HandleChangeHistory(c *echo.Context) error {
	svc, err := s.readService(c)
	if svc == nil {
		return err
	}
	var q change.HistoryRequest
	if ok, err := decodeReadBody(c, &q); !ok {
		return err
	}
	hist, err := svc.History(c.Request().Context(), q)
	return answerRead(c, hist, err)
}
