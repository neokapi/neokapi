package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// forgeUnreachable answers a failed call to the forge with the part the setup
// wizard can act on — that GitHub, not this server, is what did not answer —
// and keeps GitHub's own reply out of the response.
//
// That reply is worth keeping out. RepoTreePaths returns up to four kilobytes
// of whatever GitHub sent, and the installation-token exchange that precedes it
// fails with its own text; neither was written for the person filling in the
// wizard, and neither is something they can do anything about. What they can
// act on is that the App cannot read that repository, which is what this says.
// The cause stays in the log, against the request's reference.
func (s *Server) forgeUnreachable(c *echo.Context, op string, err error) error {
	slog.ErrorContext(c.Request().Context(), "forge call failed",
		"op", op, "reference", requestID(c), "error", err)
	return apiErr(c, http.StatusBadGateway,
		"the forge did not answer; check the App installation still has access to that repository")
}

// The GitHub App post-install setup surface: after someone installs the app,
// GitHub redirects them to the web app's setup page with the installation id;
// these endpoints let that page list the repositories the installation covers
// (annotated with existing bindings) and bind a repository to a project —
// which is creating an `auth: app` forge connector through the same
// persistence path as the generic connectors API.

// InstallationRepoInfo is one repository of an installation, annotated with
// its existing binding when a forge connector already tracks it.
type InstallationRepoInfo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	ConnectorID   string `json:"connector_id,omitempty"`
	ProjectID     string `json:"project_id,omitempty"`
}

// BindInstallationRepoRequest binds one repository of an installation to a
// project.
type BindInstallationRepoRequest struct {
	Repository string `json:"repository"` // owner/name, as listed
	ProjectID  string `json:"project_id"`
	Branch     string `json:"branch,omitempty"`   // default: the repo's default branch
	Patterns   string `json:"patterns,omitempty"` // comma-separated content globs
	Name       string `json:"name,omitempty"`     // display name; default: the repo name
	// Converge sets the project's policy for a push: "on-push" starts a
	// convergence run after each push is imported, "manual" imports only and
	// leaves runs to a person. Empty keeps the project's current policy.
	Converge string `json:"converge,omitempty"`
}

// setupStateTTL bounds the signed state carried through the GitHub App install
// redirect. It has to outlast a person reading GitHub's permission screen and
// choosing repositories, so it is generous by the standards of an auth state —
// and still nothing like a session.
const setupStateTTL = 30 * time.Minute

// requireInstallationOwner resolves the :installationID path parameter and
// proves the installation belongs to the workspace the request is scoped to.
//
// The id proves nothing on its own: GitHub assigns installations sequential
// integers and shows them in its own URLs, and the app JWT behind s.GitHubApp
// can mint an access token for ANY installation of the app — on a shared
// instance, every customer's. So the ownership record is consulted first, and
// it is the only thing that grants: an installation this workspace has not
// claimed is answered 404, the same answer an unknown id gets, so the endpoints
// never confirm which installation ids exist (anti-enumeration, matching the
// cross-tenant guard in ProjectAccessMiddleware).
//
// Fails closed when the store or the workspace context is missing, and on a
// store error — a transient database fault must never reopen the gate.
//
// Like the permission gates, this WRITES the response and returns
// errAccessDenied: apiErr returns nil on success, so a caller checking
// `if err != nil` on the written response alone would fall through and proceed.
func (s *Server) requireInstallationOwner(c *echo.Context) (int64, error) {
	instID, err := strconv.ParseInt(c.Param("installationID"), 10, 64)
	if err != nil {
		_ = apiErr(c, http.StatusBadRequest, "installation id must be numeric")
		return 0, errAccessDenied
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	if s.ForgeInstallationStore == nil || wsID == "" {
		_ = apiErr(c, http.StatusNotFound, "installation not found")
		return 0, errAccessDenied
	}
	owned, err := s.ForgeInstallationStore.OwnedBy(ctx, instID, wsID)
	if err != nil {
		slog.WarnContext(ctx, "installation ownership lookup failed; denying",
			"installation", instID, "path", c.Path(), "error", err)
		_ = apiErr(c, http.StatusNotFound, "installation not found")
		return 0, errAccessDenied
	}
	if !owned {
		s.emitAudit(c, auditEvent{
			Type:         platev.EventAuthzDenied,
			ResourceType: "github_installation",
			ResourceID:   strconv.FormatInt(instID, 10),
			Effect:       "deny",
			Data: map[string]string{
				"reason": "cross_workspace_installation",
				"path":   c.Path(),
			},
		})
		_ = apiErr(c, http.StatusNotFound, "installation not found")
		return 0, errAccessDenied
	}
	return instID, nil
}

// requireOnProject checks a permission against the caller's rights on a
// project named in a request body: the route's own context must hold it (which
// covers a narrowed API token), and so must the caller's membership on that
// project, resolved as ProjectAccessMiddleware resolves it.
func (s *Server) requireOnProject(c *echo.Context, proj *platstore.Project, perm platauth.Permission) error {
	if err := s.requirePermission(c, perm); err != nil {
		return err
	}
	if s.AuthStore == nil {
		return nil
	}
	userID, _ := c.Get("user_id").(string)
	role, _ := c.Get("workspace_role").(platauth.Role)
	if !s.projectPermissionsFor(c.Request().Context(), proj, userID, role).Has(perm) {
		s.emitAuthzDenied(c, perm, "insufficient_project_permissions")
		return deny(c, "insufficient project permissions")
	}
	return nil
}

// githubSignInRedirect is where GitHub returns a person after the app's
// sign-in: the web app's setup page, which posts the code back.
func (s *Server) githubSignInRedirect() string {
	return strings.TrimSuffix(s.Config.AppPublicURL, "/") + "/github/setup"
}

// HandleGitHubSignInURL answers the GitHub page where the caller authorizes
// the app: GET /:ws/github/sign-in-url. The state it carries names the
// workspace, so the code GitHub returns can only be spent there.
func (s *Server) HandleGitHubSignInURL(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	if s.GitHubApp == nil || !s.GitHubApp.UserSignInEnabled() || s.Config.AppPublicURL == "" {
		return apiErr(c, http.StatusServiceUnavailable, "this server cannot connect GitHub installations: the GitHub App sign-in is not configured")
	}
	state, err := platauth.GenerateSetupState(wsID, s.Config.JWTSecret, setupStateTTL)
	if err != nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	u, err := s.GitHubApp.UserSignInURL(s.githubSignInRedirect(), state)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, fmt.Errorf("github sign-in url: %w", err))
	}
	return c.JSON(http.StatusOK, map[string]any{"url": u})
}

// GitHubSignInRequest carries what GitHub returned to the setup page.
type GitHubSignInRequest struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

// HandleGitHubSignIn connects to the workspace every installation of the app
// that the signed-in GitHub user administers: POST /:ws/github/sign-in.
//
// It is the one endpoint that may establish ownership. The state proves the
// request belongs to this workspace's own sign-in; the code proves who the
// person is on GitHub, and GitHub answers which installations they administer
// (their own account, or an organization they own). An installation id from
// the browser counts for nothing. First connection wins: an installation
// another workspace already holds stays there and is reported as such.
func (s *Server) HandleGitHubSignIn(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ForgeInstallationStore == nil || s.GitHubApp == nil || !s.GitHubApp.UserSignInEnabled() {
		return apiErr(c, http.StatusServiceUnavailable, "this server cannot connect GitHub installations: the GitHub App sign-in is not configured")
	}
	var req GitHubSignInRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	wsID, _ := c.Get("workspace_id").(string)
	stateWS, err := platauth.ValidateSetupState(req.State, s.Config.JWTSecret)
	if err != nil || wsID == "" || stateWS != wsID || req.Code == "" {
		s.emitAudit(c, auditEvent{
			Type:         platev.EventAuthzDenied,
			ResourceType: "github_installation",
			Effect:       "deny",
			Data:         map[string]string{"reason": "github_sign_in_state_not_valid_for_workspace", "path": c.Path()},
		})
		return apiErr(c, http.StatusForbidden, "the GitHub sign-in link is no longer valid; start again")
	}

	ctx := c.Request().Context()
	res, err := s.GitHubApp.AdministeredInstallations(ctx, req.Code, s.githubSignInRedirect())
	if err != nil {
		slog.WarnContext(ctx, "github sign-in failed", "error", err)
		return apiErr(c, http.StatusBadGateway, "GitHub did not confirm the sign-in; start again")
	}

	type connected struct {
		InstallationID int64  `json:"installation_id"`
		Account        string `json:"account"`
	}
	type notConnected struct {
		InstallationID int64  `json:"installation_id"`
		Account        string `json:"account"`
		Reason         string `json:"reason"` // not_owner | membership_unreadable
	}
	login := res.Login
	out := struct {
		GitHubLogin   string         `json:"github_login"`
		Connected     []connected    `json:"connected"`
		HeldElsewhere []string       `json:"held_elsewhere"`
		NotConnected  []notConnected `json:"not_connected"`
	}{GitHubLogin: login, Connected: []connected{}, HeldElsewhere: []string{}, NotConnected: []notConnected{}}
	for _, n := range res.NotAdministered {
		out.NotConnected = append(out.NotConnected, notConnected{InstallationID: n.ID, Account: n.Account, Reason: n.Reason})
	}
	for _, inst := range res.Administered {
		_, err := s.ForgeInstallationStore.Claim(ctx, inst.ID, wsID)
		if errors.Is(err, bstore.ErrForgeInstallationClaimed) {
			out.HeldElsewhere = append(out.HeldElsewhere, inst.Account)
			continue
		}
		if err != nil {
			return serverErr(c, err)
		}
		if err := s.ForgeInstallationStore.Record(ctx, inst.ID, inst.Account); err != nil {
			slog.WarnContext(ctx, "github sign-in: record installation account", "installation", inst.ID, "error", err)
		}
		s.emitAudit(c, auditEvent{
			Type:         platev.EventForgeInstallationConnected,
			ResourceType: "github_installation",
			ResourceID:   strconv.FormatInt(inst.ID, 10),
			Effect:       "allow",
			Data:         map[string]string{"reason": "github_admin_sign_in", "github_login": login, "account": inst.Account},
		})
		out.Connected = append(out.Connected, connected{InstallationID: inst.ID, Account: inst.Account})
	}
	return c.JSON(http.StatusOK, out)
}

// HandleListInstallationRepos returns the repositories a GitHub App
// installation covers: GET /:ws/github/installations/:installationID/repositories.
func (s *Server) HandleListInstallationRepos(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	instID, err := s.requireInstallationOwner(c)
	if err != nil {
		return err
	}
	if s.GitHubApp == nil {
		return apiErr(c, http.StatusServiceUnavailable, "the server has no GitHub App configured")
	}

	repos, err := s.GitHubApp.ListInstallationRepos(c.Request().Context(), instID)
	if err != nil {
		return s.forgeUnreachable(c, "list installation repos", err)
	}

	// Annotate with existing bindings so the setup page shows what is already
	// connected instead of offering a duplicate.
	bound := map[string]bstore.ConnectorConfig{}
	if s.ConnectorConfigStore != nil {
		wsID, _ := c.Get("workspace_id").(string)
		configs, err := s.ConnectorConfigStore.List(c.Request().Context(), wsID)
		if err == nil {
			for _, cfg := range configs {
				if cfg.Type != "forge" {
					continue
				}
				if repo, err := forge.ParseRepo(cfg.Config["repo"]); err == nil {
					bound[strings.ToLower(repo.Path)] = cfg
				}
			}
		}
	}

	out := make([]InstallationRepoInfo, 0, len(repos))
	for _, r := range repos {
		info := InstallationRepoInfo{
			FullName:      r.FullName,
			DefaultBranch: r.DefaultBranch,
			Private:       r.Private,
		}
		if cfg, ok := bound[strings.ToLower(r.FullName)]; ok {
			info.ConnectorID = cfg.ID
			info.ProjectID = cfg.Config["project_id"]
		}
		out = append(out, info)
	}
	return c.JSON(http.StatusOK, out)
}

// HandleDetectInstallationRepo inspects one repository of an installation for
// the setup wizard: GET /:ws/github/installations/:installationID/repositories/:owner/:name/detect.
// It reads the repository's file listing through the git trees API (no clone),
// and returns monorepo markers, i18n/content signals, a proposed `patterns`
// value for the bind request, and the files that proposal matches. Optional
// query parameters: `scope` confines detection to a subdirectory (monorepo
// workspace), `patterns` (comma-separated) overrides the proposal for match
// counting — live feedback while the user edits the patterns input — and
// `branch` picks the ref (default: the repository's HEAD).
func (s *Server) HandleDetectInstallationRepo(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	instID, err := s.requireInstallationOwner(c)
	if err != nil {
		return err
	}
	if s.GitHubApp == nil {
		return apiErr(c, http.StatusServiceUnavailable, "the server has no GitHub App configured")
	}
	repoPath := c.Param("owner") + "/" + c.Param("name")

	// The installation token scopes the tree read: a repository outside the
	// installation comes back as GitHub's own not-found.
	paths, truncated, err := s.GitHubApp.RepoTreePaths(
		c.Request().Context(), instID, repoPath, c.QueryParam("branch"), forge.MaxDetectTreeEntries)
	if err != nil {
		return s.forgeUnreachable(c, "read repository tree", err)
	}

	det := forge.DetectRepoContent(paths, forge.DetectOptions{
		Scope:            c.QueryParam("scope"),
		PatternsOverride: c.QueryParam("patterns"),
	})
	det.Truncated = det.Truncated || truncated
	return c.JSON(http.StatusOK, det)
}

// HandleBindInstallationRepo binds one installed repository to a project:
// POST /:ws/github/installations/:installationID/repositories. It creates a
// persisted `auth: app` forge connector and kicks off the initial ingest in
// the background, so the project fills immediately — the delivery loop takes
// over from the next push.
func (s *Server) HandleBindInstallationRepo(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	instID, err := s.requireInstallationOwner(c)
	if err != nil {
		return err
	}
	if s.GitHubApp == nil {
		return apiErr(c, http.StatusServiceUnavailable, "the server has no GitHub App configured")
	}
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}
	// The forge connector is the sold git feature, same as the generic API.
	if err := billing.RequireFeature(c, billing.FeatureConnectorsGit, s.billingGuardEvent()); err != nil {
		return err
	}

	var req BindInstallationRepoRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Repository == "" || req.ProjectID == "" {
		return apiErr(c, http.StatusBadRequest, "repository and project_id are required")
	}

	wsID, _ := c.Get("workspace_id").(string)
	// The project must belong to this workspace too. It arrives in the request
	// BODY, where ProjectAccessMiddleware's cross-tenant guard — which reads
	// path parameters — never sees it; otherwise a caller could pour their own
	// repository's content into another workspace's project. 404 on mismatch,
	// matching that guard.
	if req.Converge != "" && req.Converge != platstore.ConvergePolicyOnPush && req.Converge != platstore.ConvergePolicyManual {
		return apiErr(c, http.StatusBadRequest, "converge must be on-push or manual")
	}
	var proj *platstore.Project
	if s.ContentStore != nil {
		p, err := s.ContentStore.GetProject(c.Request().Context(), req.ProjectID)
		if err != nil || p == nil || p.WorkspaceID != wsID {
			return apiErr(c, http.StatusNotFound, "project not found")
		}
		proj = p
	}

	// The repository must actually belong to this installation — the binding
	// inherits the app's authority, so the claim is verified against GitHub,
	// never taken from the request.
	repos, err := s.GitHubApp.ListInstallationRepos(c.Request().Context(), instID)
	if err != nil {
		return s.forgeUnreachable(c, "list installation repos", err)
	}
	var match *forge.InstallationRepo
	for i := range repos {
		if strings.EqualFold(repos[i].FullName, req.Repository) {
			match = &repos[i]
			break
		}
	}
	if match == nil {
		return apiErr(c, http.StatusNotFound, "the installation does not cover that repository")
	}

	branch := req.Branch
	if branch == "" {
		branch = match.DefaultBranch
	}
	name := req.Name
	if name == "" {
		name = match.FullName[strings.LastIndex(match.FullName, "/")+1:]
	}
	config := map[string]string{
		"auth":       "app",
		"repo":       s.GitHubApp.CloneURL(forge.Repo{Path: match.FullName}),
		"branch":     branch,
		"project_id": req.ProjectID,
		"name":       name,
	}
	if req.Patterns != "" {
		config["patterns"] = req.Patterns
	}

	// The project arrives in the body, so the route's permission context is
	// the workspace's. Binding pours a repository into the project and
	// changing its push policy is a project setting, so both are checked
	// against the caller's rights on this project, before anything is bound.
	changePolicy := proj != nil && req.Converge != "" &&
		platstore.NormalizeConvergePolicy(proj.ConvergePolicy) != req.Converge
	if proj != nil {
		need := platauth.PermManageConnectors
		if changePolicy {
			need |= platauth.PermManageProject
		}
		if err := s.requireOnProject(c, proj, need); err != nil {
			return err
		}
	}

	conn, err := s.Services.Connector.AddConnector(wsID, "forge", config)
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if s.ConnectorConfigStore != nil {
		if _, err := s.ConnectorConfigStore.Upsert(c.Request().Context(), &bstore.ConnectorConfig{
			ID:          conn.ID(),
			WorkspaceID: wsID,
			Type:        "forge",
			Name:        conn.Name(),
			Config:      config,
		}); err != nil {
			_ = s.Services.Connector.RemoveConnector(wsID, conn.ID())
			return serverErr(c, err)
		}
	}

	// The policy changes only once the binding exists, and before the first
	// import starts, so that import already runs under it.
	if changePolicy {
		// EditProject reads and writes the one field under the store's lock,
		// so a concurrent settings change is not overwritten, and the store
		// records the project change like any other.
		if _, _, err := s.ContentStore.EditProject(c.Request().Context(), proj.ID, func(p *platstore.Project) (bool, error) {
			if p.ConvergePolicy == req.Converge {
				return false, nil
			}
			p.ConvergePolicy = req.Converge
			return true, nil
		}); err != nil {
			return serverErr(c, err)
		}
	}

	// The freshly bound repository ingests immediately, so the project fills
	// without waiting for the next push. A fetch clones the repository — far
	// too slow to block the bind response — so it runs exactly like a webhook
	// ingest: as a durable job (or the in-process fallback), ending in
	// EventPushCompleted, which starts the first convergence run. A fetch
	// failure never rolls the bind back; it lands on the connector's status
	// (last error) for the setup page and the connectors panel to surface.
	s.forgeIngest(c.Request().Context(), bstore.ConnectorConfig{
		ID:          conn.ID(),
		WorkspaceID: wsID,
		Type:        "forge",
		Name:        conn.Name(),
		Config:      config,
	}, forge.PushEvent{Branch: branch, RepoPath: match.FullName}, "github-setup")

	return c.JSON(http.StatusCreated, map[string]string{
		"connector_id":  conn.ID(),
		"repository":    match.FullName,
		"project_id":    req.ProjectID,
		"branch":        branch,
		"initial_fetch": "started",
	})
}
