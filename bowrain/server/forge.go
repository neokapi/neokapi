package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// maxForgeWebhookBody bounds an inbound webhook payload. Push events are a few
// KB; a megabyte of headroom keeps large multi-commit pushes while refusing
// abuse.
const maxForgeWebhookBody = 1 << 20

// HandleForgeWebhook receives push webhooks from GitHub or GitLab for a
// persisted forge connector: POST /api/webhooks/forge/:configID.
//
// The route is unauthenticated (forges cannot log in) and verified instead by
// the connector's webhook secret, GitHub signs the body (X-Hub-Signature-256,
// HMAC-SHA256), GitLab echoes the secret (X-Gitlab-Token). A verified push to
// the connector's tracked branch re-ingests the source and publishes
// EventPushCompleted, which starts a convergence run under the project's
// normal on-push policy. Pushes to any other branch, including the
// connector's own delivery branch, are acknowledged and ignored, which is
// what keeps delivery pushes from re-triggering the loop.
func (s *Server) HandleForgeWebhook(c *echo.Context) error {
	if s.ConnectorConfigStore == nil || s.Services == nil || s.Services.Connector == nil || s.EventBus == nil {
		return c.NoContent(http.StatusNotFound)
	}
	configID := c.Param("configID")

	body, err := io.ReadAll(io.LimitReader(c.Request().Body, maxForgeWebhookBody))
	if err != nil {
		return c.NoContent(http.StatusBadRequest)
	}

	candidates := s.forgeWebhookConfigs(c.Request().Context(), configID)
	if len(candidates) == 0 {
		// Unknown id, wrong-type id and webhooks disabled are
		// indistinguishable: no probing.
		return c.NoContent(http.StatusNotFound)
	}
	// Two workspaces can hold the same id, so the secret decides which
	// connector the webhook is for. One that two connectors share decides
	// nothing.
	signed := slices.DeleteFunc(candidates, func(cfg bstore.ConnectorConfig) bool {
		secret := cfg.Config["webhook_secret"]
		if webhookKind(cfg) == forge.KindGitHub {
			return !forge.VerifyGitHubSignature(secret, body, c.Request().Header.Get("X-Hub-Signature-256"))
		}
		return !forge.VerifyGitLabToken(secret, c.Request().Header.Get("X-Gitlab-Token"))
	})
	if len(signed) != 1 {
		return c.NoContent(http.StatusUnauthorized)
	}
	cfg := signed[0]

	ev, ok := forge.ParsePushEvent(webhookKind(cfg), body)
	if !ok {
		// Not a branch push (ping, tag, MR event, …): acknowledged, no action.
		return c.NoContent(http.StatusAccepted)
	}
	baseBranch := cfg.Config["branch"]
	if baseBranch == "" {
		baseBranch = "main"
	}
	if ev.Branch != baseBranch {
		return c.NoContent(http.StatusAccepted)
	}

	s.forgeIngest(c.Request().Context(), cfg, ev, "forge-webhook")
	return c.NoContent(http.StatusAccepted)
}

// forgeIngest hands a connector's source ingest off the calling request. A
// fetch clones or pulls a repository, which is too slow for a webhook response
// (forges time webhooks out in seconds) or a bind response.
//
// The primary path is a durable job on the translation queue, run by
// bowrain-worker. The job row and broker message survive a server process
// that stops mid-deploy, and the worker delivers at least once; re-ingest is
// idempotent (see jobs.ForgeIngest).
//
// A deployment without the job system (desktop, tests, development without a
// broker) runs the same ingest core in an in-process goroutine. On success the
// connector's last-sync time is stamped and EventPushCompleted goes out, which
// starts a run under the project's on-push policy. On failure the error is
// recorded on the connector row for the status path. The connector stays bound
// either way.
func (s *Server) forgeIngest(ctx context.Context, cfg bstore.ConnectorConfig, ev forge.PushEvent, source string) {
	if deliveryOnly(cfg) {
		slog.InfoContext(ctx, "forge ingest: skipped, the connector only delivers",
			"connector", cfg.ID, "project", cfg.Config["project_id"], "source", source)
		return
	}
	projectID := cfg.Config["project_id"]
	workspaceID := cfg.WorkspaceID
	connectorID := cfg.ID
	if s.readOnly(ctx, workspaceID) != nil {
		// The next push after the owner subscribes brings the branch in as it
		// is then, so nothing waits for it.
		slog.InfoContext(ctx, "forge ingest: skipped, the workspace is read-only",
			"connector", connectorID, "project", projectID, "source", source)
		return
	}

	// Durable path: enqueue and let bowrain-worker fetch+ingest.
	if s.JobStore != nil && s.JobQueue != nil {
		job := jobs.NewForgeIngestJob(workspaceID, connectorID, projectID, source)
		if err := s.JobStore.CreateJob(ctx, job); err != nil {
			slog.WarnContext(ctx, "forge ingest: durable job create failed; falling back to in-process ingest",
				"connector", connectorID, "project", projectID, "source", source, "error", err)
		} else if err := s.JobQueue.Enqueue(ctx, job.ID); err != nil {
			_ = s.JobStore.DeleteJob(ctx, job.ID)
			slog.WarnContext(ctx, "forge ingest: durable enqueue failed; falling back to in-process ingest",
				"connector", connectorID, "project", projectID, "source", source, "error", err)
		} else {
			slog.InfoContext(ctx, "forge ingest: enqueued",
				"job_id", job.ID, "connector", connectorID, "project", projectID,
				"source", source, "repo", ev.RepoPath, "branch", ev.Branch)
			return
		}
	}

	// In-process fallback: same shared core, fire-and-forget as before.
	deps := jobs.ForgeIngestDeps{
		Fetcher: s.Services.Connector, EventBus: s.EventBus,
		ContentStore: s.ContentStore, ExtractionJobStore: s.ExtractionJobStore,
	}
	if s.ConnectorConfigStore != nil { // typed-nil guard: only set a live recorder
		deps.Recorder = s.ConnectorConfigStore
	}
	go func() {
		// Detach from the request's cancellation (this goroutine outlives the
		// webhook handler that spawned it) while still carrying forward
		// whatever the request context held, e.g. trace/log context, rather
		// than starting a fresh context.Background().
		gctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		gctx = principal.WithContext(gctx, principal.SystemOf(projectID)) // the server's own fetch
		_ = observe.Contain(gctx, "forge ingest", func() error {
			return jobs.ForgeIngest(gctx, deps, jobs.ForgeIngestParams{
				WorkspaceID: workspaceID,
				ConnectorID: connectorID,
				ProjectID:   projectID,
				Repo:        ev.RepoPath,
				Branch:      ev.Branch,
				Source:      source,
				SyncID:      id.New(),
				FirstImport: cfg.ImportedAt.IsZero(),
			})
		})
	}()
}

// HandleGitHubAppWebhook receives push webhooks for every repository the
// server's GitHub App is installed on: POST /api/webhooks/github-app.
//
// One endpoint serves the whole app, GitHub routes all installation events
// here, signed with the app's webhook secret. A push to a repository is
// matched to the forge connector tracking it (by repository path); everything
// downstream is the same flow as the per-connector webhook. Installation
// lifecycle events and pings are acknowledged without action.
func (s *Server) HandleGitHubAppWebhook(c *echo.Context) error {
	if s.GitHubApp == nil || s.ConnectorConfigStore == nil || s.Services == nil || s.Services.Connector == nil || s.EventBus == nil {
		return c.NoContent(http.StatusNotFound)
	}
	body, err := io.ReadAll(io.LimitReader(c.Request().Body, maxForgeWebhookBody))
	if err != nil {
		return c.NoContent(http.StatusBadRequest)
	}
	if !forge.VerifyGitHubSignature(s.GitHubApp.WebhookSecret(), body, c.Request().Header.Get("X-Hub-Signature-256")) {
		return c.NoContent(http.StatusUnauthorized)
	}

	event := c.Request().Header.Get("X-GitHub-Event")
	if event == "installation" || event == "installation_repositories" {
		return s.recordInstallationEvent(c, body, event)
	}
	if event == "pull_request" {
		return s.handlePullRequestEvent(c, body)
	}
	if event != "push" {
		// ping, and every other type GitHub delivers to the one app hook,
		// acknowledged; nothing downstream acts on them.
		slog.InfoContext(c.Request().Context(), "github app webhook: acknowledged without action",
			"reason", "event type is not acted on",
			"event", event,
			"delivery", c.Request().Header.Get("X-GitHub-Delivery"))
		return c.NoContent(http.StatusAccepted)
	}
	ev, ok := forge.ParsePushEvent(forge.KindGitHub, body)
	if !ok {
		// Silent-202 branches are logged (production drill follow-up): an
		// operator tracing a "GitHub says delivered, nothing happened" report
		// must be able to see which gate dropped the delivery.
		slog.InfoContext(c.Request().Context(), "github app webhook: acknowledged without action",
			"reason", "payload is not a branch push",
			"delivery", c.Request().Header.Get("X-GitHub-Delivery"))
		return c.NoContent(http.StatusAccepted)
	}

	cfg, ok := s.forgeConfigByRepo(c.Request().Context(), ev.RepoPath)
	if !ok {
		// The app is installed on repositories that aren't connected projects;
		// their pushes are not ours.
		slog.InfoContext(c.Request().Context(), "github app webhook: acknowledged without action",
			"reason", "no forge connector tracks this repository",
			"repo", ev.RepoPath, "branch", ev.Branch,
			"delivery", c.Request().Header.Get("X-GitHub-Delivery"))
		return c.NoContent(http.StatusAccepted)
	}
	baseBranch := cfg.Config["branch"]
	if baseBranch == "" {
		baseBranch = "main"
	}
	if ev.Branch != baseBranch {
		slog.InfoContext(c.Request().Context(), "github app webhook: acknowledged without action",
			"reason", "pushed branch is not the tracked branch",
			"repo", ev.RepoPath, "branch", ev.Branch, "tracked_branch", baseBranch,
			"connector", cfg.ID,
			"delivery", c.Request().Header.Get("X-GitHub-Delivery"))
		return c.NoContent(http.StatusAccepted)
	}

	s.forgeIngest(c.Request().Context(), cfg, ev, "forge-webhook")
	return c.NoContent(http.StatusAccepted)
}

// recordInstallationEvent maintains the installation ownership record from the
// app-level "installation" and "installation_repositories" deliveries.
//
// These are the only authentic notice the server gets that an installation of
// its app exists, changed scope, or is gone. GitHub signs them with the app's
// webhook secret, which HandleGitHubAppWebhook has already verified. What they
// do NOT carry is a workspace: the delivery is anonymous, so it can only ever
// RECORD an installation, never attribute one. Attribution comes from the
// administrator's GitHub sign-in (HandleGitHubSignIn), and a recorded
// installation is reachable from no workspace until it does.
//
// A deleted installation is forgotten at once: an uninstall withdraws the
// app's access, and the record must not outlive it. A row left behind would keep the setup endpoints willing to act on an
// installation the workspace no longer holds. It would also let a later
// re-install of the same id inherit the old claim.
func (s *Server) recordInstallationEvent(c *echo.Context, body []byte, event string) error {
	ctx := c.Request().Context()
	delivery := c.Request().Header.Get("X-GitHub-Delivery")

	ev, ok := forge.ParseInstallationEvent(body)
	if !ok {
		slog.InfoContext(ctx, "github app webhook: acknowledged without action",
			"reason", "payload carries no installation id",
			"event", event, "delivery", delivery)
		return c.NoContent(http.StatusAccepted)
	}
	if s.ForgeInstallationStore == nil {
		// The in-memory/desktop path runs no installation store; there is no
		// multi-tenant surface to protect there and nothing to record.
		slog.InfoContext(ctx, "github app webhook: acknowledged without action",
			"reason", "no installation store configured",
			"event", event, "installation", ev.InstallationID, "delivery", delivery)
		return c.NoContent(http.StatusAccepted)
	}

	// Failures return 500 rather than a silent 202: GitHub retries a failed
	// delivery, and a dropped "deleted" would strand a revoked installation.
	if event == "installation" && ev.Action == "deleted" {
		if err := s.ForgeInstallationStore.Forget(ctx, ev.InstallationID); err != nil {
			slog.ErrorContext(ctx, "github app webhook: forgetting installation failed",
				"installation", ev.InstallationID, "delivery", delivery, "error", err)
			return c.NoContent(http.StatusInternalServerError)
		}
		slog.InfoContext(ctx, "github app webhook: installation forgotten",
			"installation", ev.InstallationID, "account", ev.Account, "delivery", delivery)
		return c.NoContent(http.StatusAccepted)
	}

	if err := s.ForgeInstallationStore.Record(ctx, ev.InstallationID, ev.Account); err != nil {
		slog.ErrorContext(ctx, "github app webhook: recording installation failed",
			"installation", ev.InstallationID, "delivery", delivery, "error", err)
		return c.NoContent(http.StatusInternalServerError)
	}
	slog.InfoContext(ctx, "github app webhook: installation recorded",
		"event", event, "action", ev.Action, "installation", ev.InstallationID,
		"account", ev.Account, "delivery", delivery)
	return c.NoContent(http.StatusAccepted)
}

// forgeConfigByRepo finds the forge connector tracking a GitHub repository
// path (app-level webhooks carry the repository, not a connector id). One that
// acts as the App comes before one with a token, which has webhooks of its own.
func (s *Server) forgeConfigByRepo(ctx context.Context, repoPath string) (bstore.ConnectorConfig, bool) {
	configs, err := s.ConnectorConfigStore.ListAll(ctx)
	if err != nil {
		slog.Warn("github app webhook: config lookup failed", "error", err)
		return bstore.ConnectorConfig{}, false
	}
	var found bstore.ConnectorConfig
	for _, cfg := range configs {
		if cfg.Type != "forge" {
			continue
		}
		repo, err := forge.ParseRepo(cfg.Config["repo"])
		if err != nil || !strings.EqualFold(repo.Path, repoPath) {
			continue
		}
		if cfg.Config["auth"] == "app" {
			return cfg, true
		}
		if found.ID == "" {
			found = cfg
		}
	}
	return found, found.ID != ""
}

// forgeWebhookConfigs finds the forge connectors with an id that take
// webhooks, which a webhook secret turns on. The route carries no workspace,
// so it looks in all of them.
func (s *Server) forgeWebhookConfigs(ctx context.Context, configID string) []bstore.ConnectorConfig {
	if configID == "" {
		return nil
	}
	configs, err := s.ConnectorConfigStore.ListAll(ctx)
	if err != nil {
		slog.WarnContext(ctx, "forge webhook: config lookup failed", "error", err)
		return nil
	}
	return slices.DeleteFunc(configs, func(cfg bstore.ConnectorConfig) bool {
		return cfg.ID != configID || cfg.Type != "forge" || cfg.Config["webhook_secret"] == ""
	})
}

// webhookKind is the forge that signs a connector's webhooks.
func webhookKind(cfg bstore.ConnectorConfig) forge.Kind {
	kind := forge.Kind(cfg.Config["forge"])
	if kind != forge.KindGitHub && kind != forge.KindGitLab {
		kind = forge.KindForRepo(cfg.Config["repo"])
	}
	return kind
}

// forgeDeliveryGroup is the durable consumer-group name for run-completion →
// forge delivery. Stable by design (see convergeOnPushGroup): the group's
// resume position on the Redis bus is keyed by this name.
const forgeDeliveryGroup = "forge-delivery"

// subscribeForgeDelivery wires the delivery tier: when main goes quiet after
// an item converged (a summary with deliver set, convergence_activity.go),
// every forge connector bound to the project publishes the translations as a
// pull/merge request, reporting the languages that passed and those behind.
//
// A summary missed during a deploy would leave the translations off the
// forge, so delivery is a durable consumer group, handled by one instance per
// event.
//
// Each event delivers once. A delivery commits, force-pushes the delivery
// branch and edits the pull request, and repeating it pushes a new commit that
// reruns the repository's checks. So the handler claims the event first and
// the delivery settles the claim when it ends. A delivery that stopped part
// way keeps an unsettled claim, which is reported and not repeated.
func (s *Server) subscribeForgeDelivery() {
	if s.EventBus == nil || s.Services == nil || s.Services.Connector == nil || s.ConnectorConfigStore == nil {
		return
	}
	//
	// The delivery outlives the dispatch, so its outcome is not the handler's
	// to report. The handler's one failure is a claim that could not be
	// taken: nothing has been delivered, and the event comes again.
	s.EventBus.SubscribeGroup(forgeDeliveryGroup, s.handleForgeDelivery)
}

// handleForgeDelivery claims a delivering summary and starts its delivery in
// the background.
func (s *Server) handleForgeDelivery(ev platev.Event) error {
	if ev.Type != platev.EventConvergenceActivitySummarized || ev.Data["deliver"] != "true" {
		return nil // group handlers see every event; only a quiet main that converged delivers
	}
	ctx := context.WithoutCancel(context.Background())
	ok, err := event.ClaimEvent(ctx, s.eventClaims(), forgeDeliveryGroup, ev)
	if err != nil || !ok {
		return err
	}
	go func() {
		err := event.ClassError("forge_delivery", observe.Contain(ctx, "forge delivery", func() error {
			return s.deliverToForges(ctx, ev)
		}))
		event.SettleEvent(ctx, s.eventClaims(), forgeDeliveryGroup, ev, err)
	}()
	return nil
}

// forgeStream is the stream a forge connector feeds and delivers: its tracked
// branch is fetched into the project's main stream (service.ConnectorService
// Fetch), so main's content is what its pull request carries.
const forgeStream = "main"

// deliverToForges materializes the translated content of the stream that went
// quiet and hands it to each bound forge connector as per-locale target
// files. Another stream delivers nothing: the forge's pull request
// is against the branch main is fetched from. It answers the failures, one per
// connector that did not take the delivery.
func (s *Server) deliverToForges(ctx context.Context, ev platev.Event) error {
	if runStream(ev.Data["stream"]) != forgeStream {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	configs, err := s.ConnectorConfigStore.ListAll(ctx)
	if err != nil {
		slog.Warn("forge delivery: config list failed", "error", err)
		return fmt.Errorf("list connectors: %w", err)
	}
	var bound []bstore.ConnectorConfig
	for _, cfg := range configs {
		if cfg.Type == "forge" && cfg.Config["project_id"] == ev.ProjectID && !deliveryOnly(cfg) {
			bound = append(bound, cfg)
		}
	}
	if len(bound) == 0 {
		return nil
	}

	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil {
		slog.Warn("forge delivery: project lookup failed", "project", ev.ProjectID, "error", err)
		return fmt.Errorf("read project: %w", err)
	}
	docs, err := s.materializeDelivery(ctx, proj, forgeStream)
	if err != nil {
		slog.Warn("forge delivery: materialize failed", "project", ev.ProjectID, "error", err)
		for _, cfg := range bound {
			s.setConnectorLastDelivery(context.WithoutCancel(ctx), cfg, bstore.DeliveryFailed, platconn.PublishReport{})
		}
		return fmt.Errorf("materialize: %w", err)
	}

	var failed []error
	title, bodyText := forgeDeliveryReport(ev, proj)
	opts := platconn.PublishOptions{
		Message:  "chore: update translations",
		Metadata: map[string]string{"pr_title": title, "pr_body": bodyText},
	}
	reports := make([]*platconn.PublishReport, len(bound))
	for i, cfg := range bound {
		report, err := s.deliverThrough(ctx, cfg, docs, opts)
		if err != nil {
			slog.Warn("forge delivery: failed", "connector", cfg.ID, "project", ev.ProjectID, "error", err)
			failed = append(failed, fmt.Errorf("connector %s: %w", cfg.ID, err))
			continue
		}
		reports[i] = &report
		slog.Info("forge delivery: delivered", "connector", cfg.ID, "project", ev.ProjectID,
			"outcome", report.Outcome, "files", report.Files, "left_out", len(report.LeftOut),
			"passed", ev.Data["languages_passed"], "behind", ev.Data["languages_behind"])
	}

	// How each went is recorded even when the delivery ran out of time.
	ctx = context.WithoutCancel(ctx)
	inAnother := filesOfAnotherRepository(reports)
	for i, cfg := range bound {
		if reports[i] == nil {
			s.setConnectorLastDelivery(ctx, cfg, bstore.DeliveryFailed, platconn.PublishReport{})
			continue
		}
		report := *reports[i]
		report.LeftOut = slices.DeleteFunc(report.LeftOut, func(l platconn.LeftOut) bool {
			return l.Reason == platconn.LeftOutNotHere && inAnother(l.Path)
		})
		s.setConnectorLastDelivery(ctx, cfg, string(report.Outcome), report)
	}
	return errors.Join(failed...)
}

// filesOfAnotherRepository answers whether a file one repository of a project
// does not hold is one of another's. A project may take its content from several,
// and what goes to the next one is not left out. A repository whose delivery
// failed, nil among the reports, may hold any of them.
func filesOfAnotherRepository(reports []*platconn.PublishReport) func(path string) bool {
	nowhere := map[string]int{}
	for _, r := range reports {
		if r == nil {
			continue
		}
		for _, l := range r.LeftOut {
			if l.Reason == platconn.LeftOutNotHere {
				nowhere[l.Path]++
			}
		}
	}
	return func(path string) bool { return nowhere[path] < len(reports) }
}

// deliverThrough hands the project's translations to one connector. With none
// to deliver it leaves the repository alone.
func (s *Server) deliverThrough(ctx context.Context, cfg bstore.ConnectorConfig, docs []platconn.DocumentTranslation, opts platconn.PublishOptions) (platconn.PublishReport, error) {
	if len(docs) == 0 {
		return platconn.PublishReport{Outcome: platconn.PublishUnchanged}, nil
	}
	if err := cfg.SecretsNeeded(); err != nil {
		return platconn.PublishReport{}, err
	}
	// The server's own delivery of the project's content.
	conn, err := s.Services.Connector.Connector(principal.WithContext(ctx, principal.SystemOf(cfg.Config["project_id"])), cfg.WorkspaceID, cfg.ID)
	if err != nil {
		return platconn.PublishReport{}, err
	}
	repo, ok := conn.(platconn.Publisher)
	if !ok {
		return platconn.PublishReport{}, errors.New("the connector takes no files")
	}
	return repo.Publish(ctx, docs, opts)
}

// materializeDelivery reads the translations one stream of the project has to
// deliver: every source item in every target language that has some, with the
// item's texts in the order its document reads. It hands over no source text.
// The connector writes each translation into the document as the repository
// holds it, and the hashes say which text it was made for.
//
// A project with review on (workflowReviewEnabled) ships only approved
// translations. Any other project ships each one whose wording nobody rejected
// (platstore.RejectsTranslation), the rule its ship state goes by. Neither ships a
// translation that was made for other words (translationOf). A text with no
// translation to ship goes along without one, so that the others are matched
// against the whole document.
//
// A repository's translations are items too once a fetch has read them. They
// are the output of the item they translate, so none is delivered from them.
func (s *Server) materializeDelivery(ctx context.Context, proj *platstore.Project, stream string) ([]platconn.DocumentTranslation, error) {
	storeItems, err := s.ContentStore.ListItems(ctx, proj.ID, stream)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	sourceLang := string(proj.DefaultSourceLanguage)
	governed := workflowReviewEnabled(proj)

	var turnedDown rejections
	if !governed {
		if turnedDown, err = readRejections(ctx, s.ContentStore, proj.ID, stream, proj.TargetLanguages); err != nil {
			return nil, err
		}
	}

	translations := map[string]bool{}
	for _, item := range storeItems {
		for _, locale := range proj.TargetLanguages {
			// The path of a language the project also writes in is the
			// document's own.
			if to := targetPathFor(item.Name, sourceLang, string(locale)); to != item.Name {
				translations[to] = true
			}
		}
	}

	unplaced, err := s.unplacedItems(ctx, proj.ID, stream)
	if err != nil {
		return nil, err
	}

	var out []platconn.DocumentTranslation
	for _, item := range storeItems {
		if translations[item.Name] {
			continue
		}
		texts, err := s.readItemTexts(ctx, proj, stream, item)
		if err != nil {
			return nil, err
		}
		for _, locale := range proj.TargetLanguages {
			doc, translated := texts.into(locale, governed, turnedDown)
			doc.Ordered = !unplaced[item.Name]
			if doc.Path != doc.Source && translated > 0 {
				out = append(out, doc)
			}
		}
	}
	return out, nil
}

// unplacedItems are the items of a stream with a text whose place in its
// document the project never recorded.
func (s *Server) unplacedItems(ctx context.Context, projectID, stream string) (map[string]bool, error) {
	rows, err := s.ContentStore.ListBlockHashes(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list the places of the texts: %w", err)
	}
	out := map[string]bool{}
	for _, row := range rows {
		out[row.ItemName] = out[row.ItemName] || row.Position == 0 && !row.Gone
	}
	return out, nil
}

// itemTexts are the texts of one item in the order its document reads, with
// what tells which translations of them may leave the project.
type itemTexts struct {
	proj      *platstore.Project
	item      *platstore.Item
	blocks    []*venue.StoredBlock
	decisions map[decisionOn]venue.UnitDecision
}

func (s *Server) readItemTexts(ctx context.Context, proj *platstore.Project, stream string, item *platstore.Item) (itemTexts, error) {
	blocks, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: proj.ID, Stream: stream, ItemName: item.Name, Order: platstore.BlockOrderDocument,
	})
	if err != nil {
		return itemTexts{}, fmt.Errorf("get blocks for %s: %w", item.Name, err)
	}
	t := itemTexts{proj: proj, item: item, blocks: slices.DeleteFunc(blocks, func(sb *venue.StoredBlock) bool { return sb.Block == nil })}
	if t.decisions, err = decisionsWithoutBasis(ctx, s.ContentStore, proj, stream, item.Name, t.blocks); err != nil {
		return itemTexts{}, fmt.Errorf("read the decisions on %s: %w", item.Name, err)
	}
	return t, nil
}

// into is the item in one language, with the translations that may leave the
// project, by the rule of materializeDelivery, and how many those are. governed
// is workflowReviewEnabled of the project. A translation without words, and one
// of a text that isn't for translation, stays here: it would take the text of
// the document away. The caller says whether the texts are Ordered.
func (t itemTexts) into(locale model.LocaleID, governed bool, turnedDown rejections) (doc platconn.DocumentTranslation, translated int) {
	doc = platconn.DocumentTranslation{
		Source:       t.item.Name,
		Path:         targetPathFor(t.item.Name, string(t.proj.DefaultSourceLanguage), string(locale)),
		Format:       t.item.Format,
		Locale:       locale,
		SourceLocale: t.proj.DefaultSourceLanguage,
		Texts:        make([]platconn.TranslatedText, len(t.blocks)),
	}
	for i, sb := range t.blocks {
		text := platconn.TranslatedText{
			Key:         platstore.ItemBlockPrior(t.item.ID, sb.SourceID, sb.Block.ID, "", "").Key,
			ContentHash: sb.ContentHash,
			ContextHash: sb.ContextHash,
			Codes:       edit.CodesOnly(sb.Block.SourceRuns()),
			Name:        sb.Block.Name,
		}
		leaves := sb.Block.Translatable && model.RunsHaveContent(sb.Block.TargetRuns(locale)) && (!governed || targetApproved(sb.Block, locale)) && !turnedDown.reject(t.item.Name, sb, locale)
		if leaves {
			decision := t.decisions[decisionOn{sb.SourceID, bstore.VariantKeyText(model.Variant(locale))}]
			if runs, current := translationOf(sb, locale, t.proj.DefaultSourceLanguage, decision); len(runs) > 0 {
				text.Translation, text.Current = runs, current
				translated++
			}
		}
		doc.Texts[i] = text
	}
	return doc, translated
}

// decisionsWithoutBasis reads the decisions on the translations of an item that
// do not record the text they were made for. The decision on such a one is the
// only record that can name it.
func decisionsWithoutBasis(ctx context.Context, cs platstore.ContentStore, proj *platstore.Project, stream, item string, blocks []*venue.StoredBlock) (map[decisionOn]venue.UnitDecision, error) {
	reader, ok := platstore.Capability[platstore.BlockRecordsReader](cs)
	if !ok {
		return nil, nil
	}
	var units, variants []string
	for _, locale := range proj.TargetLanguages {
		variants = append(variants, bstore.VariantKeyText(model.Variant(locale)))
	}
	for _, sb := range blocks {
		if slices.ContainsFunc(proj.TargetLanguages, func(locale model.LocaleID) bool {
			_, recorded := sb.Block.Derivation(model.Variant(locale))
			return !recorded && sb.Block.HasTarget(locale)
		}) {
			units = append(units, sb.SourceID)
		}
	}
	found, err := reader.DecisionsOn(ctx, proj.ID, stream, item, units, variants)
	if err != nil {
		return nil, err
	}
	out := make(map[decisionOn]venue.UnitDecision, len(found))
	for _, d := range found {
		out[decisionOn{d.Unit, d.Variant}] = d
	}
	return out, nil
}

// translationOf is the translation of a text as the project holds it now, and
// whether the project knows that it is one. It is empty for a translation that
// was made for other words (venue.TranslationStale, as the page shows it). A
// text keeps such a one until a new draft takes its place, and the words can be
// those of another sentence, when a text took over the row of an earlier one.
//
// An approval is given for the words of a text, and the store lowers it when
// they change. An approved translation that still has the codes of an earlier
// text gets the present ones, and one with codes of its own is as somebody
// chose it.
//
// A translation written outside kapi doesn't say what it was made for. The
// decision on it does (decisionsWithoutBasis). With no decision, it is taken
// for the text it stands beside.
func translationOf(sb *venue.StoredBlock, locale, source model.LocaleID, decision venue.UnitDecision) (runs []model.Run, current bool) {
	b, k := sb.Block, model.Variant(locale)
	runs = b.TargetRuns(locale)
	basis, recorded := b.Derivation(k)
	if !recorded && decision.Revision == model.RunsRevision(k, runs) {
		basis = model.Derivation{Rev: decision.Basis}
	}
	if basis.From.IsZero() {
		// A revision a push recorded names the source under no language. It is
		// taken under the project's.
		basis.From = model.Variant(source)
	}
	standing := b.BasisStanding(basis)
	if standing == model.StandingStale {
		if present, ok := withPresentCodes(b, locale, basis); ok {
			return present, true
		}
	}
	if venue.TranslationStale(b, k, decision, sb.SourceRevision) {
		return nil, false
	}
	return runs, targetApproved(b, locale) || standing != model.StandingUnknown
}

// withPresentCodes is the translation of a text that has the words the
// translation was made for and other codes: its link was corrected, say, and no
// new draft has taken the place of the translation. It holds the codes the text
// has now.
//
// The words are known to be the same from basis, the revision of the text the
// translation was made for. The text has that revision again with the
// translation's codes in place of its own. It answers false for a translation
// of other words, and for one that never had the codes of its text.
func withPresentCodes(b *model.Block, locale model.LocaleID, basis model.Derivation) ([]model.Run, bool) {
	present, made := b.SourceRuns(), b.TargetRuns(locale)
	original, _, ok := edit.WithCodesOf(made, present, present, locale)
	if !ok {
		return nil, false
	}
	was := model.NewRunsBlock(b.ID, original)
	was.SourceLocale, was.Properties = b.SourceLocale, b.Properties
	if was.BasisStanding(basis) != model.StandingCurrent {
		return nil, false
	}
	runs, _, ok := edit.WithCodesOf(present, original, made, locale)
	return runs, ok
}

// targetPathFor derives the target file path for a locale from the source
// item's path by the locale-segment convention. A path segment equal to the
// source language becomes the target language (locales/en/app.json →
// locales/fr/app.json). Failing that, a filename stem equal to the source
// language is swapped (content/en.json → content/fr.json). Otherwise the
// locale is suffixed to the stem (app.json → app.fr.json).
func targetPathFor(sourcePath, sourceLang, lang string) string {
	if sourceLang != "" {
		segs := strings.Split(sourcePath, "/")
		for i, seg := range segs {
			if strings.EqualFold(seg, sourceLang) {
				segs[i] = lang
				return strings.Join(segs, "/")
			}
		}
		dir, file := path.Split(sourcePath)
		ext := path.Ext(file)
		stem := strings.TrimSuffix(file, ext)
		if strings.EqualFold(stem, sourceLang) {
			return dir + lang + ext
		}
	}
	dir, file := path.Split(sourcePath)
	ext := path.Ext(file)
	stem := strings.TrimSuffix(file, ext)
	return dir + stem + "." + lang + ext
}

// forgeDeliveryReport renders the PR/MR title and body for a completed run.
func forgeDeliveryReport(ev platev.Event, proj *platstore.Project) (title, body string) {
	passed, behind := ev.Data["languages_passed"], ev.Data["languages_behind"]
	title = "Update translations"
	if behind != "" {
		title = "Update translations (partial, review needed)"
	}
	none := func(v string) string {
		if v == "" {
			return "none"
		}
		return strings.ReplaceAll(v, ",", ", ")
	}

	var b strings.Builder
	b.WriteString("<!-- bowrain-convergence-report -->\n")
	b.WriteString("## kapi up report\n\n")
	fmt.Fprintf(&b, "| | |\n|---|---|\n| Languages that passed | %s |\n| Languages behind | %s |\n| Project | %s |\n",
		none(passed), none(behind), proj.Name)
	b.WriteString("\nProduced by the kapi loop running on Bowrain. ")
	if behind != "" {
		b.WriteString("Some languages still owe work, or wait for a person. It is in the project's review queue and will arrive in a later delivery.")
	} else {
		b.WriteString("Every language passed its checks.")
	}
	return title, b.String()
}

// deliveryOnly reports a forge connector configured with `delivery_only:
// true`. Such a connector carries a client's files to the repository
// (HandleDeliverFiles) and does nothing else: a push to the repository
// ingests nothing, and a convergence run on the server delivers nothing
// through it. A project whose content a client converges, as kapi up does in
// CI, binds its repository this way.
func deliveryOnly(cfg bstore.ConnectorConfig) bool {
	return cfg.Config["delivery_only"] == "true"
}
