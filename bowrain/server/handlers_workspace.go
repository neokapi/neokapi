package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/auth"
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
	Description         *string                    `json:"description,omitempty"`
	LogoURL             string                     `json:"logo_url,omitempty"`
	DashboardVisibility string                     `json:"dashboard_visibility,omitempty"`
	PulseTermSources    *platauth.PulseTermSources `json:"pulse_term_sources,omitempty"`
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
			return serverErr(c, err)
		}
		w.Role = platauth.RoleOwner
	} else {
		if err := s.AuthStore.CreateWorkspace(ctx, w); err != nil {
			return serverErr(c, err)
		}
	}

	// Every new workspace receives its one-time trial credit grant (idempotent,
	// once per workspace, ever): the AI credits it lives on until it converts
	// to a paid plan with a monthly allowance.
	billing.EnsureTrialGrant(ctx, s.BillingStore, w.ID)

	// Set up the trial for new workspaces using the ctrl-managed new-workspace
	// defaults (plan + trial length), so an admin can change them without a
	// redeploy. Falls back to the product defaults (Pro, 14 days) when unset.
	// The trial grants plan FEATURES only; its credits are the grant above.
	var planSyncer billing.WorkspacePlanSyncer
	if s.AuthStore != nil {
		planSyncer = s.planSyncer()
	}
	billing.SetupTrialWith(ctx, s.BillingStore, w.ID,
		billing.Plan(s.PlatformConfig.DefaultPlan()), s.PlatformConfig.TrialDays(), planSyncer)

	// The trial is local and card-free, so it never surfaces as a Stripe
	// webhook. This call site is where trial_started is known (epic 018).
	if s.BillingStore != nil {
		props := analytics.Props(w.ID, "")
		props["plan"] = s.PlatformConfig.DefaultPlan()
		props["trial_days"] = s.PlatformConfig.TrialDays()
		s.trackEvent(userID, analytics.EventTrialStarted, props)
	}

	// Re-read workspace to reflect synced plan in the response.
	if updated, err := s.AuthStore.GetWorkspace(ctx, w.ID); err == nil {
		w = updated
	}
	w.Role = platauth.RoleOwner

	return c.JSON(http.StatusCreated, w)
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
	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	// Enrich with the current user's role if available.
	if userID, ok := c.Get("user_id").(string); ok && userID != "" {
		if m, err := s.AuthStore.GetMembership(c.Request().Context(), w.ID, userID); err == nil {
			w.Role = m.Role
		}
	}
	return c.JSON(http.StatusOK, workspaceWithFeatures{
		Workspace: w,
		Features:  s.resolveWorkspaceFeatures(c, w.Plan),
	})
}

// workspaceWithFeatures augments a workspace response with the caller's resolved
// feature entitlements, so the web app can gate UI (e.g. the @bravo surface) on
// the same source of truth the server enforces with PlanGuard. Embedding the
// workspace pointer keeps every existing field in the JSON and just adds
// "features".
type workspaceWithFeatures struct {
	*platauth.Workspace
	Features map[string]bool `json:"features"`
}

// resolveWorkspaceFeatures computes the caller's effective entitlements for the
// workspace, honoring the per-workspace overrides loaded onto the context by
// FeatureOverridesMiddleware. Only client-gated features are surfaced.
func (s *Server) resolveWorkspaceFeatures(c *echo.Context, plan string) map[string]bool {
	overrides := billing.OverridesFromContext(c)
	p := billing.Plan(plan)
	surfaced := []billing.Feature{billing.FeatureBravo}
	features := make(map[string]bool, len(surfaced))
	for _, f := range surfaced {
		features[string(f)] = billing.HasFeature(p, f, overrides)
	}
	return features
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
	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}

	if req.Name != "" {
		w.Name = req.Name
	}
	oldSlug := w.Slug
	slugChanged := req.Slug != "" && req.Slug != oldSlug
	if slugChanged {
		ctx := c.Request().Context()
		if err := platauth.ValidateWorkspaceSlug(req.Slug); err != nil {
			return apiErr(c, http.StatusBadRequest, err.Error())
		}
		if existing, err := s.AuthStore.GetWorkspaceBySlug(ctx, req.Slug); err == nil && existing.ID != w.ID {
			return apiErr(c, http.StatusConflict, "slug is already in use")
		}
		if _, _, reserved, err := s.AuthStore.IsSlugReserved(ctx, req.Slug); err != nil {
			return serverErr(c, fmt.Errorf("check reserved slug: %w", err))
		} else if reserved {
			return apiErr(c, http.StatusConflict, "slug is reserved from a recent rename")
		}
		w.Slug = req.Slug
	}
	if req.Description != nil {
		w.Description = *req.Description
	}
	if req.LogoURL != "" {
		w.LogoURL = req.LogoURL
	}
	if req.DashboardVisibility != "" {
		if platauth.ValidDashboardVisibility[platauth.DashboardVisibility(req.DashboardVisibility)] {
			newVis := platauth.DashboardVisibility(req.DashboardVisibility)
			if w.Type == platauth.WorkspaceTypePersonal && newVis != platauth.DashboardPrivate {
				return apiErr(c, http.StatusForbidden, "personal workspaces cannot be exposed publicly")
			}
			w.DashboardVisibility = newVis
			// Auto-generate an access key when switching to unlisted (if none exists).
			if newVis == platauth.DashboardUnlisted && w.PulseAccessKey == "" {
				b := make([]byte, 16)
				if _, err := rand.Read(b); err != nil {
					return serverErr(c, fmt.Errorf("generate access key: %w", err))
				}
				w.PulseAccessKey = hex.EncodeToString(b)
			}
		}
	}
	if req.PulseTermSources != nil {
		w.PulseTermSources = *req.PulseTermSources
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
	if err := s.AuthStore.UpdateWorkspace(c.Request().Context(), w); err != nil {
		return serverErr(c, fmt.Errorf("update workspace: %w", err))
	}
	// The workspace's default voice governs every point that binds none of
	// its own, so every stream of its on-push projects is rechecked.
	if defaultVoiceChanged && s.convergence != nil && s.ContentStore != nil && s.ConvergenceRunStore != nil {
		s.convergence.markWorkspaceStreams(context.WithoutCancel(c.Request().Context()), w.ID, "workspace default voice")
	}
	// Reserve the old slug for the configured grace period so it cannot be
	// reused for impersonation. A reservation failure leaves the rename in
	// place and is logged; PurgeExpiredSlugReservations removes stale entries.
	if slugChanged {
		until := time.Now().UTC().Add(auth.SlugReservationWindow)
		if err := s.AuthStore.ReserveSlug(c.Request().Context(), w.ID, oldSlug, until); err != nil {
			slog.WarnContext(c.Request().Context(), "reserve old workspace slug", "workspace_id", w.ID, "old_slug", oldSlug, "error", err)
		}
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

	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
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

func (s *Server) HandleListMembers(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	members, err := s.AuthStore.ListMembers(c.Request().Context(), w.ID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, members)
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
	w, err := s.AuthStore.GetWorkspaceBySlug(ctx, c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}

	// No seat cap. Members are free and uncapped on every plan: the people most
	// worth having in the system notice what no rule caught (the country
	// manager, the brand owner, the support lead), and a seat cap is a
	// standing reason not to invite them. What a plan meters is custody, which
	// is checked where a membership becomes custodial (HandleAddProjectMember).

	role := platauth.Role(req.Role)
	if err := s.requireOwnerToGrantOwner(c, role); err != nil {
		return err
	}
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
		return apiErr(c, http.StatusBadRequest, err.Error())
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

	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}

	role := platauth.Role(req.Role)
	if err := s.requireOwnerToGrantOwner(c, role); err != nil {
		return err
	}
	if err := s.requireOwnerToChangeMember(c, w.ID, c.Param("uid")); err != nil {
		return err
	}
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRoleChanged,
		WorkspaceID:  w.ID,
		ResourceType: "workspace_member",
		ResourceID:   c.Param("uid"),
		After:        map[string]string{"role": string(role), "scope": "workspace"},
	})
	err = s.AuthStore.UpdateRole(ctx, w.ID, c.Param("uid"), role, callerIsOwner(c))
	audit.done(err)
	if memberChangeRefused(c, err) {
		return nil
	}
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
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
	w, err := s.AuthStore.GetWorkspaceBySlug(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	if err := s.requireOwnerToChangeMember(c, w.ID, c.Param("uid")); err != nil {
		return err
	}
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventMemberRemoved,
		WorkspaceID:  w.ID,
		ResourceType: "workspace_member",
		ResourceID:   c.Param("uid"),
		Data:         map[string]string{"scope": "workspace"},
	})
	err = s.AuthStore.RemoveMember(ctx, w.ID, c.Param("uid"), callerIsOwner(c))
	audit.done(err)
	if memberChangeRefused(c, err) {
		return nil
	}
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleListWorkspaceProjects lists projects in a workspace, filtered by
// workspace_id. The default response is a summary view: each project carries
// precomputed aggregates (item_count, block_count, word_count, stream_count)
// and an empty items[]. The dashboard cards and stats bar render from the
// aggregates, so the list never ships every file row of every project.
// `?view=full` returns the embedded per-item array (block and word counts
// per file) for callers that need it. A request with an API token lists only
// the projects its scopes reach.
func (s *Server) HandleListWorkspaceProjects(c *echo.Context) error {
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	fullView := c.QueryParam("view") == "full"
	ctx := c.Request().Context()
	projects, err := s.Services.Project.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return serverErr(c, err)
	}
	result := make([]*ProjectInfoResponse, 0)
	scopes, _ := c.Get("api_token_scopes").(string)
	for _, p := range projects {
		if scopes != "" && !scopesReach(scopes, p.ID) {
			continue
		}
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

// scopesReach reports whether a token's scopes grant anything on a project.
// Scopes that do not parse reach nothing.
func scopesReach(scopes, projectID string) bool {
	at, err := platauth.ParseScopesAt(scopes, projectID)
	return err == nil && (at.IsFullAccess || at.Permissions != 0)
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
// they made (addProjectCreatorMembership). A new project is empty, so an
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
		if existing, err := s.Services.Project.GetProject(ctx, req.ID); err == nil {
			if existing.WorkspaceID != workspaceID {
				return apiErr(c, http.StatusConflict, "a project with this id already exists outside this workspace")
			}
			return c.JSON(http.StatusOK, existing)
		}
	}

	plan, _ := c.Get("workspace_plan").(string)
	if err := s.projectLimit(ctx, workspaceID, plan); err != nil {
		limit, _ := errors.AsType[*projectLimitError](err)
		return apiErr(c, http.StatusForbidden, "project_limit_reached", map[string]any{
			"current": limit.Current,
			"limit":   limit.Limit,
		})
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

// projectLimitError refuses another project in a workspace at its cap.
type projectLimitError struct{ Current, Limit int }

func (e *projectLimitError) Error() string {
	return fmt.Sprintf("the workspace holds %d projects and its limit is %d", e.Current, e.Limit)
}

// projectLimit is a *projectLimitError when the workspace holds as many
// projects as its plan's abuse cap allows, and nil otherwise.
//
// A project is a container, not value: customers split and merge them for
// tooling reasons, so metering one only made them contort their structure to
// fit the bill. What a plan bounds is the scope of custody (markets and
// brands) and how many custodians hold it.
//
// What survives is an abuse guard on Free, which is a different argument: a
// workspace with no payment instrument can be created by script, and each one
// holds storage. It is deliberately not a plan limit and appears on no
// pricing surface. See billing.ProjectAbuseCap.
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

// createProject creates p in its workspace with what every new project gets:
// the creator as a review-capable member, so governed review has someone to
// assign to, the default collection and the main stream. Those three are
// best-effort and never block creation.
func (s *Server) createProject(ctx context.Context, userID string, p *store.Project) error {
	if err := s.Services.Project.CreateProject(ctx, p); err != nil {
		return err
	}
	if userID != "" {
		s.addProjectCreatorMembership(ctx, p.WorkspaceID, p.ID, userID)
	}
	if s.ContentStore != nil {
		_ = EnsureDefaultCollection(ctx, s.ContentStore, p.ID)
		_ = EnsureMainStream(ctx, s.ContentStore, p.ID)
	}
	props := analytics.Props(p.WorkspaceID, p.ID)
	props["source_language"] = string(p.DefaultSourceLanguage)
	props["target_count"] = len(p.TargetLanguages)
	s.trackEvent(userID, analytics.EventProjectCreated, props)
	return nil
}
