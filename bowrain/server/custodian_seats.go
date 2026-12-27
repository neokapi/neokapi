package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"time"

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
//   - A change that makes somebody a custodian is refused when the workspace
//     then has more custodians than the plan includes. On a plan with a price
//     per seat, a change that needs another seat is refused when every paid seat
//     is taken. The changes are a membership, an edit of a role, an owner with
//     a bounded role who becomes a member, and the restore of a project.
//   - When a plan carries no custodian seats, as after a lapsed trial,
//     existing custodial authority stops resolving. The voice, terms, rules
//     and coordinates stay stored, and the authority returns with a plan.
//
// A workspace has more custodians than seats after its owner reduces the seats.
// Those custodians keep their permissions, and the next new one is refused.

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
// An owner with a bounded role in a project is among them. The plan's limit
// counts that person, so a later change from owner to member cannot bring the
// workspace over the limit. No seat is paid for an owner: see custody.billed.
//
// The custodians of an archived project take no seat until it is restored.
//
// A read that fails is an error: a count without an unreadable member would let
// a grant pass the allowance, or bill too few seats. A role template that no
// longer exists grants nothing, so its members have no custody.
func (s *Server) custodians(ctx context.Context, wsID string) (map[string]bool, error) {
	return s.custodiansWithRole(ctx, wsID, "", 0)
}

// custodiansWithRole is custodians as they would be if the role roleID had the
// permissions perms. An empty roleID changes no role.
func (s *Server) custodiansWithRole(ctx context.Context, wsID, roleID string, perms platauth.Permission) (map[string]bool, error) {
	if s.AuthStore == nil || s.Services == nil || s.Services.Project == nil {
		return nil, errors.New("no project service")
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
		if err := s.addCustodiansOf(ctx, holders, p.ID, roleID, perms); err != nil {
			return nil, err
		}
	}
	return holders, nil
}

// addCustodiansOf adds the people with bounded custody in a project to holders,
// as they would be if the role roleID had the permissions perms. An empty roleID
// changes no role.
func (s *Server) addCustodiansOf(ctx context.Context, holders map[string]bool, projectID, roleID string, perms platauth.Permission) error {
	members, err := s.AuthStore.ListProjectMembers(ctx, projectID)
	if err != nil {
		return fmt.Errorf("list members of project %s: %w", projectID, err)
	}
	for _, m := range members {
		if m == nil || m.UserID == "" {
			continue
		}
		rt, err := s.AuthStore.GetRoleTemplate(ctx, m.WorkspaceID, m.RoleID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read role %s: %w", m.RoleID, err)
		}
		if rt == nil {
			continue
		}
		granted := rt.Permissions
		if roleID != "" && m.RoleID == roleID {
			granted = perms
		}
		if platauth.IsCustodian(granted, platauth.CoordinateReach{}.Add(m.Coordinates)) {
			holders[m.UserID] = true
		}
	}
	return nil
}

// custody is who governs content in a workspace: its custodians and its owners.
type custody struct {
	custodians map[string]bool
	owners     map[string]bool
}

// billed returns the custodians a seat is paid for: all but the owners.
func (c custody) billed() map[string]bool {
	billed := maps.Clone(c.custodians)
	for id := range c.owners {
		delete(billed, id)
	}
	return billed
}

// custodyIn returns the custodians and owners of a workspace.
func (s *Server) custodyIn(ctx context.Context, wsID string) (custody, error) {
	custodians, err := s.custodians(ctx, wsID)
	if err != nil {
		return custody{}, err
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		return custody{}, fmt.Errorf("list the workspace's owners: %w", err)
	}
	owners := map[string]bool{}
	for _, m := range members {
		if m != nil && m.Role == platauth.RoleOwner {
			owners[m.UserID] = true
		}
	}
	return custody{custodians: custodians, owners: owners}, nil
}

// paidSeats returns the number of custodian seats the workspace pays for and
// whether it limits the custodians. It does on a plan with a price per seat that
// was bought through Stripe. A plan that an administrator gave has no paid seats
// to count.
func (s *Server) paidSeats(ctx context.Context, wsID, plan string) (seats int, bounded bool, err error) {
	if !billing.PerSeatPlans[billing.Plan(plan)] || s.BillingStore == nil {
		return 0, false, nil
	}
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if noSuch(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if sub == nil || sub.StripeSubscriptionID == "" {
		return 0, false, nil
	}
	return max(sub.SeatCount, 1), true, nil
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
// custodian allowance or its paid seats. targetUserID is the person the
// membership is for, on both the add and the update path. Somebody who is a
// custodian already takes no further seat.
//
// The caller writes the membership and then calls release: see guardCustody.
func (s *Server) guardCustodianSeat(c *echo.Context, roleID string, coords platauth.CoordinateFilter, targetUserID string) (release func(), err error) {
	return s.guardCustody(c, func(ctx context.Context, wsID string, after *custody) error {
		custodian, err := s.wouldBeCustodian(ctx, wsID, roleID, coords)
		if err != nil {
			return err
		}
		if custodian {
			after.custodians[targetUserID] = true
		}
		return nil
	})
}

// guardRoleCustody refuses an edit of a role that would put the workspace over
// its custodian allowance or its paid seats: a role that gets a permission to
// author what governs content makes everybody who has it for a bounded region a
// custodian. The caller writes the role and then calls release.
func (s *Server) guardRoleCustody(c *echo.Context, roleID string, perms platauth.Permission) (release func(), err error) {
	return s.guardCustody(c, func(ctx context.Context, wsID string, after *custody) (err error) {
		after.custodians, err = s.custodiansWithRole(ctx, wsID, roleID, perms)
		return err
	})
}

// guardOwnerCustody refuses to make an owner a member when that person is a
// custodian and every paid seat is taken: no seat is paid for an owner. It
// counts nothing for any other change of a role in the workspace, since that
// takes no seat. The caller writes the role and then calls release.
func (s *Server) guardOwnerCustody(c *echo.Context, userID string, role platauth.Role) (release func(), err error) {
	free := func() {}
	wsID, _ := c.Get("workspace_id").(string)
	plan, _ := c.Get("workspace_plan").(string)
	if role == platauth.RoleOwner || !billing.PerSeatPlans[billing.Plan(plan)] {
		return free, nil
	}
	m, err := s.AuthStore.GetMembership(c.Request().Context(), wsID, userID)
	if noSuch(err) {
		return free, nil
	}
	if err != nil {
		return nil, custodianCountFailed(c, wsID, err)
	}
	if m.Role != platauth.RoleOwner {
		return free, nil
	}
	return s.guardCustody(c, func(_ context.Context, _ string, after *custody) error {
		delete(after.owners, userID)
		return nil
	})
}

// guardRestoredCustody refuses to restore an archived project whose custodians
// would put the workspace over its custodian allowance or its paid seats. The
// caller restores the project and then calls release.
func (s *Server) guardRestoredCustody(c *echo.Context, projectID string) (release func(), err error) {
	return s.guardCustody(c, func(ctx context.Context, _ string, after *custody) error {
		return s.addCustodiansOf(ctx, after.custodians, projectID, "", 0)
	})
}

// guardCustody refuses a change that makes somebody a custodian when the
// workspace then has more custodians than the plan includes, or that needs a
// seat when every paid seat is taken. change edits the workspace's custody into
// what it is after the change. A change that needs no further seat passes, also
// in a workspace that is over its limit. When the custodians cannot be counted
// it refuses with codeCustodianCountFailed.
//
// Without an error the workspace's custody is locked until the caller calls
// release, so that two changes at the same time cannot both take the last seat.
func (s *Server) guardCustody(c *echo.Context, change func(ctx context.Context, wsID string, after *custody) error) (release func(), err error) {
	free := func() {}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	plan, _ := c.Get("workspace_plan").(string)
	if wsID == "" || s.AuthStore == nil {
		return free, nil
	}
	limit, bounded := custodianAllowance(plan)
	if !bounded {
		return free, nil
	}
	unlock, err := s.lockCustody(ctx, wsID)
	if err != nil {
		return nil, custodianCountFailed(c, wsID, err)
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	before, err := s.custodyIn(ctx, wsID)
	if err != nil {
		return nil, custodianCountFailed(c, wsID, err)
	}
	after := custody{custodians: maps.Clone(before.custodians), owners: maps.Clone(before.owners)}
	if err := change(ctx, wsID, &after); err != nil {
		return nil, custodianCountFailed(c, wsID, err)
	}
	// apiErr writes the response and returns c.JSON's error, which is nil on
	// success. Returning it would let the caller's `err != nil` check fall
	// through and grant the membership behind the 403, so the refusal returns
	// the sentinel, as deny() does (see handlers_forge_setup.go).
	if n := len(after.custodians); n > limit && adds(before.custodians, after.custodians) {
		_ = apiErr(c, http.StatusForbidden, "custodian_limit_reached", map[string]any{
			"current": n,
			"limit":   limit,
		})
		return nil, errAccessDenied
	}
	billed := after.billed()
	if !adds(before.billed(), billed) {
		return unlock, nil
	}
	paid, bounded, err := s.paidSeats(ctx, wsID, plan)
	if err != nil {
		return nil, custodianCountFailed(c, wsID, err)
	}
	if bounded && len(billed) > paid {
		_ = apiErr(c, http.StatusForbidden, "custodian_seats_reached", map[string]any{
			"current": len(billed),
			"paid":    paid,
		})
		return nil, errAccessDenied
	}
	return unlock, nil
}

// lockCustody locks the custody of a workspace against another change of it and
// returns the unlock. Two locks apply: one in this instance, and a PostgreSQL
// advisory lock that covers the other instances. Without PostgreSQL only the
// first applies.
//
// The second takes a database connection until the unlock, and the change needs
// others meanwhile. So one request for each workspace takes a connection, and
// custodyConns of them in this instance, which leaves the rest of the pool to
// the changes. The wait for the locks ends after custodyLockBudget.
func (s *Server) lockCustody(ctx context.Context, wsID string) (unlock func(), err error) {
	wait, cancel := context.WithTimeout(ctx, custodyLockBudget)
	defer cancel()
	workspace, _ := s.custodyLocks.LoadOrStore(wsID, make(chan struct{}, 1))
	leave, err := enter(wait, workspace.(chan struct{}))
	if err != nil {
		return nil, fmt.Errorf("lock the workspace's custody: %w", err)
	}
	db := s.advisoryDB()
	if db == nil {
		return leave, nil
	}
	conns, _ := s.custodyLocks.LoadOrStore(custodyConnsKey{}, make(chan struct{}, custodyConns))
	giveBack, err := enter(wait, conns.(chan struct{}))
	if err != nil {
		leave()
		return nil, fmt.Errorf("lock the workspace's custody: %w", err)
	}
	conn, err := db.Conn(wait)
	if err != nil {
		giveBack()
		leave()
		return nil, fmt.Errorf("lock the workspace's custody: %w", err)
	}
	key := "bowrain_custody:" + wsID
	if _, err := conn.ExecContext(wait, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, key); err != nil {
		closeSession(conn)
		giveBack()
		leave()
		return nil, fmt.Errorf("lock the workspace's custody: %w", err)
	}
	return func() {
		defer leave()
		defer giveBack()
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), custodyUnlockBudget)
		defer cancel()
		if _, err := conn.ExecContext(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key); err != nil {
			slog.WarnContext(ctx, "custodian seats: ending the session that has the lock", "workspace", wsID, "error", err)
			closeSession(conn)
			return
		}
		_ = conn.Close()
	}, nil
}

// enter takes a place in room, waiting for one until ctx is done, and returns
// what gives it back.
func enter(ctx context.Context, room chan struct{}) (leave func(), err error) {
	select {
	case room <- struct{}{}:
		return func() { <-room }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// custodyConns is how many custody locks one server instance has at a time, and
// so how many database connections they take.
const custodyConns = 2

// custodyConnsKey is the entry of Server.custodyLocks that counts them.
type custodyConnsKey struct{}

// custodyLockBudget bounds the wait for a custody lock.
const custodyLockBudget = 10 * time.Second

// custodyUnlockBudget bounds the release of a custody lock.
const custodyUnlockBudget = 5 * time.Second

// closeSession closes the database session behind conn instead of returning it to
// the pool, which releases a session lock it may still have.
func closeSession(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

// adds reports whether after has a person that before does not.
func adds(before, after map[string]bool) bool {
	for id := range after {
		if !before[id] {
			return true
		}
	}
	return false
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
