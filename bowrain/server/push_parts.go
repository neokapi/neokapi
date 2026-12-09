package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// acceptPushParts checks the terminology and context ledger parts of a push
// commit before the push is accepted, and fills in the fields of m the worker
// reads beside them. The worker applies both parts in the push's transaction,
// after the content. What this request can already refuse refuses the whole
// push here, with nothing stored and nothing queued: a missing permission, a
// governed edit on the direct path, a ledger operation outside the pusher's
// reach, terminology that moved under a proposal.
//
// refused reports that the answer has been written.
func (s *Server) acceptPushParts(c *echo.Context, m *pushCommitManifest) (refused bool, err error) {
	if refused, err := s.acceptPushTerms(c, m); refused || err != nil {
		return true, err
	}
	return s.acceptPushLedger(c, m)
}

// acceptPushTerms checks the terminology part.
func (s *Server) acceptPushTerms(c *echo.Context, m *pushCommitManifest) (bool, error) {
	if len(m.Terms) == 0 || string(m.Terms) == "null" {
		m.Terms = nil
		return false, nil
	}
	var edits apiclient.TermsEdits
	if err := json.Unmarshal(m.Terms, &edits); err != nil {
		return true, apiErr(c, http.StatusBadRequest, "invalid terms: "+err.Error())
	}
	if edits.Empty() {
		m.Terms = nil
		return false, nil
	}
	if m.WorkspaceSlug == "" {
		return true, apiErr(c, http.StatusBadRequest, "terminology edits need the project to be in a workspace")
	}
	projected, err := s.termsProjected(c.Request().Context(), m.WorkspaceSlug)
	if err != nil {
		return true, serverErr(c, err)
	}
	if projected {
		// Admission judges each edit in the worker, where it lands: an edit
		// its pusher may not make stands as a suggestion. Only a principal
		// who may write nothing is refused here.
		pr, err := s.requireContextWrite(c, "", platauth.PermManageTerms)
		if err != nil {
			return true, err
		}
		// A claim token writes only to the project it claims.
		if pr.Kind == principal.Claim {
			for _, at := range termsLanding(edits) {
				if at == "" || at != pr.ProjectID {
					s.emitAuthzDenied(c, platauth.PermManageTerms, "claim_landing")
					return true, deny(c, "a claim token writes terminology only to the project it claims")
				}
			}
		}
	} else if refused, err := s.requireTermsLanding(c, edits); refused || err != nil {
		return true, err
	}
	// The worker applies the terms on the push's transaction over the content
	// store's PostgreSQL pool. A server whose content store cannot do that
	// refuses here rather than accept a push the worker would then fail.
	if !appliesPushes(s.ContentStore) {
		return true, c.JSON(http.StatusServiceUnavailable, ErrorResponse{
			Error: "this server cannot apply terminology edits in a push's transaction",
		})
	}
	return s.acceptPushTermsEdits(c, m, &edits)
}

// termsProjected reports whether a workspace's terms rows are what its
// projects' logs fold to, so admission judges each write and a suggestion
// can wait in the logs.
func (s *Server) termsProjected(ctx context.Context, wsSlug string) (bool, error) {
	tb, rec, ok, err := s.workspaceTermsLog(ctx, wsSlug)
	if err != nil || !ok {
		return false, err
	}
	return rec.Projected(ctx, tb)
}

// requireTermsLanding checks a push's terminology edits where they land, for
// a workspace whose terms are written directly rather than folded from the
// logs: no suggestion can wait there, so every edit needs manage_terms where
// it lands.
func (s *Server) requireTermsLanding(c *echo.Context, edits apiclient.TermsEdits) (bool, error) {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return true, err
	}
	// Each edit is judged where it lands: a concept created for one project
	// by the principal's permission there, and every other edit by its
	// permission in the whole workspace.
	pr, _ := principalOf(c)
	for _, at := range termsLanding(edits) {
		if !pr.At(at).Has(platauth.PermManageTerms) {
			s.emitAuthzDenied(c, platauth.PermManageTerms, "landing_permission")
			if at == "" {
				return true, deny(c, "terminology edits that reach the whole workspace need manage_terms in the workspace")
			}
			return true, deny(c, "terminology edits need manage_terms in project "+at)
		}
	}
	return false, nil
}

// acceptPushTermsEdits checks what the terminology edits say: no governed
// edit on the direct path, and a proposal against terminology that has not
// moved.
func (s *Server) acceptPushTermsEdits(c *echo.Context, m *pushCommitManifest, edits *apiclient.TermsEdits) (bool, error) {
	if err := termspush.Validate(edits); err != nil {
		if errors.Is(err, termspush.ErrGoverned) {
			return true, conceptGovernedConflict(c, err.Error())
		}
		return true, apiErr(c, http.StatusBadRequest, "invalid terms: "+err.Error())
	}
	if edits.Proposed() > 0 && s.KnowledgeStore == nil {
		return true, c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	// The proposal is a diff against the terminology the project last
	// observed. Checked here so a waiting `kapi push` is told at once, and
	// again in the worker, where the write lands.
	if s.wsStores != nil {
		if tb, terr := s.wsStores.getTerms(c.Request().Context(), m.WorkspaceSlug); terr == nil && tb != nil {
			if err := termspush.AssertRef(c.Request().Context(), tb, edits); err != nil {
				if resp, ok := governanceConflict(c, err); ok {
					return true, resp
				}
				return true, serverErr(c, err)
			}
		}
	}
	m.TermsAuthor = authorIdentity(c)
	m.TermsOnBehalfOf = onBehalfOf(c)
	return false, nil
}

// acceptPushLedger checks the context ledger part: every name is in the
// context layout, every blob is named by the address of its bytes, and every
// operation passes the checks a push of context objects passes
// (acceptContextBatch). The binding of an unbound project is left to the
// worker's transaction.
func (s *Server) acceptPushLedger(c *echo.Context, m *pushCommitManifest) (bool, error) {
	if len(m.ContextObjects) == 0 {
		return false, nil
	}
	if err := s.requirePushPermission(c); err != nil {
		return true, err
	}
	batch, refused, err := contextBatchOf(c, m.ContextObjects)
	if refused || err != nil {
		return true, err
	}
	cos, ok := s.contextObjects()
	if !ok {
		return true, contextObjectsUnavailable(c)
	}
	accepted, refused, err := s.acceptContextBatch(c, cos, batch, false)
	if refused || err != nil {
		return true, err
	}
	// The worker stores the ledger through admission; what admission would
	// refuse is answered now.
	ctx := c.Request().Context()
	projectID := c.Param("id")
	key := accepted.key
	if key == "" {
		raw, err := cos.ContextKey(ctx, projectID)
		if err != nil {
			return true, serverErr(c, err)
		}
		key = workspace.ProjectKey(raw)
	}
	p, err := s.admissionPrincipal(c, projectID)
	var ops []workspace.Op
	if err == nil {
		ops, err = pushedOps(batch, key)
	}
	if err == nil {
		err = s.judgeContext(ctx, projectID, key, p, admission.Batch{Ops: ops, Objects: batch, Pushed: true, People: s.people()})
	}
	if answer, ok := admissionRefusal(c, err); ok {
		return true, answer
	}
	if err != nil {
		return true, serverErr(c, err)
	}
	m.ContextKey = string(accepted.bindKey)
	m.ContextOperations = len(accepted.fresh)
	m.ContextFresh = make([]string, 0, len(accepted.fresh))
	for _, op := range accepted.fresh {
		m.ContextFresh = append(m.ContextFresh, op.ID)
	}
	m.ContextEvent = pushedContextData(c, accepted)
	return false, nil
}

// contextBatchOf reads the objects of a push into a batch, refusing a name
// outside the context layout, a segment under the server's writer name, or a
// blob whose name is not the address of its bytes. refused reports that the
// answer has been written.
func contextBatchOf(c *echo.Context, objects []apiclient.ContextObjectWire) ([]platstore.ContextObject, bool, error) {
	batch := make([]platstore.ContextObject, 0, len(objects))
	for _, obj := range objects {
		if !workspace.ValidObjectName(obj.Name) {
			return nil, true, c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: "not a name in the context layout", Details: obj.Name, Code: contextObjectInvalidCode,
			})
		}
		if reservedSegment(obj.Name) {
			slog.WarnContext(c.Request().Context(), "push refused: a segment under the server's writer name",
				"path", c.Path(), "project_id", c.Param("id"), "object", obj.Name, "reference", requestID(c))
			return nil, true, c.JSON(http.StatusForbidden, ErrorResponse{
				Error:   fmt.Sprintf("%s is named under writer %s, which only the server writes under", obj.Name, platstore.ServerWriter),
				Details: obj.Name, Code: contextReservedWriterCode,
			})
		}
		if strings.HasPrefix(obj.Name, workspace.RemoteBlobDir) &&
			workspace.BlobObjectName(workspace.BlobAddress(obj.Data)) != obj.Name {
			return nil, true, c.JSON(http.StatusBadRequest, ErrorResponse{
				Error: "the blob's name is not the address of its bytes", Details: obj.Name, Code: contextObjectInvalidCode,
			})
		}
		batch = append(batch, platstore.ContextObject{Name: obj.Name, Data: obj.Data})
	}
	return batch, false, nil
}

// termsLanding lists where the edits of a terminology part land, once each:
// a concept created for one project lands in that project, and every other
// edit (a concept for the whole workspace, an edit or relation of a concept
// the workspace holds, a proposal) in the whole workspace, named "".
func termsLanding(e apiclient.TermsEdits) []string {
	var out []string
	add := func(at string) {
		if !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	for _, c := range e.Creates {
		add(c.ProjectID)
	}
	if len(e.Updates) > 0 || len(e.RelationAdds) > 0 || len(e.RelationRemoves) > 0 || e.Proposal != nil {
		add("")
	}
	return out
}

// appliesPushes reports whether the content store, through any wrappers,
// applies a push on one transaction.
func appliesPushes(cs platstore.ContentStore) bool {
	for cs != nil {
		if _, ok := cs.(platstore.PushApplyStore); ok {
			return true
		}
		inner, ok := cs.(interface{ Unwrap() platstore.ContentStore })
		if !ok {
			return false
		}
		cs = inner.Unwrap()
	}
	return false
}
