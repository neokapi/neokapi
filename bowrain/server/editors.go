package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// Team has a price for each editor: a person who may change the voice or the terms
// (principal.Editors). The workspace pays for its seats first, and a change that
// makes somebody an editor needs a free one. Everybody else is free. A trial and
// Enterprise have as many editors as the workspace needs.

// Every change that can make somebody an editor passes through takeSeats: a
// member, an invitation, a role in a project or a team, the permissions of a
// role, a deny rule that goes away, and a project that is restored. A workspace
// buys a seat for each of its editors, and cannot go below that (checkoutSeats).

// The seats can also change at Stripe: in the customer portal, by a payment form that
// was opened when the workspace had fewer editors, or by a refund. An administrator can
// change the plan. So the server counts after each of these (CheckEditorSeats). A
// workspace with more editors than paid seats is read-only until they fit
// (billing.ReadOnlyTooManyEditors). Nobody loses a role. The owner buys seats, or makes
// changes to who may do what (writesWithTooManyEditors).

// Fewer seats start at the end of the paid period. The smaller number counts for a
// new editor from the moment the owner chooses it (seatCount), so there is a seat
// for each editor when the period begins.

// Error codes for a change that makes somebody an editor.
const (
	codeEditorSeatsReached = "editor_seats_reached"
	codeEditorSeatsPlanned = "editor_seats_planned"
	codeEditorCountFailed  = "editor_count_failed"
)

// editorSeatsError refuses another editor when every seat is taken.
type editorSeatsError struct {
	Current int
	seatCount
}

func (e *editorSeatsError) Error() string {
	if e.Planned > 0 {
		return fmt.Sprintf("the workspace would have %d editors, and a change to %d seats is planned", e.Current, e.Planned)
	}
	return fmt.Sprintf("the workspace would have %d editors, and it pays for %d seats", e.Current, e.Paid)
}

// noFreeSeat reports that err refuses another editor, and not that the editors
// could not be counted.
func noFreeSeat(err error) bool {
	_, full := errors.AsType[*editorSeatsError](err)
	return full
}

// staffing is who may do what in a workspace, and its projects that are not
// archived.
type staffing struct {
	access   *platauth.WorkspaceAccess
	projects []string
}

func (st staffing) editors(ctx context.Context) ([]principal.Editor, error) {
	return principal.Editors(ctx, st.access, st.projects)
}

// staffingOf reads the staffing of a workspace.
func (s *Server) staffingOf(ctx context.Context, wsID string) (staffing, error) {
	if s.AuthStore == nil || s.Services == nil || s.Services.Project == nil {
		return staffing{}, errors.New("no project service")
	}
	access, err := s.AuthStore.WorkspaceAccess(ctx, wsID)
	if err != nil {
		return staffing{}, err
	}
	projects, err := s.Services.Project.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return staffing{}, fmt.Errorf("list projects: %w", err)
	}
	st := staffing{access: access}
	for _, p := range projects {
		st.projects = append(st.projects, p.ID)
	}
	return st, nil
}

// editorsOf returns the editors of a workspace.
func (s *Server) editorsOf(ctx context.Context, wsID string) ([]principal.Editor, error) {
	st, err := s.staffingOf(ctx, wsID)
	if err != nil {
		return nil, err
	}
	return st.editors(ctx)
}

// takeSeats checks a change of who may do what in a workspace, before it is made.
// change edits the staffing into what it is after the change. The error is an
// *editorSeatsError when somebody becomes an editor and has no seat (noFreeSeat),
// and otherwise a failure to count. A change that makes nobody an editor passes,
// also in a workspace with more editors than seats.
//
// Without an error the workspace is locked until the caller calls release, after
// it made the change. So two changes at the same time cannot both take the last
// seat.
func (s *Server) takeSeats(ctx context.Context, wsID, plan string, change func(st *staffing)) (release func(), err error) {
	free := func() {}
	_, pays, err := s.paidSeats(ctx, wsID, plan)
	if err != nil {
		return nil, err
	}
	if wsID == "" || s.AuthStore == nil || !pays {
		return free, nil
	}
	unlock, err := s.lockSeats(ctx, wsID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	before, err := s.staffingOf(ctx, wsID)
	if err != nil {
		return nil, err
	}
	after := staffing{access: before.access.Clone(), projects: append([]string(nil), before.projects...)}
	change(&after)
	if err := s.checkSeats(ctx, wsID, plan, before, after); err != nil {
		return nil, err
	}
	return unlock, nil
}

// checkSeats returns an *editorSeatsError for a change after which the workspace has
// more editors than before it, and more than it pays for. The caller has the lock of
// the seats, because another change can set their number.
func (s *Server) checkSeats(ctx context.Context, wsID, plan string, before, after staffing) error {
	paid, pays, err := s.paidSeats(ctx, wsID, plan)
	if err != nil {
		return err
	}
	had, err := before.editors(ctx)
	if err != nil {
		return err
	}
	has, err := after.editors(ctx)
	if err != nil {
		return err
	}
	if pays && len(has) > len(had) && len(has) > paid.forEditors() {
		return &editorSeatsError{Current: len(has), seatCount: paid}
	}
	return nil
}

// seatCount is the number of seats that a workspace pays for.
type seatCount struct {
	Paid int
	// Planned is the smaller number from the next period on, when the owner chose
	// fewer seats, and 0 otherwise.
	Planned int
}

// forEditors returns how many editors the seats are for.
func (n seatCount) forEditors() int {
	if n.Planned > 0 {
		return n.Planned
	}
	return n.Paid
}

// planSeatsFor stores a smaller number of seats that starts with the next period.
// It counts the editors under the lock that a new editor takes, so both cannot use
// the same seat. The caller has the billing lock, and updates the record from
// Stripe after it, also when Stripe did not make the change.
func (s *Server) planSeatsFor(ctx context.Context, sub *billing.Subscription, seats int) error {
	if sub.PlannedSeats > 0 && sub.PlannedSeats <= seats {
		return nil
	}
	unlock, err := s.lockSeats(ctx, sub.WorkspaceID)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.checkoutSeats(ctx, sub.WorkspaceID, seats); err != nil {
		return err
	}
	return s.BillingStore.SetPlannedSeats(ctx, sub.WorkspaceID, seats)
}

// paidSeats returns the number of seats the workspace pays for, and whether that
// number limits its editors. It does on a plan with a price for each seat that
// was bought through Stripe, also in a trial with a card. A trial without a card, and
// a plan that an administrator gave, have no paid seats to count.
func (s *Server) paidSeats(ctx context.Context, wsID, plan string) (seats seatCount, pays bool, err error) {
	if !billing.PerSeatPlans[billing.Plan(plan)] || s.BillingStore == nil {
		return seatCount{}, false, nil
	}
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if noSuch(err) {
		return seatCount{}, false, nil
	}
	if err != nil {
		return seatCount{}, false, fmt.Errorf("read the paid seats: %w", err)
	}
	if sub == nil || sub.StripeSubscriptionID == "" {
		return seatCount{}, false, nil
	}
	seats = seatCount{Paid: sub.PaidSeats()}
	if sub.PlannedSeats < seats.Paid {
		seats.Planned = sub.PlannedSeats
	}
	return seats, true, nil
}

// editorSeatStore stores the answer of a count of the editors.
type editorSeatStore interface {
	SetEditorsOverSeats(ctx context.Context, workspaceID string, over bool) (changed bool, err error)
}

// CheckEditorSeats counts the editors of a workspace, and makes it read-only while it has
// more of them than the seats it pays for. Whatever changes the seats or the plan calls it
// afterwards. A count that fails is logged, and the answer of the last one stays.
func (s *Server) CheckEditorSeats(ctx context.Context, wsID string) {
	opened, err := s.storeOverSeats(ctx, wsID)
	if err != nil {
		slog.ErrorContext(ctx, "cannot check whether a workspace has a seat for each editor", "workspace", wsID, "error", err)
		return
	}
	if opened {
		// Work that was held while the workspace was read-only goes on.
		s.releaseWorkspaceBudgetHolds(ctx, wsID)
	}
}

// storeOverSeats counts and stores under the lock of the seats, so the answer is for the
// editors and the seats of one moment. opened is true for a workspace that had too many
// editors before.
func (s *Server) storeOverSeats(ctx context.Context, wsID string) (opened bool, err error) {
	store, ok := s.BillingStore.(editorSeatStore)
	if !ok || s.AuthStore == nil || wsID == "" {
		return false, nil
	}
	unlock, err := s.lockSeats(ctx, wsID)
	if err != nil {
		return false, err
	}
	defer unlock()
	workspace, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return false, fmt.Errorf("read the workspace's plan: %w", err)
	}
	seats, pays, err := s.paidSeats(ctx, wsID, workspace.Plan)
	if err != nil {
		return false, err
	}
	over := false
	if pays {
		editors, err := s.editorsOf(ctx, wsID)
		if err != nil {
			return false, err
		}
		over = len(editors) > seats.Paid
	}
	changed, err := store.SetEditorsOverSeats(ctx, wsID, over)
	return changed && !over, err
}

// countOverSeats counts the editors of a workspace that had too many at the last count
// (billing.WriteGate). When they fit now, it stores that for the workers.
func (s *Server) countOverSeats(ctx context.Context, sub *billing.Subscription) (int, error) {
	editors, err := s.editorsOf(ctx, sub.WorkspaceID)
	if err != nil {
		return 0, err
	}
	if len(editors) <= sub.PaidSeats() {
		s.CheckEditorSeats(ctx, sub.WorkspaceID)
	}
	return len(editors), nil
}

// inTrial reports whether the workspace is in a trial without a card.
func (s *Server) inTrial(ctx context.Context, wsID string) (bool, error) {
	if s.BillingStore == nil {
		return false, nil
	}
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if noSuch(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the trial: %w", err)
	}
	return sub != nil && sub.StripeSubscriptionID == "" && sub.Status == "trialing", nil
}

// lockSeats locks the editors of a workspace against another change of them, in
// this instance and in the others, and returns the unlock.
func (s *Server) lockSeats(ctx context.Context, wsID string) (unlock func(), err error) {
	return s.seatLocks.Lock(ctx, s.advisoryDB(), wsID, storage.KeyLockOptions{
		Prefix: "bowrain_editors:",
		Conns:  seatLockConns,
		Wait:   seatLockBudget,
	})
}

// seatLockConns is how many of these locks one server instance has at a time, and
// so how many database connections they take.
const seatLockConns = 2

// seatLockBudget bounds the wait for such a lock.
const seatLockBudget = 10 * time.Second

// guardEditors is takeSeats for a request. It writes the response for a change
// that is refused, and returns errAccessDenied, so the caller stops there.
func (s *Server) guardEditors(c *echo.Context, change func(st *staffing)) (release func(), err error) {
	wsID, _ := c.Get("workspace_id").(string)
	plan, _ := c.Get("workspace_plan").(string)
	release, err = s.takeSeats(c.Request().Context(), wsID, plan, change)
	if err != nil {
		return nil, seatsRefused(c, wsID, err)
	}
	return release, nil
}

// guardMember is guardEditors for a workspace role of a person.
func (s *Server) guardMember(c *echo.Context, userID string, role platauth.Role) (release func(), err error) {
	return s.guardEditors(c, func(st *staffing) { st.access.Members[userID] = role })
}

// admitMember is takeSeats for a person who accepts an invitation. Nobody joins a
// workspace that is read-only: the error is a *billing.ReadOnlyError.
func (s *Server) admitMember(ctx context.Context, wsID, userID string, role platauth.Role) (release func(), err error) {
	workspace, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("read the workspace's plan: %w", err)
	}
	if why := s.writeGate().CheckPlan(ctx, wsID, billing.Plan(workspace.Plan)); why != nil {
		return nil, why
	}
	return s.takeSeats(ctx, wsID, workspace.Plan, func(st *staffing) { st.access.Members[userID] = role })
}

// invited is the person of an invitation, whom the server does not know yet.
const invited = "\x00invited"

// seatsRefused writes the response for an error of takeSeats or admitMember, and
// returns errAccessDenied.
func seatsRefused(c *echo.Context, wsID string, err error) error {
	if e, ok := errors.AsType[*billing.ReadOnlyError](err); ok {
		details := e.Details()
		details["joining"] = true
		_ = apierror.WriteSentence(c, http.StatusForbidden, apierror.CodeWorkspaceReadOnly, details)
		return errAccessDenied
	}
	if e, ok := errors.AsType[*editorSeatsError](err); ok {
		if e.Planned > 0 {
			_ = apiErr(c, http.StatusForbidden, codeEditorSeatsPlanned, map[string]any{"current": e.Current, "paid": e.Paid, "planned": e.Planned})
			return errAccessDenied
		}
		_ = apiErr(c, http.StatusForbidden, codeEditorSeatsReached, map[string]any{"current": e.Current, "paid": e.Paid})
		return errAccessDenied
	}
	slog.ErrorContext(c.Request().Context(), "cannot count the editors of a workspace; the change is refused",
		"workspace", wsID, "path", c.Path(), "reference", apierror.RequestID(c), "error", err)
	_ = apiErr(c, http.StatusServiceUnavailable, codeEditorCountFailed)
	return errAccessDenied
}

// workspaceEditor is an editor with the names that the Billing page shows.
type workspaceEditor struct {
	principal.Editor
	Name     string                 `json:"name"`
	Projects []workspaceEditorPlace `json:"projects"`
}

// workspaceEditorPlace is the project role of an editor with the project's name.
type workspaceEditorPlace struct {
	principal.EditorRole
	ProjectName string `json:"project_name"`
}

// EditorsResponse has the people who take an editor's seat, and the seats that the
// workspace pays for.
type EditorsResponse struct {
	Editors []workspaceEditor `json:"editors"`
	// PaidSeats is the number of seats the workspace pays for. It is null for a
	// workspace that pays for none, such as one in a trial without a card.
	PaidSeats *int `json:"paid_seats"`
	// PlannedSeats is the smaller number of seats from the next period on. It is
	// null when no such change is planned. A new editor needs a seat in it already.
	PlannedSeats *int `json:"planned_seats"`
	// Trial reports that the workspace is in a trial without a card, in which a
	// seat costs nothing.
	Trial bool `json:"trial"`
	// Roles are the workspace roles that make a person an editor.
	Roles []platauth.Role `json:"roles"`
}

// HandleListEditors returns the editors of the workspace, with the role that
// makes each of them one. A project that the caller may not view is left out of
// the reasons.
// GET /api/v1/:ws/billing/editors
func (s *Server) HandleListEditors(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	plan, _ := c.Get("workspace_plan").(string)
	st, err := s.staffingOf(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	editors, err := st.editors(ctx)
	if err != nil {
		return serverErr(c, err)
	}
	roles, err := principal.EditorRoles(ctx, st.access)
	if err != nil {
		return serverErr(c, err)
	}
	listed, err := s.Services.Project.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	inView, err := s.projectsInView(c, listed)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(inView))
	for _, p := range inView {
		names[p.ID] = p.Name
	}
	resp := EditorsResponse{
		Editors: make([]workspaceEditor, 0, len(editors)),
		Roles:   roles,
	}
	seats, pays, err := s.paidSeats(ctx, wsID, plan)
	if err != nil {
		return serverErr(c, err)
	}
	if pays {
		resp.PaidSeats = &seats.Paid
		if seats.Planned > 0 {
			resp.PlannedSeats = &seats.Planned
		}
	} else if resp.Trial, err = s.inTrial(ctx, wsID); err != nil {
		return serverErr(c, err)
	}
	for _, e := range editors {
		named := workspaceEditor{Editor: e, Name: s.personName(ctx, e.UserID), Projects: []workspaceEditorPlace{}}
		for _, role := range e.Projects {
			if name, ok := names[role.ProjectID]; ok {
				named.Projects = append(named.Projects, workspaceEditorPlace{EditorRole: role, ProjectName: name})
			}
		}
		resp.Editors = append(resp.Editors, named)
	}
	return c.JSON(http.StatusOK, resp)
}
