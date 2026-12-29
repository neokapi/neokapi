package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// Error codes the context object routes answer with. The client remote
// (host/venue/contextremote) maps them to the workspace errors of the same
// meaning, so both sides read them from the client package.
const (
	// contextObjectExistsCode answers a put of a name the project holds with
	// other bytes (workspace.ErrObjectExists), with status 409.
	contextObjectExistsCode = apiclient.ContextObjectExistsCode
	// contextObjectMissingCode answers a get of a name the project does not
	// hold (workspace.ErrNoObject), with status 404.
	contextObjectMissingCode = apiclient.ContextObjectMissingCode
	// contextObjectInvalidCode answers a name or a directory outside the
	// context layout, or a blob whose name is not the address of its bytes,
	// with status 400.
	contextObjectInvalidCode = apiclient.ContextObjectInvalidCode
	// contextObjectNoProjectCode answers a push to a project id the store
	// does not hold, with status 404.
	contextObjectNoProjectCode = apiclient.ContextObjectNoProjectCode
	// contextKeyMismatchCode answers a push whose segments name a project key
	// other than the one the project's context is bound to, or two keys,
	// with status 409.
	contextKeyMismatchCode     = apiclient.ContextKeyMismatchCode
	contextGovernanceMovedCode = apiclient.ContextGovernanceMovedCode
	// contextCheckoutKeyCode answers a push whose segments name a key derived
	// from one checkout (workspace.KeyForCheckout), with status 422.
	contextCheckoutKeyCode = apiclient.ContextCheckoutKeyCode
	// contextOutsideReachCode answers a push carrying a governing operation
	// at a point outside the pusher's coordinates, with status 403.
	contextOutsideReachCode = apiclient.ContextOutsideReachCode
	// contextInvalidSegmentCode answers a push with an object under log/
	// that is not a segment of operations of the project, with status 400.
	contextInvalidSegmentCode = apiclient.ContextInvalidSegmentCode
	// contextOperationConflictCode answers a push carrying an operation id
	// the project holds with other content, with status 409.
	contextOperationConflictCode = apiclient.ContextOperationConflictCode
	// contextPinnedNamespaceCode answers a push carrying a settings write to
	// pinned collections, with status 403.
	contextPinnedNamespaceCode = apiclient.ContextPinnedNamespaceCode
	// contextVerdictCode answers a push carrying a review gate verdict
	// (workspace.OpGateVerdict), which only the server records, with status
	// 403.
	contextVerdictCode = apiclient.ContextVerdictCode
	// contextReservedWriterCode answers a push carrying a segment named
	// under the server's writer name (platstore.ServerWriter), with status
	// 403.
	contextReservedWriterCode = apiclient.ContextReservedWriterCode
	// contextWriterAccountCode answers a push carrying a segment under a
	// writer id another account holds (writerHeld), with status 403.
	contextWriterAccountCode = apiclient.ContextWriterAccountCode
)

// reservedSegment reports an object no push may write: a segment named under
// the server's writer name, or an admitted marker (workspace.RemoteJudgedDir).
// The server's segments and its markers are written by server code alone.
func reservedSegment(name string) bool {
	return strings.HasPrefix(name, workspace.RemoteJudgedDir) ||
		strings.HasPrefix(name, workspace.RemoteLogDir) && workspace.SegmentWriter(name) == platstore.ServerWriter
}

// requestBodyLimit bounds every request body the server reads, in bytes
// (50 MB). A push of context objects travels as base64 in JSON, so the client
// remote splits a push into batches that stay under it.
const requestBodyLimit = 50_000_000

// contextObjectWritePermission is the permissions a decision can need
// (governingPermissions): a member holding them pushes anything the push's
// checks admit.
const contextObjectWritePermission = governingPermissions

// contextObjectPushPermission is what a push of context objects needs: any
// one of the permissions that write to the project. A member who can only
// view it pushes nothing. Each operation the push carries is then checked
// against the permission it needs (checkPushContent, checkReach), and a terms
// write that its pusher may not make stands as a suggestion in the review
// gate (termslog).
const contextObjectPushPermission = platauth.PermEditSource | platauth.PermTranslate | platauth.PermReview | governingPermissions

// requirePushPermission refuses a member who holds none of the permissions a
// push of context objects needs, with contextNoWriteCode, which tells a push
// of content and context together which part was refused.
func (s *Server) requirePushPermission(c *echo.Context) error {
	if perms := callerPermissions(c); perms&contextObjectPushPermission != 0 {
		return nil
	}
	if _, ok := principalOf(c); !ok {
		return s.requirePermission(c, contextObjectPushPermission)
	}
	s.emitAuthzDenied(c, contextObjectPushPermission, "insufficient_permissions")
	_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: "insufficient project permissions", Code: contextNoWriteCode})
	return errAccessDenied
}

// The bodies of GET and POST /:id/context/objects, the shapes the client
// sends and reads.
type (
	contextObjectList  = apiclient.ContextObjectList
	contextObjectBatch = apiclient.ContextObjectBatch
)

// registerContextObjectRoutes adds the routes a project's context objects are
// read and pushed through, under the project group /:ws.
func (s *Server) registerContextObjectRoutes(g *echo.Group) {
	g.GET("/:id/context/objects", s.HandleListContextObjects)
	g.GET("/:id/context/objects/*", s.HandleGetContextObject)
	g.POST("/:id/context/objects", s.HandlePutContextObjects)
	g.GET("/:id/context/objects/read", s.HandleReadContextObjects)
	g.GET("/:id/context/authors", s.HandleContextAuthors)
}

// contextObjects returns the store the routes read and write, and false when
// the content store holds no context objects.
func (s *Server) contextObjects() (platstore.ContextObjectStore, bool) {
	if s.ContentStore == nil {
		return nil, false
	}
	return platstore.ContextObjects(s.ContentStore)
}

// contextObjectsUnavailable answers a route whose content store holds no
// context objects.
func contextObjectsUnavailable(c *echo.Context) error {
	return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "context objects not configured"})
}

// HandleListContextObjects answers GET /:ws/:id/context/objects?dir=&since=, the
// names under one directory of the context layout (log/, blobs/,
// checkpoints/, judged/), sorted. judged/ holds the server's admitted
// markers, which a checkout reads to know which judged operations take
// effect (workspace.RemoteJudgedDir); no push writes there.
//
// A request that carries since, empty or not, is also answered with the
// position to ask from next time, and with only the names created since the
// position it carried (apiclient.ContextObjectList). A position the store
// cannot use is answered with every name, as a request without one is.
func (s *Server) HandleListContextObjects(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	dir := c.QueryParam("dir")
	switch dir {
	case workspace.RemoteLogDir, workspace.RemoteBlobDir, workspace.RemoteCheckpointsDir, workspace.RemoteJudgedDir:
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: "dir must be one of log/, blobs/, checkpoints/, judged/", Code: contextObjectInvalidCode,
		})
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
	}
	if changes, ok := cos.(platstore.ContextObjectChangesReader); ok && c.QueryParams().Has("since") {
		since, err := strconv.ParseInt(c.QueryParam("since"), 10, 64)
		if err != nil {
			since = 0
		}
		names, position, partial, err := changes.ListContextObjectsSince(c.Request().Context(), c.Param("id"), dir, since)
		if err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusOK, contextObjectList{
			Names: names, Position: strconv.FormatInt(position, 10), Changes: partial,
		})
	}
	names, err := cos.ListContextObjects(c.Request().Context(), c.Param("id"), dir)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, contextObjectList{Names: names})
}

// HandleGetContextObject answers GET /:ws/:id/context/objects/<name> with the
// object's bytes.
func (s *Server) HandleGetContextObject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	name := c.Param("*")
	if !workspace.ValidObjectName(name) && !workspace.ValidJudgementName(name) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: "not a name in the context layout", Details: name, Code: contextObjectInvalidCode,
		})
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
	}
	obj, err := cos.GetContextObject(c.Request().Context(), c.Param("id"), name)
	if errors.Is(err, platstore.ErrNoContextObject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{
			Error: "the project has no context object by that name", Details: name, Code: contextObjectMissingCode,
		})
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.Blob(http.StatusOK, echo.MIMEOctetStream, obj.Data)
}

// HandleContextAuthors answers GET /:ws/:id/context/authors?entries=: who sent
// each entry the query names (apiclient.ContextAuthorList). It reads the
// project's own log and no other, so an entry of another project has no author
// here.
func (s *Server) HandleContextAuthors(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	var asked []string
	if raw := c.QueryParam("entries"); raw != "" {
		asked = strings.Split(raw, ",")
	}
	if len(asked) > apiclient.ContextAuthorsMax {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("a request takes at most %d entries", apiclient.ContextAuthorsMax), Code: contextObjectInvalidCode,
		})
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
	}
	ctx, projectID := c.Request().Context(), c.Param("id")
	_, _, pushers, err := s.contextLogs.project(projectID).readPushers(ctx, cos, projectID)
	if err != nil {
		return serverErr(c, err)
	}
	out := apiclient.ContextAuthorList{Authors: map[string]string{}}
	names := map[string]string{}
	for _, entry := range asked {
		userID := pushers[entry].UserID
		name, known := names[userID]
		if !known {
			name = s.personName(ctx, userID)
			names[userID] = name
		}
		if name != "" {
			out.Authors[entry] = name
		}
	}
	return c.JSON(http.StatusOK, out)
}

// HandleReadContextObjects answers GET /:ws/:id/context/objects/read?names=:
// the objects the query names, joined by commas, streamed in name order as the frames
// apiclient.ContextObjectStreamType describes. A name the project does not
// hold has no frame. Every name is checked before the answer starts, so a
// refusal is still a status; a failure after it is an answer with no end
// frame.
func (s *Server) HandleReadContextObjects(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	var asked []string
	if raw := c.QueryParam("names"); raw != "" {
		asked = strings.Split(raw, ",")
	}
	if len(asked) > apiclient.ContextObjectReadMax {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("a read takes at most %d objects", apiclient.ContextObjectReadMax), Code: contextObjectInvalidCode,
		})
	}
	for _, name := range asked {
		if !workspace.ValidObjectName(name) && !workspace.ValidJudgementName(name) {
			return c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: "not a name in the context layout", Details: name, Code: contextObjectInvalidCode,
			})
		}
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
	}
	names := slices.Compact(slices.Sorted(slices.Values(asked)))
	ctx := c.Request().Context()
	projectID := c.Param("id")
	resp := c.Response()
	resp.Header().Set(echo.HeaderContentType, apiclient.ContextObjectStreamType)
	resp.WriteHeader(http.StatusOK)
	write := func(obj *platstore.ContextObject) error {
		return apiclient.WriteContextObjectFrame(resp, obj.Name, obj.Data)
	}
	var err error
	if streamer, ok := cos.(platstore.ContextObjectStreamer); ok {
		err = streamer.StreamContextObjects(ctx, projectID, names, write)
	} else {
		for _, name := range names {
			obj, gerr := cos.GetContextObject(ctx, projectID, name)
			if errors.Is(gerr, platstore.ErrNoContextObject) {
				continue
			}
			if gerr != nil {
				err = gerr
				break
			}
			if err = write(obj); err != nil {
				break
			}
		}
	}
	if err != nil {
		// The status is sent; the missing end frame tells the reader.
		slog.WarnContext(ctx, "context objects: read cut short", "project", projectID, "error", err)
		return nil
	}
	return apiclient.WriteContextObjectEnd(resp)
}

// HandlePutContextObjects answers POST /:ws/:id/context/objects. The batch is
// written in one transaction and every new object is stamped with the
// signed-in member. A name the project holds with other bytes refuses the
// whole batch with 409.
func (s *Server) HandlePutContextObjects(c *echo.Context) error {
	if err := s.requirePushPermission(c); err != nil {
		return err
	}
	var body contextObjectBatch
	if err := c.Bind(&body); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	batch, refused, err := contextBatchOf(c, body.Objects)
	if refused || err != nil {
		return err
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
	}
	ctx := c.Request().Context()
	projectID := c.Param("id")
	if _, err := s.ContentStore.GetProject(ctx, projectID); errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusNotFound, ErrorResponse{
			Error: "project not found", Details: projectID, Code: contextObjectNoProjectCode,
		})
	} else if err != nil {
		return serverErr(c, err)
	}
	// The project's context is bound to the push's key in admission's
	// transaction, so a refused push binds nothing.
	accepted, refused, err := s.acceptContextBatch(c, cos, batch, false)
	if refused || err != nil {
		return err
	}
	key := accepted.key
	if key == "" {
		raw, err := cos.ContextKey(ctx, projectID)
		if err != nil {
			return serverErr(c, err)
		}
		key = workspace.ProjectKey(raw)
	}
	p, err := s.admissionPrincipal(c, projectID)
	if err == nil {
		// A write of terms lands in every project they apply in.
		if p, err = s.withLogProjects(c, p); err != nil {
			return err
		}
	}
	var ops []workspace.Op
	if err == nil {
		ops, err = pushedOps(batch, key)
	}
	var judged contextop.Judged
	var answered []string
	if err == nil {
		judged, answered, err = s.admitPush(ctx, projectID, key, p, admission.Batch{
			Ops: ops, Objects: batch, Pushed: true, Bind: accepted.bindKey != "", People: s.people(), Others: s.otherReviewers(),
		})
	}
	if answer, ok := admissionRefusal(c, err); ok {
		return answer
	}
	if mismatch, ok := errors.AsType[*admission.KeyMismatchError](err); ok {
		return keyMismatch(c, mismatch.Bound, mismatch.Pushed)
	}
	if exists, ok := errors.AsType[*platstore.ContextObjectExistsError](err); ok {
		return c.JSON(http.StatusConflict, ErrorResponse{
			Error: "the project already has that context object with other bytes", Details: exists.Name, Code: contextObjectExistsCode,
		})
	}
	if held, ok := errors.AsType[*platstore.ContextWriterHeldError](err); ok {
		return writerHeld(c, held)
	}
	if err != nil {
		return serverErr(c, err)
	}
	// The terms operations the push carried reach the workspace's terms
	// through the review gate.
	if err := s.materializeProjectTerms(ctx, projectID); err != nil {
		return serverErr(c, err)
	}
	// So do its voice operations, to the workspace's voice profiles, and its
	// governance writes, to the project's governance document and settings.
	if proj, err := s.ContentStore.GetProject(ctx, projectID); err == nil && proj != nil {
		if err := s.materializeVoice(ctx, proj.WorkspaceID); err != nil {
			return serverErr(c, err)
		}
		if err := s.materializeGovernance(ctx, projectID, proj.WorkspaceID, requestActorOf(c).UserID, key, ops); err != nil {
			return serverErr(c, err)
		}
	}
	s.emitPushedContext(c, cos, projectID, judged, ops, accepted.bound)
	// What waits for the pusher's review travels in a change-set, which the
	// answer names.
	waiting, err := s.proposeWaiting(c, projectID, key, p.Pusher().UserID)
	if err != nil {
		return serverErr(c, err)
	}
	if len(answered) > 0 {
		s.settleOpenChangeSets(ctx, p.UserID, projectID)
	}
	left, inEffect, err := s.pushOutcome(ctx, admission.Project{ID: projectID, Key: key}, judged)
	if err != nil {
		return serverErr(c, err)
	}
	if waiting != nil && len(waiting.Waiting) == 0 {
		waiting = nil
	}
	outside := judged.Outside()
	if waiting != nil || len(left) > 0 || len(outside) > 0 || len(inEffect) > 0 {
		return c.JSON(http.StatusOK, ContextObjectsPushResponse{Terms: waiting, LeftToReview: left, OutsideRegion: outside, InEffect: inEffect})
	}
	return c.NoContent(http.StatusNoContent)
}

// pushOutcome is termspush.LeftToReview and termspush.InEffect in a transaction
// of its own.
func (s *Server) pushOutcome(ctx context.Context, project admission.Project, judged contextop.Judged) (left, inEffect []string, err error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return nil, nil, errNoContextTx
	}
	err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		if left, err = termspush.LeftToReview(ctx, tx, project, judged); err != nil {
			return err
		}
		inEffect, err = termspush.InEffect(ctx, tx, project, judged)
		return err
	})
	return left, inEffect, err
}

// ContextObjectsPushResponse answers a push of context objects that left
// something to a reviewer, or changed a governed rule without one.
type ContextObjectsPushResponse struct {
	// Terms names the change-set that holds the pusher's operations that wait
	// for review, and the governed terms they change. It is null when none
	// waits.
	Terms *venue.PushTermsOutcome `json:"terms"`
	// LeftToReview names the rules the push answered whose answer stands as a
	// suggestion, because a change somebody else sent to them waits for
	// review.
	LeftToReview []string `json:"left_to_review,omitempty"`
	// OutsideRegion names the terms the push sent for a point outside the
	// region the pusher manages terms in. Each change that holds one stands as
	// a suggestion, whole.
	OutsideRegion []string `json:"outside_region,omitempty"`
	// InEffect names the terms and rules the push changed that would wait for a
	// reviewer, and took effect because the pusher owns the workspace and
	// nobody else could approve them.
	InEffect []string `json:"in_effect,omitempty"`
}

// acceptedContext is what a push accepted by acceptContextBatch carries: how
// many operations the project did not hold, and whether the push bound the
// project's context to its key. When the caller defers the binding to its own
// transaction, bindKey names the key to bind and bound is what the binding
// will report.
type acceptedContext struct {
	fresh   int
	bound   bool
	bindKey workspace.ProjectKey
	// key is the project key the push's segments carry, empty for a push
	// with none.
	key workspace.ProjectKey
}

// acceptContextBatch reads the segments of a push before any of it is
// written, and binds the project's context to the project key they name on
// the push that first names one. It refuses the whole push, writing nothing
// and binding nothing, when:
//
//   - an object under log/ is not a segment of operations of one project
//     (400 invalid_segment);
//   - the segments name two keys, or a key other than the bound one (409
//     project_key_mismatch), or a key derived from one checkout (422
//     checkout_key);
//   - an operation carries the id of one the project holds with other
//     content (409 operation_conflict);
//   - a governing operation lies outside the pusher's reach (403
//     outside_reach, see checkReach).
//
// refused reports that the answer has been written. bind binds an unbound
// project here; a caller that stores the batch in a transaction of its own
// passes false and binds accepted.bindKey there.
func (s *Server) acceptContextBatch(c *echo.Context, cos platstore.ContextObjectStore, batch []platstore.ContextObject, bind bool) (accepted acceptedContext, refused bool, err error) {
	ctx := c.Request().Context()
	projectID := c.Param("id")
	member := s.ledgerMemberOf(c)
	if err := checkPushObjects(member, batch); err != nil {
		return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
	}
	held, err := cos.ContextObjectVersions(ctx, projectID, workspace.RemoteLogDir)
	if err != nil {
		return accepted, true, serverErr(c, err)
	}
	// A segment the project holds already is not read again: the same bytes
	// change nothing, and other bytes are refused as the store refuses them.
	var segments []platstore.ContextObject
	for _, obj := range batch {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			continue
		}
		version, ok := held[obj.Name]
		if !ok {
			segments = append(segments, obj)
			continue
		}
		if version.SHA256 != contextObjectDigest(obj.Data) {
			return accepted, true, c.JSON(http.StatusConflict, ErrorResponse{
				Error: "the project already has that context object with other bytes", Details: obj.Name, Code: contextObjectExistsCode,
			})
		}
	}
	if writers, ok := platstore.ContextWriters(s.ContentStore); ok {
		names := make([]string, len(segments))
		for i, obj := range segments {
			names[i] = obj.Name
		}
		err := writers.CheckContextWriters(c.Request().Context(), c.Param("id"), requestActorOf(c).pusher(), names)
		if held, ok := errors.AsType[*platstore.ContextWriterHeldError](err); ok {
			return accepted, true, writerHeld(c, held)
		}
		if err != nil {
			return accepted, true, serverErr(c, err)
		}
	}
	var keys []workspace.ProjectKey
	for _, obj := range segments {
		named := segmentKeys(obj.Data)
		if len(named) == 0 {
			return accepted, true, c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: "the segment contains no operations of a project", Details: obj.Name, Code: contextInvalidSegmentCode,
			})
		}
		for _, key := range named {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return accepted, false, nil
	}
	if len(keys) > 1 {
		return accepted, true, c.JSON(http.StatusConflict, ErrorResponse{
			Error: fmt.Sprintf("the push contains the context of two projects, project key %s and project key %s", keys[0], keys[1]),
			Code:  contextKeyMismatchCode,
		})
	}
	key := keys[0]
	if workspace.IsCheckoutKey(key) {
		return accepted, true, c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Error:   checkoutKeyRefusal(key),
			Message: checkoutKeyRemedy,
			Details: string(key),
			Code:    contextCheckoutKeyCode,
		})
	}
	bound, err := cos.ContextKey(ctx, projectID)
	if errors.Is(err, platstore.ErrNoContextProject) {
		return accepted, true, c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found", Details: projectID, Code: contextObjectNoProjectCode})
	}
	if err != nil {
		return accepted, true, serverErr(c, err)
	}
	if bound != "" && bound != string(key) {
		return accepted, true, keyMismatch(c, workspace.ProjectKey(bound), key)
	}

	var pushed []workspace.Op
	for _, obj := range segments {
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil {
			return accepted, true, c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: fmt.Sprintf("the segment does not read as operations of project key %s: %v", key, err), Details: obj.Name, Code: contextInvalidSegmentCode,
			})
		}
		pushed = append(pushed, ops...)
	}

	var log []workspace.Op
	if bound != "" {
		if _, log, err = s.contextLogs.project(projectID).read(ctx, cos, projectID); err != nil {
			return accepted, true, serverErr(c, err)
		}
	}
	byID := make(map[string]workspace.Op, len(log)+len(pushed))
	for _, op := range log {
		byID[op.ID] = op
	}
	fresh := 0
	for _, op := range pushed {
		if have, ok := byID[op.ID]; ok {
			if !sameOperation(have, op) {
				return accepted, true, c.JSON(http.StatusConflict, ErrorResponse{
					Error:   fmt.Sprintf("operation %s already exists with other content", workspace.ShortOpID(op.ID)),
					Details: op.ID, Code: contextOperationConflictCode,
				})
			}
			continue
		}
		byID[op.ID] = op
		fresh++
	}

	// A gate verdict is the server's own record of what its review gate
	// refused. A pushed one could demote another member's edits on every
	// checkout that pulls it, so no push carries one, not even one repeating
	// a verdict the project holds.
	for _, op := range pushed {
		if op.Kind == workspace.OpGateVerdict {
			return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{
				Error:   fmt.Sprintf("operation %s is a review gate verdict, which only the server records", workspace.ShortOpID(op.ID)),
				Details: op.ID, Code: contextVerdictCode,
			})
		}
	}
	// What each operation does is decided by admission (admission.Admit),
	// when the push is stored: a governed write its pusher may not make
	// stands as a suggestion there.

	if bound == "" && !bind {
		accepted.bindKey, accepted.bound = key, true
	} else if bound == "" {
		now, err := cos.BindContextKey(ctx, projectID, string(key))
		if errors.Is(err, platstore.ErrNoContextProject) {
			return accepted, true, c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found", Details: projectID, Code: contextObjectNoProjectCode})
		}
		if err != nil {
			return accepted, true, serverErr(c, err)
		}
		if now != string(key) {
			return accepted, true, keyMismatch(c, workspace.ProjectKey(now), key)
		}
		accepted.bound = true
	}
	accepted.fresh, accepted.key = fresh, key
	return accepted, false, nil
}

// writerHeld answers a push carrying a segment under a writer id another
// account holds. The store decides it on the transaction that stores the
// segments (platstore.ContextWriterStore); the check before admission only
// answers early.
func writerHeld(c *echo.Context, held *platstore.ContextWriterHeldError) error {
	return c.JSON(http.StatusForbidden, ErrorResponse{
		Error: held.Explain(),
		Code:  contextWriterAccountCode,
	})
}

// sameOperation reports whether two readings of one operation id say the
// same thing.
func sameOperation(a, b workspace.Op) bool {
	if a.ID != b.ID || a.Kind != b.Kind || a.Project != b.Project || a.Address != b.Address ||
		a.Subject != b.Subject || !a.At.Equal(b.At) {
		return false
	}
	return compactJSON(a.Payload) == compactJSON(b.Payload)
}

// compactJSON renders a payload without insignificant whitespace, and as it
// stands when it is not JSON.
func compactJSON(raw []byte) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

// keyMismatch answers a push naming a key other than the bound one.
func keyMismatch(c *echo.Context, bound, pushed workspace.ProjectKey) error {
	return c.JSON(http.StatusConflict, ErrorResponse{
		Error:   keyMismatchRefusal(bound, pushed),
		Details: string(pushed),
		Code:    contextKeyMismatchCode,
	})
}

// keyMismatchRefusal says why a push naming another project key is refused.
func keyMismatchRefusal(bound, pushed workspace.ProjectKey) string {
	return fmt.Sprintf("this project's context belongs to project key %s, and the push has project key %s", bound, pushed)
}

// checkoutKeyRefusal says why a push naming a checkout's key is refused.
func checkoutKeyRefusal(key workspace.ProjectKey) string {
	return fmt.Sprintf("the push has project key %s, which belongs to one checkout because kapi.yaml states neither id: nor name:", key)
}

// checkoutKeyRemedy is what the person pushing a checkout's key does next.
const checkoutKeyRemedy = "Name the project in kapi.yaml, then push again."

// contextObjectDigest is the hex SHA256 digest the store keeps for an
// object's bytes.
func contextObjectDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
