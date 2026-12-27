package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// Custodian seats are what a plan meters about people. A custodian is derived
// from permissions: someone holding a permission that authors what governs
// content (voice, terms) over a bounded region. The seat count therefore
// follows what people can do.
//
// Two enforcements:
//
//   - At grant time, a membership that would exceed the plan's allowance is
//     refused with the count and the limit.
//   - When a plan carries no custodian seats, as after a lapsed trial,
//     existing custodial authority stops resolving. The voice, terms, rules
//     and coordinates stay stored, and the authority returns with a plan.

// custodianAllowance returns the plan's custodian limit and whether it binds.
// A limit of -1 is unlimited.
func custodianAllowance(plan string) (limit int, bounded bool) {
	if plan == "" {
		return -1, false
	}
	limit = billing.GetLimit(billing.Plan(plan), billing.LimitMaxCustodians)
	return limit, limit >= 0
}

// custodialAuthoritySuspended reports whether the workspace's plan carries no
// custodian seats at all, which is what a lapsed trial leaves behind.
//
// Only bounded custody lapses. Blanket authority, such as the workspace
// owner's, stays, so an expired workspace can still approve its own work.
func custodialAuthoritySuspended(plan string) bool {
	limit, bounded := custodianAllowance(plan)
	return bounded && limit == 0
}

// custodians returns the ids of the people with bounded custody anywhere in the
// workspace. Each is one seat, whatever the number of regions or projects.
//
// An owner is left out: the owner's authority reaches the whole workspace and
// takes no seat, also when a project gives the owner a bounded role.
//
// A read that fails is an error: a count without an unreadable member would let
// a grant pass the allowance, or bill too few seats. A role template that no
// longer exists grants nothing, so its members have no custody.
func (s *Server) custodians(ctx context.Context, wsID string) (map[string]bool, error) {
	if s.AuthStore == nil || s.Services == nil || s.Services.Project == nil {
		return nil, errors.New("no project service")
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("list members of the workspace: %w", err)
	}
	owners := map[string]bool{}
	for _, m := range members {
		if m != nil && m.Role == platauth.RoleOwner {
			owners[m.UserID] = true
		}
	}
	projects, err := s.Services.Project.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	holders := map[string]bool{}
	for _, p := range projects {
		if p == nil {
			continue
		}
		members, err := s.AuthStore.ListProjectMembers(ctx, p.ID)
		if err != nil {
			return nil, fmt.Errorf("list members of project %s: %w", p.ID, err)
		}
		for _, m := range members {
			if m == nil || m.UserID == "" || owners[m.UserID] {
				continue
			}
			rt, err := s.AuthStore.GetRoleTemplate(ctx, m.WorkspaceID, m.RoleID)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read role %s: %w", m.RoleID, err)
			}
			if rt != nil && platauth.IsCustodian(rt.Permissions, platauth.CoordinateReach{}.Add(m.Coordinates)) {
				holders[m.UserID] = true
			}
		}
	}
	return holders, nil
}

// wouldBeCustodian reports whether a proposed membership is custody: a role that
// authors what governs content, held over a bounded region.
func (s *Server) wouldBeCustodian(ctx context.Context, wsID, roleID string, coords platauth.CoordinateFilter) (bool, error) {
	if coords.Unconstrained() {
		return false, nil
	}
	rt, err := s.AuthStore.GetRoleTemplate(ctx, wsID, roleID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read role %s: %w", roleID, err)
	}
	return rt != nil && platauth.IsCustodian(rt.Permissions, platauth.CoordinateReach{}.Add(coords)), nil
}

// guardCustodianSeat refuses a membership that would put the workspace over its
// custodian allowance. Returns nil when the grant is not custody or when the
// plan does not bound it. When the count cannot be established it refuses the
// grant with codeCustodianCountFailed.
//
// targetUserID is the person the membership is for, on both the add and the
// update path. They are excluded from the count and then added back once, so the
// seat is a *person*: someone who already holds custody elsewhere gaining a
// second region is still one custodian, and re-saving an existing custodian does
// not count their own seat against them.
func (s *Server) guardCustodianSeat(c *echo.Context, projectID, roleID string, coords platauth.CoordinateFilter, targetUserID string) error {
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	plan, _ := c.Get("workspace_plan").(string)
	if wsID == "" || s.AuthStore == nil {
		return nil
	}
	limit, bounded := custodianAllowance(plan)
	if !bounded {
		return nil
	}
	custody, err := s.wouldBeCustodian(ctx, wsID, roleID, coords)
	if err != nil {
		return custodianCountFailed(c, wsID, err)
	}
	if !custody {
		return nil
	}
	others, err := s.custodians(ctx, wsID)
	if err != nil {
		return custodianCountFailed(c, wsID, err)
	}
	delete(others, targetUserID)
	current := len(others) + 1
	if current <= limit {
		return nil
	}
	// apiErr writes the response and returns c.JSON's error, which is nil on
	// success. Returning it would let the caller's `err != nil` check fall
	// through and grant the membership behind the 403, so the refusal returns
	// the sentinel, as deny() does (see handlers_forge_setup.go).
	_ = apiErr(c, http.StatusForbidden, "custodian_limit_reached", map[string]any{
		"current": current,
		"limit":   limit,
	})
	return errAccessDenied
}

// codeCustodianCountFailed is the stable code for a custodial grant refused
// because the workspace's custodian seats could not be counted.
const codeCustodianCountFailed = "custodian_count_failed"

// custodianCountFailed logs why the seats could not be counted, answers 503
// and returns the refusal sentinel. A stored grant whose scope does not parse
// is logged with its table, project and user, since only a repair clears it.
func custodianCountFailed(c *echo.Context, wsID string, err error) error {
	ctx := c.Request().Context()
	if !scopeUnreadable(ctx, err, "workspace", wsID, "path", c.Path(), "reference", apierror.RequestID(c)) {
		slog.ErrorContext(ctx, "custodian seats: cannot count; refusing the grant",
			"workspace", wsID, "path", c.Path(), "reference", apierror.RequestID(c), "error", err)
	}
	_ = apiErr(c, http.StatusServiceUnavailable, codeCustodianCountFailed)
	return errAccessDenied
}

// recordCustodyLapse notes, once per request, that a caller's bounded custody
// did not resolve because the workspace's plan carries no custodian seats.
//
// It records an audit line and refuses nothing: the surface the caller is on
// leaves out the governing action. The line records a lapsed trial for
// later reading, beside the button that disappeared.
func (s *Server) recordCustodyLapse(c *echo.Context, reach platauth.CoordinateReach) {
	s.emitAudit(c, auditEvent{
		Type:   platev.EventAuthzDenied,
		Effect: "suspend",
		Data:   custodyLapseData(reach, c.Path()),
	})
}

// mcpPath is the route the server MCP answers on, as a custody lapse names it.
const mcpPath = "/mcp/*"

// custodyLapseData is what a custody lapse's audit line says: why, the
// coordinates the custody would have reached, and the route that asked.
func custodyLapseData(reach platauth.CoordinateReach, path string) map[string]string {
	return map[string]string{
		"reason":      "custodian_seats_unavailable",
		"coordinates": reach.String(),
		"path":        path,
	}
}
