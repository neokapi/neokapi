package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
)

// WorkspaceRequest is the request body for creating/updating a workspace.
type WorkspaceRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	// Description is a pointer so an omitted field leaves the value untouched,
	// while an explicit "" clears the description (rename form can blank it).
	Description *string `json:"description,omitempty"`
	LogoURL     string  `json:"logo_url,omitempty"`
	// PreferredModel selects a platform AI model for this workspace. A pointer
	// so an omitted field leaves the value untouched; an explicit "" resets to
	// the platform default. Honored only when the admin has enabled customer
	// model choice and the model is in the enabled set.
	PreferredModel *string `json:"preferred_model,omitempty"`
	// VoiceProfileID is the workspace-level default voice profile: the base
	// rung of the hierarchical resolver that a project, stream or collection
	// binding overrides. A pointer so an omitted field is untouched; an explicit
	// "" clears the default.
	VoiceProfileID *string `json:"voice_profile_id,omitempty"`
}

// MemberRequest is the request body for adding a member to a workspace.
type MemberRequest struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

// RoleUpdateRequest is the request body for updating a member's role.
type RoleUpdateRequest struct {
	Role string `json:"role"`
}

func (s *Server) HandleCreateWorkspace(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	// Signups gate (ctrl-managed): when an admin closes signups, block the
	// self-serve workspace-creation entry point.
	if !s.PlatformConfig.SignupsOpen() {
		return apiErr(c, http.StatusForbidden, "signups are currently closed")
	}

	var req WorkspaceRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Name == "" {
		return apiErr(c, http.StatusBadRequest, "name is required")
	}
	if req.Slug == "" {
		return apiErr(c, http.StatusBadRequest, "slug is required")
	}

	description := ""
	if req.Description != nil {
		description = *req.Description
	}
	w := &platauth.Workspace{
		Name:        req.Name,
		Slug:        req.Slug,
		Description: description,
		LogoURL:     req.LogoURL,
	}

	// Add the creator as owner of the new workspace.
	userID, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()
	if s.Services != nil && s.Services.Auth != nil && userID != "" {
		if err := s.Services.Auth.CreateWorkspaceWithOwner(ctx, w, userID); err != nil {
			return addressRefused(c, err)
		}
		w.Role = platauth.RoleOwner
	} else {
		if err := s.AuthStore.CreateWorkspace(ctx, w); err != nil {
			return serverErr(c, err)
		}
	}

	w = s.startPlan(ctx, userID, w)
	w.Role = platauth.RoleOwner

	return c.JSON(http.StatusCreated, w)
}

// trial is the trial that a workspace can start now.
func (s *Server) trial() billing.Trial {
	t := billing.NewTrial(s.PlatformConfig.DefaultPlan(), s.PlatformConfig.TrialDays())
	t.EveryWorkspace = !s.paymentOpen()
	return t
}

// startPlan starts the trial of a new workspace. The first workspace of the account
// userID gets the one-time credits with it. A further one has a trial only while
// payment is closed, and is read-only otherwise. A server that sells no plans gives
// the workspace the plan of its setting instead. It returns the workspace with its
// plan.
func (s *Server) startPlan(ctx context.Context, userID string, w *platauth.Workspace) *platauth.Workspace {
	if s.BillingStore == nil {
		return w
	}
	if plan := s.Config.WorkspacePlan; plan != "" {
		billing.EnsureTrialGrant(ctx, s.BillingStore, w.ID)
		billing.GivePlan(ctx, s.BillingStore, w.ID, plan, s.planSyncer())
	} else {
		trial := s.trial()
		started, credited := billing.StartTrial(ctx, s.BillingStore, userID, w.ID, trial, s.planSyncer())
		if !started {
			return w
		}
		if credited {
			// Stripe has no trial of ours, so no webhook reports its start.
			props := analytics.Props(w.ID, "")
			props["plan"] = string(trial.Plan)
			props["trial_days"] = trial.Days
			s.trackPersonEvent(ctx, userID, analytics.EventTrialStarted, props)
		}
	}

	updated, err := s.AuthStore.GetWorkspace(ctx, w.ID)
	if err != nil {
		slog.WarnContext(ctx, "read a new workspace with its plan", "id", w.ID, "error", err)
		return w
	}
	return updated
}

// ensureStartPlan repairs the plan of a workspace, and returns the plan that the
// workspace then has. It does startPlan for a workspace whose creation could not,
// such as while the database had an error: until then the workspace has no balance,
// and its AI work has no limit. While payment is closed, it puts a workspace without
// a plan into a trial. A failure is logged, and the next request tries again.
func (s *Server) ensureStartPlan(ctx context.Context, wsID, plan string) string {
	has, err := s.BillingStore.HasTrialCredits(ctx, wsID)
	if err == nil && !has {
		plan, err = s.startMissingPlan(ctx, wsID)
	}
	if err == nil && plan == string(billing.PlanFree) && s.Config.WorkspacePlan == "" && !s.paymentOpen() {
		plan, err = s.openTrial(ctx, wsID)
	}
	if err != nil {
		slog.ErrorContext(ctx, "cannot give a workspace its plan and its credits", "id", wsID, "error", err)
	}
	return plan
}

// trialOpener is billing.PgBillingStore, where the store of the server is one.
type trialOpener interface {
	OpenTrials(ctx context.Context, trial billing.Trial, workspaceID string) (int64, error)
}

// openTrial puts a workspace without a plan into a trial, and returns its plan.
func (s *Server) openTrial(ctx context.Context, wsID string) (string, error) {
	if store, ok := s.BillingStore.(trialOpener); ok {
		if _, err := store.OpenTrials(ctx, s.trial(), wsID); err != nil {
			return string(billing.PlanFree), err
		}
	}
	w, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return string(billing.PlanFree), err
	}
	return w.Plan, nil
}

// startMissingPlan does startPlan for the owner of a workspace.
func (s *Server) startMissingPlan(ctx context.Context, wsID string) (string, error) {
	w, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return string(billing.PlanFree), err
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		return w.Plan, err
	}
	owner := ""
	for _, m := range members {
		if m.Role == platauth.RoleOwner {
			owner = m.UserID
			break
		}
	}
	return s.startPlan(ctx, owner, w).Plan, nil
}

func (s *Server) HandleListWorkspaces(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	userID := c.Get("user_id")
	if userID == nil {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}
	workspaces, err := s.AuthStore.ListWorkspaces(c.Request().Context(), userID.(string))
	if err != nil {
		return serverErr(c, err)
	}
	// An API token works only in the workspace it was minted in, so a
	// request with one lists only that workspace.
	if tokenWS := requestTokenWorkspace(c); tokenWS != "" {
		workspaces = slices.DeleteFunc(workspaces, func(w *platauth.Workspace) bool { return w.ID != tokenWS })
	}
	return c.JSON(http.StatusOK, workspaces)
}

func (s *Server) HandleGetWorkspace(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}
	// Enrich with the current user's role if available.
	if userID, ok := c.Get("user_id").(string); ok && userID != "" {
		if m, err := s.AuthStore.GetMembership(c.Request().Context(), w.ID, userID); err == nil {
			w.Role = m.Role
		}
	}
	return c.JSON(http.StatusOK, w)
}

func (s *Server) HandleUpdateWorkspace(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}

	// Verify the calling user has admin or owner role.
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	var req WorkspaceRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	// Look up workspace by slug.
	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}

	if req.Name != "" {
		w.Name = req.Name
	}
	if req.Description != nil {
		w.Description = *req.Description
	}
	if req.LogoURL != "" {
		w.LogoURL = req.LogoURL
	}
	if req.PreferredModel != nil {
		pref := *req.PreferredModel
		if pref != "" {
			// Only accept a preferred model when the admin has opened model
			// choice to customers and the chosen model is in the enabled set.
			if !s.PlatformConfig.AICustomerChoice() {
				return apiErr(c, http.StatusForbidden, "model choice is not enabled for this platform")
			}
			if !s.PlatformConfig.IsModelEnabled(pref) {
				return apiErr(c, http.StatusBadRequest, "model is not available")
			}
		}
		w.PreferredModel = pref
	}
	defaultVoiceChanged := false
	if req.VoiceProfileID != nil {
		defaultVoiceChanged = w.VoiceProfileID != *req.VoiceProfileID
		w.VoiceProfileID = *req.VoiceProfileID
	}
	// The address goes first: when it is refused, nothing of the request is
	// saved.
	if req.Slug != "" && req.Slug != w.Slug {
		if s.Services == nil || s.Services.Auth == nil {
			return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
		}
		if err := s.Services.Auth.ChangeAddress(c.Request().Context(), w.ID, req.Slug); err != nil {
			return addressRefused(c, err)
		}
		w.Slug = req.Slug
	}
	if err := s.AuthStore.UpdateWorkspace(c.Request().Context(), w); err != nil {
		return serverErr(c, fmt.Errorf("update workspace: %w", err))
	}
	// The workspace's default voice governs every point that binds none of
	// its own, so every stream of its on-push projects is rechecked.
	if defaultVoiceChanged && s.convergence != nil && s.ContentStore != nil && s.ConvergenceRunStore != nil {
		s.convergence.markWorkspaceStreams(context.WithoutCancel(c.Request().Context()), w.ID, "workspace default voice")
	}
	// Enrich with the calling user's role so the frontend stays consistent.
	if userID, ok := c.Get("user_id").(string); ok && userID != "" {
		if m, mErr := s.AuthStore.GetMembership(c.Request().Context(), w.ID, userID); mErr == nil {
			w.Role = m.Role
		}
	}
	return c.JSON(http.StatusOK, w)
}

func (s *Server) HandleDeleteWorkspace(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}

	// Verify the calling user has owner role.
	if err := s.requireRole(c, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageProject); err != nil {
		return err
	}

	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}
	if w.Type == platauth.WorkspaceTypePersonal {
		return apiErr(c, http.StatusForbidden, "cannot delete personal workspace")
	}
	if err := s.AuthStore.DeleteWorkspace(c.Request().Context(), w.ID); err != nil {
		return serverErr(c, err)
	}
	// The workspace's projects stay in the store, so their bundles would
	// stay on the public delivery bucket too (delivery.go).
	s.requestWorkspaceRevoke(c, w.ID, "workspace deleted")
	return c.NoContent(http.StatusNoContent)
}

// memberUser names the person behind a membership. It carries no email address,
// because every reader of the workspace may list its members. Name is always
// sent, and is empty for an account with no name to show.
type memberUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) memberUser(ctx context.Context, userID string) memberUser {
	return memberUser{ID: userID, Name: s.personName(ctx, userID)}
}

// workspaceMember is a membership with the name of the person who holds it.
type workspaceMember struct {
	*platauth.Membership
	User memberUser `json:"user"`
}

func (s *Server) HandleListMembers(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}
	members, err := s.AuthStore.ListMembers(c.Request().Context(), w.ID)
	if err != nil {
		return serverErr(c, err)
	}
	named := make([]workspaceMember, 0, len(members))
	for _, m := range members {
		named = append(named, workspaceMember{Membership: m, User: s.memberUser(c.Request().Context(), m.UserID)})
	}
	return c.JSON(http.StatusOK, named)
}

func (s *Server) HandleAddMember(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}

	var req MemberRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}

	// Members are free and uncapped on every plan: the people most worth having
	// in the system notice what no rule caught (the country manager, the brand
	// owner, the support lead). A plan has a number of editors, and of the
	// workspace roles only an owner's and an admin's make somebody one.

	role := platauth.Role(req.Role)
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	if err := s.requireRoleToGive(c, may, role); err != nil {
		return err
	}
	release, err := s.guardMember(c, req.UserID, role)
	if err != nil {
		return err
	}
	defer release()
	ctx, audit := s.stageAudit(ctx, c, auditEvent{
		Type:         platev.EventMemberAdded,
		WorkspaceID:  w.ID,
		ResourceType: "workspace_member",
		ResourceID:   req.UserID,
		Data:         map[string]string{"role": string(role), "scope": "workspace"},
	})
	err = s.AuthStore.AddMember(ctx, w.ID, req.UserID, role)
	audit.done(err)
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}
	return c.JSON(http.StatusCreated, map[string]string{"status": "added"})
}

func (s *Server) HandleUpdateMemberRole(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}

	var req RoleUpdateRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}

	role := platauth.Role(req.Role)
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	if err := s.requireRoleToGive(c, may, role); err != nil {
		return err
	}
	if err := s.requireMemberToChange(c, may, w.ID, c.Param("uid")); err != nil {
		return err
	}
	release, err := s.guardMember(c, c.Param("uid"), role)
	if err != nil {
		return err
	}
	defer release()
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRoleChanged,
		WorkspaceID:  w.ID,
		ResourceType: "workspace_member",
		ResourceID:   c.Param("uid"),
		After:        map[string]string{"role": string(role), "scope": "workspace"},
	})
	err = s.AuthStore.UpdateRole(ctx, w.ID, c.Param("uid"), role, may)
	audit.done(err)
	if memberChangeRefused(c, err) {
		return nil
	}
	if noSuch(err) {
		return notFoundOr(c, err, "membership")
	}
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) HandleRemoveMember(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	w, err := s.requestWorkspace(c)
	if err != nil {
		return err
	}
	may, err := s.rolesWithinCaller(c)
	if err != nil {
		return err
	}
	if err := s.requireMemberToChange(c, may, w.ID, c.Param("uid")); err != nil {
		return err
	}
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRemoved,
		WorkspaceID:  w.ID,
		ResourceType: "workspace_member",
		ResourceID:   c.Param("uid"),
		Data:         map[string]string{"scope": "workspace"},
	})
	err = s.AuthStore.RemoveMember(ctx, w.ID, c.Param("uid"), may)
	audit.done(err)
	if memberChangeRefused(c, err) {
		return nil
	}
	if err != nil {
		return notFoundOr(c, err, "membership")
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleListWorkspaceProjects lists projects in a workspace, filtered by
// workspace_id. The default response is a summary view: each project carries
// precomputed aggregates (item_count, block_count, word_count, stream_count)
// and an empty items[]. The dashboard cards and stats bar render from the
// aggregates, so the list never ships every file row of every project.
// `?view=full` returns the embedded per-item array (block and word counts
// per file) for callers that need it. The list names the projects whose content
// the caller may view, as their role, their project memberships and an API
// token's scopes allow.
func (s *Server) HandleListWorkspaceProjects(c *echo.Context) error {
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	fullView := c.QueryParam("view") == "full"
	ctx := c.Request().Context()
	listed, err := s.Services.Project.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return serverErr(c, err)
	}
	projects, err := s.projectsInView(c, listed)
	if err != nil {
		return err
	}
	result := make([]*ProjectInfoResponse, 0, len(projects))
	for _, p := range projects {
		info := projectToInfoResponse(p)
		if s.ContentStore != nil {
			stream := streamParamWithProject(c, p)
			// Fail-soft: a broken item must not blank the whole dashboard.
			if fullView {
				if items, _, err := editorBuildProjectItems(ctx, s.ContentStore, p.ID, stream); err == nil {
					info.Items = items
					info.ItemCount = len(items)
					for _, it := range items {
						info.BlockCount += it.BlockCount
						info.WordCount += it.WordCount
					}
				}
			} else if agg, err := editorBuildProjectSummary(ctx, s.ContentStore, p.ID, stream); err == nil {
				info.ItemCount, info.BlockCount, info.WordCount = agg.itemCount, agg.blockCount, agg.wordCount
			}
			if streams, err := s.ContentStore.ListStreams(ctx, p.ID, false); err == nil {
				info.StreamCount = len(streams)
			}
		}
		result = append(result, info)
	}
	return c.JSON(http.StatusOK, result)
}

// ProjectRequest is the request body for creating a project in a workspace.
// The workspace is the route's, not the body's.
type ProjectRequest struct {
	// ID is the project's own id when the connecting recipe carries one
	// (`id:` in kapi.yaml, as `kapi init` mints). The project keeps it, so it
	// is named the same way locally and here, and a second clone connecting
	// with the same id is answered with the project this workspace already
	// holds. An id held by a project outside the workspace is refused.
	ID string `json:"id,omitempty"`
	// ContextKey is the key the connecting checkout records its context
	// under (KapiProject.Identity): its id, or its name when the recipe has
	// no id. Empty mints one. A key and an id that name two identities are
	// refused.
	ContextKey            string   `json:"context_key,omitempty"`
	Name                  string   `json:"name"`
	DefaultSourceLanguage string   `json:"default_source_language"`
	TargetLanguages       []string `json:"target_languages"`
}

// checkCreateKey checks the identity a create names: a project id the
// recipe minted, and the context key its checkout records under. When both
// are given, the id is the key.
func checkCreateKey(id, key string) error {
	if err := coreproj.ValidateID(id); err != nil {
		return err
	}
	if err := store.ValidateContextKey(key); err != nil {
		return err
	}
	if id != "" && key != "" && key != id {
		return fmt.Errorf("context key %q and project id %q name two identities", key, id)
	}
	return nil
}

// HandleCreateWorkspaceProject creates a project in a workspace.
//
// Any workspace member may create a project. Changing or deleting one needs
// PermManageProject (HandleUpdateEditorProject, HandleDeleteEditorProject,
// HandlePermanentlyDeleteProject), which a member holds only on a project
// they made, and there only with an editor's seat (addProjectCreatorMembership). A
// new project is empty, so an
// unwanted one costs only an archive; a project others' work hangs off is
// not theirs to rename or remove.
//
// WorkspaceAccessMiddleware has already refused a non-member, and
// requireRole refuses a caller whose workspace role never resolved. The
// permission check covers API tokens, which authenticate as their owner: a
// token minted to read or translate creates no projects. PermManageFiles
// means "may put content into this workspace"; every workspace role holds
// it, and no read, translate or review scope does.
func (s *Server) HandleCreateWorkspaceProject(c *echo.Context) error {
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}

	if err := s.requireRole(c, projectCreators...); err != nil {
		return err
	}
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	var req ProjectRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if err := checkCreateKey(req.ID, req.ContextKey); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	locales := make([]model.LocaleID, len(req.TargetLanguages))
	for i, l := range req.TargetLanguages {
		locales[i] = model.LocaleID(l)
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	// A project already here under the id sent is the one connecting: a
	// second clone of a recipe this workspace knows. It is answered with the
	// existing project, before the abuse cap, which counts projects made.
	if req.ID != "" {
		existing, err := s.Services.Project.GetProject(ctx, req.ID)
		if err != nil && !noSuch(err) {
			return serverErr(c, err)
		}
		if err == nil {
			if existing.WorkspaceID != workspaceID {
				return apiErr(c, http.StatusConflict, "a project with this id already exists outside this workspace")
			}
			return c.JSON(http.StatusOK, existing)
		}
	}

	plan, _ := c.Get("workspace_plan").(string)
	limitErr := s.projectLimit(ctx, workspaceID, plan)
	if limit, ok := errors.AsType[*projectLimitError](limitErr); ok {
		return apiErr(c, http.StatusForbidden, "project_limit_reached", map[string]any{
			"current": limit.Current,
			"limit":   limit.Limit,
		})
	}
	if limitErr != nil {
		return serverErr(c, limitErr)
	}

	p := &store.Project{
		ID:                    req.ID,
		ContextKey:            req.ContextKey,
		Name:                  req.Name,
		DefaultSourceLanguage: model.LocaleID(req.DefaultSourceLanguage),
		TargetLanguages:       locales,
		WorkspaceID:           workspaceID,
	}
	userID, _ := c.Get("user_id").(string)
	if err := s.createProject(ctx, userID, p); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, p)
}

// equipProject gives p what every project gets beside its content: the default
// collection and, in a workspace, the person who created or claimed it as a
// review-capable member, so governed review has someone to assign to. A part
// that is there already is left as it is, so a caller may run it again. The
// error names the parts that failed.
func (s *Server) equipProject(ctx context.Context, userID string, p *store.Project) error {
	var collection error
	if s.ContentStore != nil {
		collection = EnsureDefaultCollection(ctx, s.ContentStore, p.ID)
	}
	return errors.Join(collection, s.addProjectCreatorMembership(ctx, p.WorkspaceID, p.ID, userID))
}

// projectLimitError refuses another project in a workspace at its cap.
type projectLimitError struct{ Current, Limit int }

func (e *projectLimitError) Error() string {
	return fmt.Sprintf("the workspace has %d projects and its limit is %d", e.Current, e.Limit)
}

// projectLimit is a *projectLimitError when the workspace holds as many
// projects as its plan's abuse cap allows, and nil otherwise.
//
// A project is a container, not value: customers split and merge them for
// tooling reasons, so metering one only made them contort their structure to
// fit the bill. What a plan bounds is the scope of the context (markets and
// brands) and how many editors change it.
//
// What survives is an abuse guard on Free, which is a different argument: a
// workspace with no payment instrument can be created by script, and each one
// holds storage. It is deliberately not a plan limit. See
// billing.FreeProjectAbuseCap.
func (s *Server) projectLimit(ctx context.Context, workspaceID, plan string) error {
	limit := billing.ProjectAbuseCap(billing.Plan(plan))
	if limit <= 0 {
		return nil
	}
	held, err := s.Services.Project.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil || len(held) < limit {
		return nil
	}
	return &projectLimitError{Current: len(held), Limit: limit}
}

// projectCreators are the workspace roles that may create a project. The
// permission is asked for beside the role.
var projectCreators = []platauth.Role{platauth.RoleOwner, platauth.RoleAdmin, platauth.RoleMember}

// createProjectAs creates p for a caller off the REST routes, whose
// permission is already judged: it holds the caller to the roles and the cap
// HandleCreateWorkspaceProject holds a request to. With no auth store it only
// creates.
func (s *Server) createProjectAs(ctx context.Context, userID string, p *store.Project) error {
	if s.AuthStore != nil {
		m, err := s.AuthStore.GetMembership(ctx, p.WorkspaceID, userID)
		if err != nil && !noSuch(err) {
			return fmt.Errorf("read the membership: %w", err)
		}
		if err != nil || m == nil {
			return principal.ErrNoMember
		}
		if !slices.Contains(projectCreators, m.Role) {
			return principal.ErrNotPermitted
		}
		w, err := s.AuthStore.GetWorkspace(ctx, p.WorkspaceID)
		if err != nil {
			return fmt.Errorf("read the workspace: %w", err)
		}
		if err := s.projectLimit(ctx, p.WorkspaceID, w.Plan); err != nil {
			return err
		}
	}
	return s.createProject(ctx, userID, p)
}

// createProject creates p in its workspace with what every new project gets
// (equipProject). A part that fails is logged and never blocks the creation.
func (s *Server) createProject(ctx context.Context, userID string, p *store.Project) error {
	if err := s.Services.Project.CreateProject(ctx, p); err != nil {
		return err
	}
	if err := s.equipProject(ctx, userID, p); err != nil {
		slog.WarnContext(ctx, "a new project lacks a part", "project", p.ID, "error", err)
	}
	props := analytics.Props(p.WorkspaceID, p.ID)
	props["source_language"] = string(p.DefaultSourceLanguage)
	props["target_count"] = len(p.TargetLanguages)
	s.trackPersonEvent(ctx, userID, analytics.EventProjectCreated, props)
	return nil
}
