package server

import (
	"context"
	"errors"
	"maps"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// requireTermsWrite admits a route's write to the workspace's terms as far
// as admission, which judges it where it lands: a principal who may write to
// the context of landing (empty: the workspace) passes, and a viewer is
// refused. A governed edit its author may not make then stands as a
// suggestion (termsWritten answers it with 202). A workspace whose terms are
// not recorded in its projects' logs has no admission, so the route needs
// manage_terms where the write lands there.
//
// It returns the outcome the write reports into, nil for an unrecorded
// store. A non-nil error means the refusal has been written.
func (s *Server) requireTermsWrite(c *echo.Context, landing string) (*termslog.Outcome, error) {
	ctx := c.Request().Context()
	_, _, recorded, err := s.workspaceTermsLog(ctx, c.Param("ws"))
	if err != nil {
		return nil, serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	if !recorded {
		return nil, s.requireNamedProject(c, landing, platauth.PermManageTerms)
	}
	p, err := s.requireContextWrite(c, landing, platauth.PermManageTerms)
	if err != nil {
		return nil, err
	}
	if p, err = s.withLogProjects(c, p); err != nil {
		return nil, err
	}
	ctx, out := termslog.WithOutcome(principal.WithContext(ctx, p))
	c.SetRequest(c.Request().WithContext(ctx))
	return out, nil
}

// withLogProjects adds to p what it may do on each other project of the
// workspace whose log records terms writes, so admission judges each part of
// a write on the project it lands in. A permission that could not be read is
// a 503 and no write.
func (s *Server) withLogProjects(c *echo.Context, p principal.Principal) (principal.Principal, error) {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok || p.WorkspaceID == "" {
		return p, nil
	}
	projects, err := bstore.LedgerReadsAt(cs.DB()).WorkspaceProjects(c.Request().Context(), p.WorkspaceID)
	if err != nil {
		return p, serverErr(c, err)
	}
	var ids []string
	for _, pr := range projects {
		if pr.Key != "" {
			ids = append(ids, pr.ID)
		}
	}
	return s.withProjects(c, p, ids)
}

// withProjects adds to p, the request's principal, what it may do on each of
// projects (principal.Principal.Elsewhere): nothing on one it cannot reach. A
// server that resolves nobody leaves p as it is. A permission that could not
// be read is a 503.
func (s *Server) withProjects(c *echo.Context, p principal.Principal, projects []string) (principal.Principal, error) {
	if s.AuthStore == nil {
		return p, nil
	}
	elsewhere := maps.Clone(p.Elsewhere)
	if elsewhere == nil {
		elsewhere = map[string]platauth.Permission{}
	}
	for _, id := range projects {
		if id == p.ProjectID {
			continue
		}
		at, err := s.principalAt(c, id)
		switch {
		case principal.Unresolved(err):
			return p, permissionsUnavailable(c, err)
		case err != nil:
			elsewhere[id] = 0
		default:
			elsewhere[id] = at.Project
		}
	}
	p.Elsewhere = elsewhere
	return p, nil
}

// errNoCommonProject refuses a write over concepts that apply in no common
// project, which the terms log would record nowhere.
const errNoCommonProject = "the concepts apply in no common project, so the write would take effect nowhere"

// requireConceptWrite admits a write that changes concepts the workspace
// holds. The write lands in each project of the workspace where every one of
// the concepts applies (termscope.Joins), the projects the terms log records
// it in. On a recorded store admission judges each of those parts with the
// principal's permission there (requireTermsWrite). A store with no log
// needs manage_terms on each of them, refuses a write that lands in none
// (409), and needs manage_terms in the workspace when it has no project.
// A removal from no project is judged in the workspace
// (requireConceptRemoval).
func (s *Server) requireConceptWrite(c *echo.Context, concepts ...termtypes.Concept) (*termslog.Outcome, error) {
	return s.judgeConceptWrite(c, false, concepts)
}

// requireConceptRemoval is requireConceptWrite for a removal, which a store
// with no log judges in the workspace when it lands in no project: what it
// removes is held, wherever it applies.
func (s *Server) requireConceptRemoval(c *echo.Context, concepts ...termtypes.Concept) (*termslog.Outcome, error) {
	return s.judgeConceptWrite(c, true, concepts)
}

func (s *Server) judgeConceptWrite(c *echo.Context, removal bool, concepts []termtypes.Concept) (*termslog.Outcome, error) {
	_, _, recorded, err := s.workspaceTermsLog(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return nil, serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	if recorded {
		return s.requireTermsWrite(c, "")
	}
	wsID, _ := c.Get("workspace_id").(string)
	projects := s.workspaceProjectIDs(c.Request().Context(), wsID)
	var landing []string
	for _, pid := range projects {
		if termscope.Joins(pid, concepts...) {
			landing = append(landing, pid)
		}
	}
	if len(landing) == 0 && (removal || len(projects) == 0) {
		return nil, s.requirePermission(c, platauth.PermManageTerms)
	}
	if len(landing) == 0 {
		if err := c.JSON(http.StatusConflict, ErrorResponse{Error: errNoCommonProject}); err != nil {
			return nil, err
		}
		return nil, errAnswered
	}
	for _, pid := range landing {
		if err := s.requireLandingPermission(c, pid, platauth.PermManageTerms); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// requireContextWrite refuses a write to context state by a principal that
// may write nothing where it lands (empty: the workspace): a viewer, or a
// request that resolved no principal. Any other principal reaches admission,
// which judges the write, and is returned. need names the permission the
// write governs, for the audit record of a refusal.
func (s *Server) requireContextWrite(c *echo.Context, landing string, need platauth.Permission) (principal.Principal, error) {
	p, err := s.principalAt(c, landing)
	if principal.Unresolved(err) {
		return principal.Principal{}, permissionsUnavailable(c, err)
	}
	if err != nil || p.Project&admission.WritePermission == 0 {
		s.emitAuthzDenied(c, need, "no_write")
		_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: "the principal may not write to this context", Code: contextNoWriteCode})
		return principal.Principal{}, errAccessDenied
	}
	return p, nil
}

// requireVoiceWrite admits a route's write to the workspace's voice profiles
// as far as admission, as requireTermsWrite does for terms. A workspace whose
// voice profiles are not kept from its projects' logs has no admission for
// them, so the route needs manage_voice there.
func (s *Server) requireVoiceWrite(c *echo.Context) error {
	wsID, _ := c.Get("workspace_id").(string)
	recorded, err := s.voiceRecorded(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if !recorded {
		if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
			return err
		}
	} else if _, err := s.requireContextWrite(c, "", platauth.PermManageVoice); err != nil {
		return err
	}
	// The write is judged as the request's principal (voicePrincipal).
	if p, ok := principalOf(c); ok {
		c.SetRequest(c.Request().WithContext(principal.WithContext(c.Request().Context(), p)))
	}
	return nil
}

// voiceRecorded reports whether a workspace's voice profiles are what its
// projects' logs fold to, so admission judges each write.
func (s *Server) voiceRecorded(ctx context.Context, wsID string) (bool, error) {
	vs, vok := s.VoiceStore.(*platvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if !vok || !cok || vs.DB() != cs.DB() || wsID == "" {
		return false, nil
	}
	return true, nil
}

// termsWritten answers a terms write: status and body when it took effect,
// and 202 Accepted with the same body when admission kept it as a
// suggestion.
func termsWritten(c *echo.Context, out *termslog.Outcome, status int, body any) error {
	if out.Suggested() {
		if body == nil {
			return c.JSON(http.StatusAccepted, map[string]string{"status": "suggested"})
		}
		return c.JSON(http.StatusAccepted, body)
	}
	if body == nil {
		return c.NoContent(status)
	}
	return c.JSON(status, body)
}

// termsWriteRefused answers a terms or voice write admission refused, or one
// with no project log to be recorded in (409), and reports false for any
// other error.
func termsWriteRefused(c *echo.Context, err error) (error, bool) {
	if errors.Is(err, termslog.ErrNoProject) || errors.Is(err, voicewrite.ErrNoProject) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()}), true
	}
	if _, ok := errors.AsType[*contextop.AdmitError](err); !ok {
		return nil, false
	}
	return admissionRefusal(c, err)
}
