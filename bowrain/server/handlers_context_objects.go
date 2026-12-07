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
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termslog"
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
	contextKeyMismatchCode = apiclient.ContextKeyMismatchCode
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
	contextPinnedNamespaceCode = "context_pinned_namespace"
	// contextVerdictCode answers a push carrying a review gate verdict
	// (workspace.OpGateVerdict), which only the server records, with status
	// 403.
	contextVerdictCode = "context_verdict"
	// contextReservedWriterCode answers a push carrying a segment named
	// under the server's writer name (platstore.ServerWriter), with status
	// 403.
	contextReservedWriterCode = "context_reserved_writer"
)

// reservedSegment reports a segment named under the server's writer name,
// which no push may write: the server's segments are written by server code
// alone.
func reservedSegment(name string) bool {
	return strings.HasPrefix(name, workspace.RemoteLogDir) && workspace.SegmentWriter(name) == platstore.ServerWriter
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
// push of context objects needs.
func (s *Server) requirePushPermission(c *echo.Context) error {
	if perms, _ := c.Get("project_permissions").(platauth.Permission); perms&contextObjectPushPermission != 0 {
		return nil
	}
	return s.requirePermission(c, contextObjectPushPermission)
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

// HandleListContextObjects answers GET /:ws/:id/context/objects?dir=, the
// names under one directory of the context layout (log/, blobs/,
// checkpoints/), sorted.
func (s *Server) HandleListContextObjects(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	dir := c.QueryParam("dir")
	switch dir {
	case workspace.RemoteLogDir, workspace.RemoteBlobDir, workspace.RemoteCheckpointsDir:
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: "dir must be one of log/, blobs/, checkpoints/", Code: contextObjectInvalidCode,
		})
	}
	cos, ok := s.contextObjects()
	if !ok {
		return contextObjectsUnavailable(c)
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
	if !workspace.ValidObjectName(name) {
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
			Error: "the project holds no context object by that name", Details: name, Code: contextObjectMissingCode,
		})
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.Blob(http.StatusOK, echo.MIMEOctetStream, obj.Data)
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
	accepted, refused, err := s.acceptContextBatch(c, cos, batch, true)
	if refused || err != nil {
		return err
	}
	err = s.putContextObjectsJudged(ctx, cos, projectID, requestActorOf(c).pusher(), batch, accepted.fresh, accepted.denied)
	if exists, ok := errors.AsType[*platstore.ContextObjectExistsError](err); ok {
		return c.JSON(http.StatusConflict, ErrorResponse{
			Error: "the project already holds that context object with other bytes", Details: exists.Name, Code: contextObjectExistsCode,
		})
	}
	if err != nil {
		return serverErr(c, err)
	}
	// The terms operations the push carried reach the workspace's terms
	// through the review gate.
	if err := s.materializeProjectTerms(ctx, projectID); err != nil {
		return serverErr(c, err)
	}
	// So do its voice operations, to the workspace's voice profiles.
	if proj, err := s.ContentStore.GetProject(ctx, projectID); err == nil && proj != nil {
		if err := s.materializeVoice(ctx, proj.WorkspaceID); err != nil {
			return serverErr(c, err)
		}
	}
	s.emitPushedContext(c, projectID, accepted)
	return c.NoContent(http.StatusNoContent)
}

// judgedObjectStore writes a batch of context objects and runs a further
// write on the same transaction.
type judgedObjectStore interface {
	PutContextObjectsThen(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject,
		then func(ctx context.Context, q storage.Runner) error) error
}

// putContextObjectsJudged stores a push's objects and, on the same
// transaction, the verdict naming each of its fresh operations the review
// gate refuses (termslog.RecordVerdicts), so no reader ever finds a refused
// edit without its verdict.
//
// denied names the operations the request's own permissions deny: their
// judgement demotes them, whatever the member's role allows.
func (s *Server) putContextObjectsJudged(ctx context.Context, cos platstore.ContextObjectStore, projectID string, pusher platstore.Pusher, batch []platstore.ContextObject, fresh []workspace.Op, denied map[string]bool) error {
	gate, err := s.termsGate(ctx, projectID)
	if err != nil {
		return err
	}
	js, ok := cos.(judgedObjectStore)
	if !ok {
		// A store with no transaction to judge on: the judgement is
		// recorded right after the push, and an operation whose judgement
		// is lost stands as a suggestion.
		var judgement []platstore.ContextObject
		if len(fresh) > 0 {
			if judgement, err = termslog.JudgeBatch(ctx, cos, gate, projectID, fresh[0].Project, pusher, fresh, denied); err != nil {
				return err
			}
		}
		if err := cos.PutContextObjects(ctx, projectID, pusher, batch); err != nil {
			return err
		}
		if len(judgement) == 0 {
			return nil
		}
		return cos.PutContextObjects(ctx, projectID, platstore.ServerPusher(), judgement)
	}
	ids := make([]string, 0, len(fresh))
	for _, op := range fresh {
		ids = append(ids, op.ID)
	}
	return js.PutContextObjectsThen(ctx, projectID, pusher, batch, func(ctx context.Context, q storage.Runner) error {
		_, err := termslog.RecordVerdicts(ctx, q, gate, projectID, ids)
		return err
	})
}

// acceptedContext is what a push accepted by acceptContextBatch carries: the
// operations the project did not hold, every operation by id, and whether
// the push bound the project's context to its key. When the caller defers the
// binding to its own transaction, bindKey names the key to bind and bound is
// what the binding will report.
type acceptedContext struct {
	fresh   []workspace.Op
	byID    map[string]workspace.Op
	bound   bool
	bindKey workspace.ProjectKey
	// denied names the operations the request's own permissions deny, which
	// were accepted only to stand as suggestions.
	denied map[string]bool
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
	member := ledgerMemberOf(c)
	if err := checkPushObjects(member, batch); err != nil {
		return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
	}
	held, err := cos.DigestContextObjects(ctx, projectID, workspace.RemoteLogDir)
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
		digest, ok := held[obj.Name]
		if !ok {
			segments = append(segments, obj)
			continue
		}
		if digest != contextObjectDigest(obj.Data) {
			return accepted, true, c.JSON(http.StatusConflict, ErrorResponse{
				Error: "the project already holds that context object with other bytes", Details: obj.Name, Code: contextObjectExistsCode,
			})
		}
	}
	var keys []workspace.ProjectKey
	for _, obj := range segments {
		named := segmentKeys(obj.Data)
		if len(named) == 0 {
			return accepted, true, c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: "the segment holds no operations of a project", Details: obj.Name, Code: contextInvalidSegmentCode,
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
			Error: fmt.Sprintf("the push carries the context of two projects, project key %s and project key %s", keys[0], keys[1]),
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
	var fresh []workspace.Op
	for _, op := range pushed {
		if have, ok := byID[op.ID]; ok {
			if !sameOperation(have, op) {
				return accepted, true, c.JSON(http.StatusConflict, ErrorResponse{
					Error:   fmt.Sprintf("operation %s is held with other content", workspace.ShortOpID(op.ID)),
					Details: op.ID, Code: contextOperationConflictCode,
				})
			}
			continue
		}
		byID[op.ID] = op
		fresh = append(fresh, op)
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
	if member.Tool != "" {
		if ids := verdictOps(fresh); len(ids) > 0 {
			return accepted, true, c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
				Error: fmt.Sprintf("tool %s cannot push review verdicts: operations %s keep, attest or drop context, and only a person records those",
					member.Tool, strings.Join(ids, ", ")),
				Message: "Push these operations with your own sign-in first, then run the tool again.",
				Details: strings.Join(ids, ","),
				Code:    toolPushVerdictCode,
			})
		}
	}
	// Pinned collections are written through their own routes, which record
	// the signed-in member as each write's author; a pushed write to them
	// could claim any author, so the namespace refuses pushes.
	if id, err := pushedPinnedWrite(ctx, fresh, batchBlobs{batch: batch, cos: cos, project: projectID}); err != nil {
		return accepted, true, c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: contextInvalidSegmentCode})
	} else if id != "" {
		return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{
			Error:   fmt.Sprintf("operation %s writes pinned collections, which change only through the pinned-collection routes", workspace.ShortOpID(id)),
			Details: id, Code: contextPinnedNamespaceCode,
		})
	}
	gate, err := s.termsGate(ctx, projectID)
	if err != nil {
		return accepted, true, serverErr(c, err)
	}
	// An operation the request may not make is accepted when the review
	// gate refuses it too: it is stored, and the verdict recorded with it
	// demotes it to a suggestion. One the gate would let take effect is
	// refused here, so a token narrower than its member's role stays narrow.
	// A gate that cannot decide leaves the refusal standing. Every store asks
	// the same question, and each operation accepted this way is named in
	// accepted.denied, so its judgement demotes it whatever its member's role
	// allows (termslog.JudgeBatch).
	denied := map[string]bool{}
	demotes := func(op workspace.Op, err error) bool {
		if !deniedByPermission(err) {
			return false
		}
		refused, gerr := gate.Refuses(ctx, projectID, member.pusher(), op, byID)
		if gerr != nil || !refused {
			return false
		}
		denied[op.ID] = true
		return true
	}
	if err := checkPushContent(member, fresh, byID, demotes); err != nil {
		return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
	}
	// Permission.Has tests every bit, so the coordinate check is skipped
	// only for a member holding all three permissions over an unbounded
	// reach. The permission check runs for every operation.
	skipPoints := member.Permissions.Has(governingPermissions) && member.Reach.Unconstrained()
	for _, op := range fresh {
		err := checkPermission(member, op, byID)
		if err != nil && demotes(op, err) {
			err = nil
		}
		if err == nil && !skipPoints {
			err = checkPoints(ctx, member, op, byID)
		}
		if err != nil {
			return accepted, true, c.JSON(http.StatusForbidden, ErrorResponse{
				Error: err.Error(), Details: op.ID, Code: contextOutsideReachCode,
			})
		}
	}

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
	accepted.fresh, accepted.byID, accepted.denied = fresh, byID, denied
	return accepted, false, nil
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
	return fmt.Sprintf("this project's context belongs to project key %s, and the push carries project key %s", bound, pushed)
}

// checkoutKeyRefusal says why a push naming a checkout's key is refused.
func checkoutKeyRefusal(key workspace.ProjectKey) string {
	return fmt.Sprintf("the push carries project key %s, which belongs to one checkout because kapi.yaml states neither id: nor name:", key)
}

// checkoutKeyRemedy is what the person pushing a checkout's key does next.
const checkoutKeyRemedy = "Name the project in kapi.yaml, then push again."

// contextObjectDigest is the hex SHA256 digest the store keeps for an
// object's bytes.
func contextObjectDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
