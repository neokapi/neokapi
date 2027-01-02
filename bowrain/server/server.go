package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/bowrain/termproposal"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/formats"
	coreg "github.com/neokapi/neokapi/core/graph"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/registry"
	corestorage "github.com/neokapi/neokapi/core/storage"
	libtools "github.com/neokapi/neokapi/core/tools"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/connector"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/functionrunner"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/resilience"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bwblockstore "github.com/neokapi/neokapi/bowrain/store/blockstore"
	coreblockstore "github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/host/reviewdeck"
)

// Server is the REST API server for neokapi.
type Server struct {
	// startupErr is why this server must not serve (StartupError).
	startupErr error

	// streamWait is how long a write made for a request waits for a push being
	// applied to its stream; zero is store.StreamWait.
	streamWait time.Duration

	Config         Config
	FormatRegistry *registry.FormatRegistry
	ToolRegistry   *registry.ToolRegistry
	ConnectorReg   *platconn.Registry
	ContentStore   store.ContentStore
	BlobStore      corestorage.BlobStore
	Services       *service.Services
	AuthStore      auth.AuthStore
	// Accounts names the accounts of a server configured with no auth
	// store, for development and tests (Server.people). Nil names none.
	Accounts admission.People
	EventBus platev.EventBus
	Echo     *echo.Echo
	// echoMu guards GetEcho's first build of Echo.
	echoMu sync.Mutex

	// wsStores manages per-workspace content memory and terminology stores.
	wsStores *workspaceStores
	// recheckQueue lets one review recheck answer for a burst of concept
	// events (review_recheck_queue.go). Set by subscribeReviewRecheck.
	recheckQueue *recheckQueue
	// termSnapshots keeps the terms of the projects checked lately, each under
	// the revision it was read at.
	termSnapshots termSnapshotCache
	// sourceReads runs the reads that count what a suggestion changes.
	sourceReads sharedReads[*keptSource]
	// keptSources is what those reads left for the next count.
	keptSources keptSources
	// keptSuggested is the terms that members suggested, as the logs of a
	// workspace were last replayed for them.
	keptSuggested keptSuggested
	// suggestedReads runs those replays (replaySuggested).
	suggestedReads sharedReads[suggestedRead]
	// projectWordings finds a wording in all translations of a project.
	projectWordings projectWordings
	// contextLogs keeps each project's context ledger log as last read,
	// under the segments it was read from (ContextLedger).
	contextLogs contextLogCache

	// CredentialStore manages AI provider credentials.
	CredentialStore *credentials.Store

	// ProviderStore holds workspace-scoped AI provider configs in Postgres
	// (Epic 004), sealed at rest under BOWRAIN_SECRETS_KEY. It is the
	// multi-tenant, keychain-free replacement for CredentialStore on the
	// /:ws/providers surface. Nil until PostgreSQL stores are initialized.
	ProviderStore *bstore.ProviderConfigStore
	// latestProviderConfig overrides ProviderStore.Latest in tests that run
	// without Postgres. Nil in production.
	latestProviderConfig func(ctx context.Context, workspaceID string) (bstore.ProviderConfig, error)

	// ConnectorConfigStore persists workspace-scoped connector configurations
	// (WordPress, Figma, HubSpot, …) so they survive a restart, with credential
	// fields sealed at rest under BOWRAIN_SECRETS_KEY. The ConnectorService only
	// holds live instances in memory; on boot rehydrateConnectors reads this
	// store and re-instantiates each connector. Nil until PostgreSQL stores are
	// initialized (the in-memory/desktop path runs connectors live-only).
	ConnectorConfigStore *bstore.ConnectorConfigStore

	// ForgeInstallationStore records which workspace each GitHub App
	// installation belongs to. One registered app serves every workspace on a
	// shared instance and its JWT can mint a token for any installation, so this
	// store is what makes the post-install setup endpoints answerable: an
	// installation a workspace has not claimed is invisible to it. Nil until
	// PostgreSQL stores are initialized (the in-memory/desktop path is
	// single-tenant and binds repositories directly).
	ForgeInstallationStore *bstore.ForgeInstallationStore

	// PRImpactHeads records the latest head of each pull request the impact
	// report covers, so a report superseded by a newer push stops on whichever
	// instance runs it. Nil on the in-memory path, where the report coalesces
	// in process only.
	PRImpactHeads *bstore.PRImpactHeadStore

	// prImpact debounces pull request reports in this process.
	prImpact prImpactRunner

	// ConnectorDeliveries records client file deliveries through forge
	// connectors, which run off the request that carried them.
	ConnectorDeliveries *bstore.ConnectorDeliveryStore
	// DeliveryBars keeps each project's delivery bars. The bundles themselves
	// are published by the worker (bowrain/delivery.Consumer).
	DeliveryBars *bstore.DeliveryBarStore
	// deliveries runs the deliveries this instance accepted.
	deliveries deliveryPool

	// GitHubApp authenticates forge delivery as an installed GitHub App
	// (nil unless the GITHUB_APP_* config is complete).
	GitHubApp *forge.GitHubApp
	// overlayReported holds the last overlay report posted per project,
	// overlay and pull request head, so a derivation that changes nothing
	// posts no second check run (overlay_report.go).
	overlayReported sync.Map

	// EmailSender sends raw transactional emails. Prefer Mailer for
	// template-rendered messages. Kept for backward compatibility with tests.
	// Nil if email is not configured.
	EmailSender EmailSenderI

	// Mailer renders branded email templates and dispatches them via
	// EmailSender. Nil when email sending is not configured.
	Mailer *mailer.Mailer

	// IdentityAdmin changes an email address at the identity provider with the
	// server's own admin client (Keycloak), after the person opened the mailed link.
	// Nil when there is no such client.
	IdentityAdmin auth.IdentityAdmin

	// CredentialManager is the provider-neutral seam for a user's self-service
	// credential management (passkeys). Its concrete implementation is chosen by
	// Config.AuthProvider: Cognito relays the
	// WebAuthn ceremony in-app (hosted prod), Keycloak hands off to its account
	// console (self-host). Nil when OIDC is not configured, in which case the
	// account-security endpoints return 503.
	CredentialManager auth.CredentialManager

	// SignInDeleter deletes the sign-in of a person who deletes their account. Nil
	// when the provider has no client for that, and then the sign-in stays.
	SignInDeleter auth.SignInDeleter

	// EmailChanger changes an email address with the person's own access and a code
	// that the identity provider mails (Cognito, with Config.CognitoEmailChange).
	EmailChanger auth.EmailChanger

	// EmailSignIn signs people in on our own page (signin_page.go). Nil when the provider
	// does not support it or the page is not set up: then the provider's page does.
	EmailSignIn auth.EmailSignIn
	// signInLimits are the limits of that page, and signInPace is the step to which its
	// answers are timed.
	signInLimits signInLimits
	signInPace   time.Duration

	// secretsCipher seals secret values at rest (connector credentials, provider
	// keys, and the short-lived Cognito access tokens stashed in the session store
	// for passkeys and for a changed email address). Nil when no secrets key is
	// configured (pass-through, dev only).
	secretsCipher *crypto.Cipher

	// collabHub manages collaborative editing WebSocket rooms.
	collabHub *collabHub

	// JobStore persists translation job state. Nil when job system is not configured.
	JobStore jobs.JobStore

	// JobQueue enqueues and dequeues translation job IDs. Nil when job system is not configured.
	JobQueue jobs.Queue

	// QuotaStore tracks AI token usage per workspace. Nil when quota tracking is not configured.
	QuotaStore jobs.QuotaStore

	// AIOutage is the platform's AI outage state, shared with every server
	// and worker (convergence_outage.go). Nil when the job system is not
	// configured, which pauses nothing.
	AIOutage *jobs.AIOutageStore

	// SweepStore persists model recommendation sweep measurements (measured
	// steerability). Nil when the job system is not configured.
	SweepStore jobs.ModelSweepStore

	// GRPCServer is an optional gRPC server multiplexed on the same port.
	// When set, gRPC requests (HTTP/2 with Content-Type: application/grpc)
	// are routed to this server. When nil, gRPC is not available.
	GRPCServer *grpc.Server

	// FunctionRunner probes the hosted-functions runner and holds its
	// client. Readiness reports it as the "functions" component. Nil, or a
	// probe with functions off, reports "unconfigured".
	FunctionRunner *functionrunner.Probe

	// httpServer holds the underlying *http.Server for graceful shutdown.
	// Set by Start() when gRPC multiplexing is active (h2c mode).
	httpServer *http.Server
	// stopping ends the open streams and sockets when Shutdown begins.
	stopping stopSignal

	// shutdownOnce lets Shutdown close everything once, and shutdownErr is its
	// result.
	shutdownOnce sync.Once
	shutdownErr  error

	// AutomationEngine evaluates automation rules on events. Nil when event system is not wired up.
	AutomationEngine *event.AutomationEngine

	// AutomationRuleStore persists automation rules. Nil when not configured.
	AutomationRuleStore *event.RuleStore

	// FlowDefStore persists project flow definitions (Bowrain AD-013). Nil when not configured.
	FlowDefStore *bstore.FlowDefStore

	// SessionStore holds ephemeral auth states (device codes, OIDC states).
	// Backed by Redis when configured, otherwise in-memory.
	SessionStore SessionStateStore

	// VoiceStore manages voice profiles. Nil when not configured.
	VoiceStore coreprofile.Store

	// KnowledgeStore persists the governance and collaboration layer of the
	// brand knowledge graph (AD-021): markets, observations, comments, concept
	// revisions, and change-sets with reviews and pilots. Nil when not configured.
	KnowledgeStore knowledge.Store

	// GraphStore provides graph-based concept management. Nil when not configured.
	GraphStore coreg.GraphStore

	// graphSyncer keeps the graph in sync with content events. Nil when graph is not configured.
	graphSyncer *platgraph.GraphSyncer

	// conceptScanBudget bounds the content walk the context-graph read falls
	// back to when the graph holds no record of a concept. Zero uses
	// defaultConceptScanBudget.
	conceptScanBudget time.Duration

	// AuditLogger persists all events to the audit_log table. Nil when not configured.
	AuditLogger *event.AuditLogger

	// AuditRetention prunes audit rows past the retention window. Nil when disabled.
	AuditRetention *event.AuditRetentionCleaner
	// AuditOutboxRelay appends the audit intents the bus did not deliver
	// (bowrain/auditoutbox). Nil without PostgreSQL.
	AuditOutboxRelay *event.AuditOutboxRelay

	// deckSorter sorts the review decks in the background. Nil without PostgreSQL.
	deckSorter *deckSorter
	// shipJudge judges translations against the ship gate in the background.
	// Nil without PostgreSQL, and a read then judges everything itself.
	shipJudge *shipJudge
	// rulesJudged names, by stream, the rules under which this server last found
	// every translation judged (judgeUnderRules).
	rulesJudged sync.Map
	// lockDB is the PostgreSQL database the server takes advisory locks on,
	// such as the one that keeps two settle passes of a project apart. Nil
	// without PostgreSQL.
	lockDB *sql.DB

	// SIEMExporter forwards events to an external SIEM/log sink. Nil when disabled.
	SIEMExporter *event.SIEMExporter

	// EventClaims records which event consumers have acted on which events, so
	// a consumer whose act must not repeat acts once on an event the bus
	// delivers more than once. Nil without PostgreSQL, and each delivery then
	// acts.
	EventClaims *bstore.EventClaimStore
	// eventClaimSweeper reports claimed acts that never ended and prunes old
	// claims. Nil without EventClaims.
	eventClaimSweeper *event.EventClaimSweeper

	// mcpServer is the MCP protocol server for voice. Nil when voice store is not configured.
	mcpServer *mcpserver.MCPServer

	// ReviewQueueStore persists entity/term extraction review items. Nil when not configured.
	ReviewQueueStore *bstore.ReviewQueueStore

	// SourceProposalStore persists back-to-source review proposals (RV-F): a
	// reviewer's proposed source-text fix, approved by a source owner (which
	// re-drafts every locale) or rejected. Nil when not configured.
	SourceProposalStore *bstore.SourceProposalStore

	// NotificationStore persists user notifications. Nil when not configured.
	NotificationStore *bstore.NotificationStore

	// ActivityStore persists activity feed entries. Nil when not configured.
	ActivityStore *bstore.ActivityStore

	// TaskStore persists human tasks. Nil when not configured.
	TaskStore *bstore.TaskStore

	// PreferenceStore persists notification preferences. Nil when not configured.
	PreferenceStore *bstore.PreferenceStore

	// DigestStore persists digest settings and state. Nil when not configured.
	DigestStore *bstore.DigestStore

	// DailyDigestWorker sends daily digest emails. Nil when not configured.
	DailyDigestWorker *event.DigestWorker
	// WeeklyDigestWorker sends weekly digest emails. Nil when not configured.
	WeeklyDigestWorker *event.DigestWorker

	// ActivityRecorder subscribes to events and records activities. Nil when not configured.
	ActivityRecorder *event.ActivityRecorder

	// NotificationDispatcher routes events to user notifications. Nil when not configured.
	NotificationDispatcher *event.NotificationDispatcher

	// failureMailQ holds the job-failure emails this instance owes, each
	// waiting for its group of failures to settle (job_failure_summons.go).
	// Created on first use; Shutdown flushes it.
	failureMailOnce sync.Once
	failureMailQ    *failureMailQueue

	// progressTracker detects translation progress milestones. Nil when not configured.
	progressTracker *event.ProgressTracker

	// pushCompletionTracker monitors automation jobs per push and emits push.automations.completed. Nil when not configured.
	pushCompletionTracker *event.PushCompletionTracker

	// AutomationRunStore persists automation runs, steps, and logs (Bowrain AD-013). Nil when not configured.
	AutomationRunStore *bstore.AutomationRunStore

	// ConvergenceRunStore persists server-side convergence runs and their event
	// streams (strategy 2026-07-kapi-up doc 03). Nil when not configured.
	ConvergenceRunStore *bstore.ConvergenceRunStore

	// convergence drives server-side convergence runs (the venue-neutral loop
	// wired with block-store + job-queue IO) and fans their events to SSE
	// subscribers. Nil when the run store is not configured.
	convergence *convergenceOrchestrator

	// unclaimedPurger periodically removes expired anonymous projects, their
	// unclaimed auth records and orphaned content-store projects. Nil when auth
	// / content stores are not configured.
	unclaimedPurger *jobs.UnclaimedProjectPurger

	// overlaySweeper deletes overlays no preview has touched for
	// store.OverlayIdleAfter (#4487). Nil when the store keeps no overlays.
	overlaySweeper *jobs.OverlayIdleSweeper

	// runRetention deletes old automation runs.
	runRetention *event.RunRetentionCleaner
	// pendingCarryStop stops the pending carry sweep
	// (overlay_pending_carry.go).
	pendingCarryStop chan struct{}

	// stopPastRules ends the pass over earlier answers about rules
	// (past_rules.go) and waits for it.
	stopPastRules func()
	// stopBillingEmails ends the emails about billing that no request sends
	// (billing_emails.go). Nil when this server sends none.
	stopBillingEmails func()
	// stopWithdrawals ends the loop that completes withdrawals (withdrawals.go). Nil on a
	// server without Stripe.
	stopWithdrawals func()

	// stepCompletionTracker monitors async automation steps. Nil when not configured.
	stepCompletionTracker *event.StepCompletionTracker

	// runHub manages SSE connections for live automation run updates. Always initialized.
	runHub *automationRunHub
	// runManager records automation runs and steps around every action the
	// engine dispatches, and closes the steps of actions that finish later.
	runManager *event.AutomationRunManager

	// changeRelay fans out platform events to attached web (SSE) and desktop
	// (gRPC WatchProject) clients so no view shows stale state on an external
	// change. Always initialized.
	changeRelay *event.ChangeRelay

	// actions counts the automation actions running in the background, so
	// Shutdown can wait for them instead of pulling their stores out from
	// under them.
	actions sync.WaitGroup

	// SyncCache is the optional Redis hash cache for sync diff engine (Bowrain AD-009).
	SyncCache bowsync.HashCache

	// ExtractionJobStore persists extraction job state. Nil when job system is not configured.
	ExtractionJobStore jobs.ExtractionJobStore

	// ExtractionQueue enqueues extraction job IDs. Nil when not configured.
	ExtractionQueue jobs.Queue

	// RecipeChangeStore holds recipe fields an approval wants set, waiting for
	// a pull to write them into a working tree. Nil when not configured.
	RecipeChangeStore RecipeChangeStore

	// ContextScanStore persists AI brand-scan job state (epic 016). Nil when not configured.
	ContextScanStore jobs.ContextScanJobStore

	// TermProposals holds the target terms the server proposes until a person
	// answers them. Nil without PostgreSQL, where none are proposed.
	TermProposals *termproposal.Store

	// ContextScanQueue enqueues brand-scan job IDs. Nil when not configured.
	ContextScanQueue jobs.Queue

	// connectionCheckEvery overrides how often the caller of an open connection
	// is judged, for a test. It is set before the server takes requests.
	connectionCheckEvery time.Duration

	// treesAsked counts the requests for a tree that nothing changed.
	treesAsked treesAsked
	// keptDashboards is the counts of each stream's dashboard until something
	// they were counted from changes.
	keptDashboards kept[dashboardKey, keptDashboard]

	// settling holds the projects a settle pass runs for on this instance.
	settling sync.Map // map[string]struct{}

	// planSnapshots keeps the review plan's snapshots fresh; nil when the
	// content store keeps none, and the plan then counts on each request.
	planSnapshots *planSnapshotRefresher

	// stopPoolLog stops the database pool's periodic log line; nil without
	// PostgreSQL.
	stopPoolLog func()

	// termsGraph rebuilds a workspace's context graphs after its terms
	// change; nil when no graph store is configured.
	termsGraph *termsGraphRefresher

	// proposeLater coalesces the triggers that start a project's term
	// proposals into one job per quiet period.
	proposeLater projectDebouncer

	// BillingStore persists subscription and credit data (Bowrain AD-018).
	// Nil when billing is not configured.
	BillingStore billing.BillingStore

	// PlatformConfig is the instance-wide settings service (ctrl-managed): AI
	// provider/model, signups gate, maintenance, workspace defaults, global
	// feature toggles. Always non-nil (falls back to env Defaults when the DB
	// store is unavailable), so callers never nil-check.
	PlatformConfig *platformconfig.Service

	// ReviewDeckPolicy holds the review deck's thresholds. Its zero value is
	// reviewdeck.DefaultDeckPolicy.
	ReviewDeckPolicy reviewdeck.DeckPolicy

	// StripeClient manages Stripe API interactions (Bowrain AD-018).
	// Nil when STRIPE_SECRET_KEY is not set.
	StripeClient *billing.StripeClient
	// sandboxAccount is where the workspaces pay that test payment, or nil.
	sandboxAccount *stripeAccount

	// PostHogClient captures product analytics events (Bowrain AD-018).
	// Nil when POSTHOG_API_KEY is not set.
	PostHogClient *analytics.PostHogClient

	// BillingHooks provides billing integration points for AI operations.
	// Nil-safe: all methods are no-ops on a nil receiver.
	BillingHooks *billing.UsageHooks

	// WebhookHandler processes Stripe webhook events (Bowrain AD-018).
	// Nil when Stripe is not configured.
	WebhookHandler *billing.WebhookHandler

	// AdminVerifier validates ID tokens from the admin OIDC realm (Bowrain AD-018).
	// Nil when admin OIDC is not configured.
	AdminVerifier *oidc.IDTokenVerifier

	// AdminAccessVerifier validates access tokens from the admin OIDC realm.
	// Keycloak access tokens use aud="account" so the standard ID-token
	// verifier rejects them. This verifier skips the audience check.
	AdminAccessVerifier *oidc.IDTokenVerifier

	// claimEmailLimiter caps outbound claim emails per client IP per hour so an
	// unauthenticated caller cannot use anonymous project creation as an
	// email-spam relay (see HandleCreateAnonymousProject). Initialized in
	// SetupRoutes from BOWRAIN_RL_CLAIM_EMAIL_PER_HOUR.
	claimEmailLimiter *hourlyIPLimiter
}

// NewServer creates a new Server with the given configuration.
// createEventBus selects the event bus backend based on configuration (Bowrain AD-012).
func createEventBus(cfg Config) platev.EventBus {
	if os.Getenv("BOWRAIN_EVENT_BACKEND") == "redis" && cfg.RedisURL != "" {
		bus, err := event.NewRedisEventBus(cfg.RedisURL, cfg.RedisPassword)
		if err != nil {
			slog.Warn("failed to create Redis event bus, falling back to in-memory", "error", err)
			return event.NewChannelEventBus()
		}
		slog.Info("event bus configured", "backend", "redis-streams")
		return bus
	}
	slog.Info("event bus configured", "backend", "in-memory")
	return event.NewChannelEventBus()
}

// platformConfigDefaults derives the instance-wide settings bootstrap defaults
// from process config, so an un-provisioned instance behaves exactly as before
// the platform_config store existed (DB values override these at runtime).
func platformConfigDefaults(cfg Config) platformconfig.Defaults {
	return platformconfig.Defaults{
		AIProvider:     cfg.PlatformProvider,
		AIDefaultModel: cfg.PlatformModel,
		AIBaseURL:      cfg.PlatformBaseURL,
		SignupsOpen:    true, // signups open unless an admin closes them
		DefaultPlan:    string(billing.DefaultTrialPlan),
		TrialDays:      billing.DefaultTrialDays,
	}
}

// StartupError is why the server built by NewServer must not serve: a
// database a newer release migrated (core/storage.ErrNewerDatabase). The
// caller stops before listening. Nil when it may serve.
func (s *Server) StartupError() error { return s.startupErr }

func NewServer(cfg Config) *Server {
	formatReg := registry.NewFormatRegistry()
	formats.RegisterAll(formatReg)

	toolReg := registry.NewToolRegistry()
	// libtools first: it registers the deterministic `qa`; aitools then overlays
	// the unified `translate`/`qa` and the rest of the model-backed tools, the
	// same order host/app.go registers them in. The platform holds the
	// credential, so a step reaches its model through the provider the flow
	// service grants rather than through anything the step's config carries.
	libtools.RegisterAll(toolReg)
	aitools.RegisterAll(toolReg)
	connReg := platconn.NewRegistry()
	connector.RegisterServer(connReg, formatReg)

	// GitHub App for forge delivery: when configured, forge connectors may use
	// `auth: app` (per-installation tokens, no stored credentials) and the
	// app-level webhook endpoint accepts pushes for every installation. Wired
	// before connector rehydration so persisted app-mode configs come back.
	var installOwner *Server // set once s exists below; read at token time
	githubApp := newGitHubApp(&cfg)
	if githubApp != nil {
		// The owner check reads the server's installation store, which is
		// built later in this function; resolve it at token time.
		connector.RegisterForgeApp(connReg, formatReg, githubApp, func(ctx context.Context, instID int64, wsID string) (bool, error) {
			if installOwner == nil || installOwner.ForgeInstallationStore == nil {
				return false, nil
			}
			return installOwner.ForgeInstallationStore.OwnedBy(ctx, instID, wsID)
		})
	}

	s := &Server{
		Config:         cfg,
		GitHubApp:      githubApp,
		FormatRegistry: formatReg,
		ToolRegistry:   toolReg,
		ConnectorReg:   connReg,
		EventBus:       createEventBus(cfg),
		wsStores:       newWorkspaceStores(),
		collabHub:      newCollabHub(),
	}
	installOwner = s
	s.wsStores.workspaceAt = s.workspaceAt

	// Build the at-rest secrets cipher once (also seals the short-lived access
	// tokens of a fresh sign-in). An invalid/empty key is pass-through.
	if cipher, cerr := crypto.NewCipher(cfg.SecretsKey); cerr != nil {
		slog.Error("invalid secrets key; secret values stored unencrypted", "error", cerr)
	} else {
		s.secretsCipher = cipher
	}

	// Initialize session state store (Redis or in-memory).
	if cfg.RedisURL != "" {
		rs, err := NewRedisSessionStore(cfg.RedisURL, cfg.RedisPassword)
		if err != nil {
			slog.Warn("failed to connect to Redis for session store, falling back to in-memory", "error", err)
			s.SessionStore = NewMemorySessionStore()
		} else {
			s.SessionStore = rs
			slog.Info("session store configured", "backend", "redis", "redis_url", cfg.RedisURL)
		}

		// Wire Redis hash cache for sync diff engine (Bowrain AD-009).
		redisOpts, err := redis.ParseURL(cfg.RedisURL)
		if err == nil {
			if cfg.RedisPassword != "" {
				redisOpts.Password = cfg.RedisPassword
			}
			redisClient := redis.NewClient(redisOpts)
			s.SyncCache = bowsync.NewRedisHashCache(redisClient, 30*time.Minute)
			slog.Info("sync hash cache configured", "backend", "redis")
		}
	} else {
		s.SessionStore = NewMemorySessionStore()
	}

	// Initialize credential store.
	s.CredentialStore = credentials.NewStore(credentials.DefaultPath())

	// Initialize email sender and mailer.
	s.initMailer(cfg)

	// Initialize what changes a person's email address and deletes their sign-in at
	// the configured provider. Without it, the account page offers neither.
	switch cfg.AuthProvider {
	case AuthProviderCognito:
		s.initCognitoAccount(cfg)
	default: // "keycloak" (and the empty default)
		if cfg.KeycloakAdminURL != "" {
			realm := cfg.KeycloakRealm
			if realm == "" {
				realm = "bowrain"
			}
			client, err := auth.NewKeycloakAdminClient(auth.KeycloakAdminConfig{
				BaseURL:      cfg.KeycloakAdminURL,
				Realm:        realm,
				ClientID:     cfg.KeycloakAdminClientID,
				ClientSecret: cfg.KeycloakAdminClientSecret,
			})
			if err != nil {
				slog.Warn("keycloak admin client disabled", "error", err)
			} else {
				s.IdentityAdmin = client
				s.SignInDeleter = client
			}
		}
	}

	// Initialize our own sign-in page, for a provider that supports it.
	s.signInLimits, s.signInPace = loadSignInLimits(), defaultSignInPace
	s.initSignInPage(cfg)

	// Initialize the provider-neutral CredentialManager (self-service passkey
	// management) for the configured provider, the parallel of IdentityAdmin.
	// Cognito relays the WebAuthn ceremony in-app; Keycloak hands off to its
	// account console. Gated behind PasskeysEnabled so it ships dark (nil →
	// account-security endpoints report 503 → the web Security card hides) until
	// the RP ID + upstream-token retention are verified in the environment.
	if cfg.PasskeysEnabled {
		switch cfg.AuthProvider {
		case AuthProviderCognito:
			if pool, err := auth.CognitoPoolFromIssuer(cfg.OIDCIssuerURL); err != nil {
				slog.Warn("cognito credential manager disabled", "error", err)
			} else if cm, err := auth.NewCognitoCredentialManager(context.Background(), pool); err != nil {
				slog.Warn("cognito credential manager disabled", "error", err)
			} else {
				s.CredentialManager = cm
				slog.Info("credential manager: cognito (in-app passkeys)", "region", pool.Region)
			}
		default: // "keycloak" (and the empty default)
			if cfg.OIDCIssuerURL != "" {
				// Prefer the browser-facing URL for the account-console deep link.
				issuer := cfg.OIDCPublicURL
				if issuer == "" {
					issuer = cfg.OIDCIssuerURL
				}
				s.CredentialManager = auth.NewKeycloakCredentialManager(issuer)
			}
		}
	}

	// Initialize stores from PostgreSQL DatabaseURL.
	if cfg.DatabaseURL != "" {
		pg, err := openPostgresStores(cfg.DatabaseURL)
		switch {
		case errors.Is(err, corestorage.ErrNewerDatabase):
			// A newer release migrated the database: this build must not
			// serve it at all (StartupError), unlike a store it can run
			// without.
			s.startupErr = err
		case err != nil:
			// A configured database the stores cannot open or migrate is
			// one this server cannot serve. Starting without it would pass
			// the liveness check and replace a working task with one that
			// answers every request with an error; refusing keeps the
			// previous task serving, and the next start retries the
			// migration, whose failed transaction recorded nothing.
			s.startupErr = fmt.Errorf("open PostgreSQL stores: %w", err)
		default:
			s.ContentStore = pg.Content
			// Encrypt secret columns (connector credentials, AI provider keys) at
			// rest when a key is configured (the cipher was built above and also
			// seals the provider_configs store below).
			secretsCipher := s.secretsCipher
			if pgStore, ok := pg.Content.(*bstore.PostgresStore); ok {
				pgStore.SetSecretsCipher(secretsCipher)
			}
			s.Services = service.NewServices(pg.Content, connReg, formatReg, toolReg)
			s.JobStore = pg.Job
			s.ExtractionJobStore = pg.Extraction
			s.ContextScanStore = pg.ContextScan
			s.TermProposals = pg.TermProposals
			if pgStore, ok := pg.Content.(*bstore.PostgresStore); ok {
				s.RecipeChangeStore = pgStore
			}
			s.QuotaStore = pg.Quota
			s.AIOutage = jobs.NewAIOutageStore(pg.DB)
			s.SweepStore = pg.Sweep
			s.wsStores.pgDB = pg.DB
			if pgStore, ok := pg.Content.(*bstore.PostgresStore); ok {
				s.wsStores.termsRecorder = s.termsRecorder(pgStore, pg.DB)
			}
			pgSQL := pg.DB.DB // embedded *sql.DB
			s.stopPoolLog = observe.StartDBPoolLog(pgSQL, pg.DB.Pool(), "server", time.Minute)
			// Workspace-scoped AI provider configs (Epic 004), sealed at rest with
			// the same cipher. Backs the /:ws/providers handlers.
			s.ProviderStore = bstore.NewProviderConfigStore(pgSQL, secretsCipher)
			// Workspace-scoped connector configs, sealed at rest with the same
			// cipher. Backs the /:ws/connectors handlers and boot rehydration.
			s.ConnectorConfigStore = bstore.NewConnectorConfigStore(pgSQL, secretsCipher)
			// GitHub App installation ownership, the tenancy record the
			// post-install setup endpoints gate on.
			s.ForgeInstallationStore = bstore.NewForgeInstallationStore(pgSQL)
			s.PRImpactHeads = bstore.NewPRImpactHeadStore(pgSQL)
			s.ConnectorDeliveries = bstore.NewConnectorDeliveryStore(pgSQL)
			s.DeliveryBars = bstore.NewDeliveryBarStore(pgSQL)
			s.AuditLogger = event.NewAuditLogger(pgSQL, s.EventBus)
			s.AuditOutboxRelay = event.NewAuditOutboxRelay(s.AuditLogger, 0, 0)
			s.AuditOutboxRelay.Start()
			if cfg.AuditRetentionDays > 0 {
				s.AuditRetention = event.NewAuditRetentionCleaner(
					s.AuditLogger, time.Duration(cfg.AuditRetentionDays)*24*time.Hour, 24*time.Hour)
			}
			s.EventClaims = bstore.NewEventClaimStore(pgSQL)
			s.eventClaimSweeper = event.NewEventClaimSweeper(s.EventClaims, eventClaimMaxAge, eventClaimStale, 6*time.Hour)
			if cfg.AuditSIEMWebhookURL != "" {
				s.SIEMExporter = event.NewSIEMExporter(s.EventBus, &event.HTTPSink{URL: cfg.AuditSIEMWebhookURL}, s.eventClaims())
			}
			s.AutomationRuleStore = event.NewRuleStore(pgSQL)
			s.FlowDefStore = bstore.NewFlowDefStore(pgSQL)
			s.ReviewQueueStore = bstore.NewReviewQueueStore(pgSQL)
			s.SourceProposalStore = bstore.NewSourceProposalStore(pgSQL)
			s.NotificationStore = bstore.NewNotificationStore(pgSQL)
			s.ActivityStore = bstore.NewActivityStore(pgSQL)
			s.TaskStore = bstore.NewTaskStore(pgSQL)
			s.AutomationRunStore = bstore.NewAutomationRunStore(pgSQL)
			s.ConvergenceRunStore = bstore.NewConvergenceRunStore(pgSQL)
			s.PreferenceStore = bstore.NewPreferenceStore(pgSQL)
			s.DigestStore = bstore.NewDigestStore(pgSQL)
			s.deckSorter = s.startDeckSorter(pgSQL)
			s.shipJudge = s.startShipJudge(pgSQL)
			s.lockDB = pgSQL
			s.VoiceStore = pg.Brand
			s.KnowledgeStore = pg.Knowledge
			s.GraphStore = pg.GraphStore
			s.BillingStore = pg.Billing
			s.PlatformConfig = platformconfig.NewService(pg.PlatformConfig, platformConfigDefaults(cfg))
			if cfg.JWTSecret != "" {
				s.AuthStore = pg.Auth
				s.Services.Auth = service.NewAuthService(pg.Auth, cfg.JWTSecret)
			}
		}
	}

	// What the server stored under its writer name before it marked its own
	// objects is never admitted; the rows of those workspaces are rebuilt from
	// admitted operations alone (resetUnmarkedRows).
	s.resetUnmarkedRows()

	// Projects created before each was born with a log get one, and their
	// workspaces' rows are rebuilt from the admitted operations of the logs
	// (openProjectLogs).
	s.openUnboundProjectLogs()

	// The profiles kept under server ids before profile ids were name slugs
	// stay in voice_profiles_legacy for reference. None is written into a log
	// or a row on the server's account: a voice manager's push or edit brings
	// a profile back.

	// The runs, the automations and the subscriptions to events ask whether a
	// workspace may be changed (paymentOpen), so the client is there before them.
	if cfg.StripeSecretKey != "" {
		s.StripeClient = billing.NewStripeClient(cfg.StripeSecretKey, cfg.StripeOptions...)
	}

	// Always provide a platform settings service; env-only (no persistence) when
	// no DB store initialized, so every reader can call it unconditionally.
	if s.PlatformConfig == nil {
		s.PlatformConfig = platformconfig.NewService(nil, platformConfigDefaults(cfg))
	}
	if err := s.PlatformConfig.Refresh(context.Background()); err != nil {
		slog.Warn("platform_config: initial load failed (serving env defaults)", "error", err)
	}
	// Apply the admin's circuit-breaker thresholds. A failed load above leaves
	// this at the compiled-in defaults, which is the correct fallback: breakers
	// must work on an un-provisioned instance, not wait for configuration.
	resilience.Default().Configure(s.PlatformConfig.ResilienceOverrides())

	// Initialize job queues if SQS is configured. The extraction queue feeds
	// the auto-extract automation (AD-013/AD-015): triggerAutoExtract enqueues
	// here and bowrain-worker's extraction worker consumes.
	switch {
	case jobs.SQSConfigured():
		sqsOpts := jobs.SQSOptionsFromEnv()
		if q, err := jobs.NewSQSQueue(context.Background(), sqsOpts, jobs.SQSTranslationQueue); err != nil {
			slog.Warn("failed to connect to SQS translation queue", "error", err)
		} else {
			s.JobQueue = q
		}
		if eq, err := jobs.NewSQSQueue(context.Background(), sqsOpts, jobs.SQSExtractionQueue); err != nil {
			slog.Warn("failed to connect to SQS extraction queue", "error", err)
		} else {
			s.ExtractionQueue = eq
		}
		if bq, err := jobs.NewSQSQueue(context.Background(), sqsOpts, jobs.SQSContextScanQueue); err != nil {
			slog.Warn("failed to connect to SQS brand-scan queue", "error", err)
		} else {
			s.ContextScanQueue = bq
		}
	}

	// Initialize blob storage (Bowrain AD-007).
	s.initBlobStore(cfg)
	if content, ok := s.ContentStore.(*bstore.PostgresStore); ok {
		content.SetFileCheck(func(ctx context.Context, key string) (bool, error) {
			if s.BlobStore == nil {
				return true, nil
			}
			return s.BlobStore.Exists(ctx, key)
		})
	}

	// Wrap ContentStore with EventEmittingStore so all mutations publish events.
	if s.ContentStore != nil {
		s.ContentStore = event.NewEventEmittingStore(s.ContentStore, s.EventBus)
		// Update Services to use the wrapped store.
		if s.Services != nil {
			s.Services = service.NewServices(s.ContentStore, connReg, formatReg, toolReg)
			if s.AuthStore != nil && cfg.JWTSecret != "" {
				s.Services.Auth = service.NewAuthService(s.AuthStore, cfg.JWTSecret)
				s.Services.Auth.SetAdmission(s.admitMember)
				s.Services.Auth.OnEmailChange(s.tellFormerAddress)
			}
		}
	}

	// Rehydrate persisted connectors into the (now-final) ConnectorService so
	// remote connectors and their credentials survive a restart. Fail-soft per
	// connector; never aborts boot. Startup wiring, no request context exists.
	s.rehydrateConnectors(context.Background())
	s.checkConnectorUse()

	// Wire up automation engine with run manager (Bowrain AD-013).
	s.runHub = newAutomationRunHub()

	s.runManager = s.newRunManager()
	s.AutomationEngine = event.NewAutomationEngine(s.EventBus, s.runManager.Execute)
	s.AutomationEngine.SetEventClaims(s.eventClaims())
	s.AutomationEngine.SetGate(s.automationMayRun)
	s.registerDefaultAutomations()

	// Server-side convergence (strategy 2026-07-kapi-up doc 03): the run engine
	// plus the on-push policy that replaces the retired auto-translate-on-push
	// automation. A completed push starts a convergence run for on-push
	// projects; manual projects converge only on demand (kapi up / REST).
	if s.ConvergenceRunStore != nil {
		s.convergence = newConvergenceOrchestrator(s)
		// Take the streams with work, including the views a stopped server
		// left open, and keep taking them as work is marked.
		s.convergence.StartReconciler()
		// Alert on, probe, and recover from the platform's AI outage, and
		// release held work when its gate opens.
		s.convergence.StartHoldMonitor()
		s.subscribeConvergeOnPush()
		s.subscribeForgeDelivery()
		// Governed review → delivery continuation (RV-B): when a project's review
		// queue empties, review.completed starts a completing run so approved
		// content ships with no extra user action. Durable, like the two above.
		s.subscribeReviewCompletion()
		// Review loop fan-out to translations (RV-E): when a term/concept is marked
		// forbidden or a brand rule is promoted, re-check existing reviewed targets
		// and pull the violating ones back into the review queue. Durable, and
		// deliberately does not start a run, it only re-queues; the human (or bulk
		// approve-passing) re-drives completion through the path wired above.
		s.subscribeReviewRecheck()
	}

	// Unclaimed-project purge: periodically remove the expired projects the
	// anonymous-create flow leaves behind (handlers_claim.go), with their claim
	// records. A claimed project stays. The deletions run through the
	// event-emitting content store wired above.
	if s.AuthStore != nil && s.ContentStore != nil && s.wsStores.pgDB != nil {
		s.unclaimedPurger = jobs.NewUnclaimedProjectPurger(jobs.UnclaimedPurgeConfig{
			Lister:   jobs.NewPgUnclaimedLister(s.wsStores.pgDB),
			Records:  s.AuthStore,
			Projects: s.ContentStore,
			Interval: time.Hour,
		})
	}

	if overlays, ok := store.Overlays(s.ContentStore); ok {
		s.overlaySweeper = jobs.NewOverlayIdleSweeper(jobs.OverlaySweepConfig{List: overlays, Delete: s.ContentStore})
	}
	s.startPendingCarrySweep()
	s.startPastRules()

	// Wire up activity recorder (Bowrain AD-014).
	if s.ActivityStore != nil {
		var opts []event.ActivityRecorderOption
		if s.ContentStore != nil {
			opts = append(opts, event.WithProjectWorkspaces(&contentStoreWorkspaceResolver{store: s.ContentStore}))
		}
		s.ActivityRecorder = event.NewActivityRecorder(s.ActivityStore, s.EventBus, opts...)
	}

	// Wire up the unified change-event relay. It attaches to the bus per
	// instance (SubscribeAll) and forwards events to locally-connected web
	// (SSE) and desktop (gRPC WatchProject) clients. The resolver lets
	// workspace-scoped SSE clients receive events for any of their projects.
	if s.EventBus != nil {
		var resolver event.ProjectWorkspaceResolver
		if s.ContentStore != nil {
			resolver = &contentStoreWorkspaceResolver{store: s.ContentStore}
		}
		s.changeRelay = event.NewChangeRelay(s.EventBus, resolver)

		// Fan-out: when instance-wide platform config changes in ctrl (on any
		// server/worker), every instance reloads its cached settings so the
		// change propagates cluster-wide without a redeploy. Subscribe (not
		// SubscribeGroup) so all instances react. Fine-to-miss: this only
		// refreshes a cache that is loaded fresh at startup and re-read on the
		// next change event, no state advances here, so an event lost during a
		// rollover cannot strand work.
		if s.PlatformConfig != nil && s.PlatformConfig.Persistent() {
			s.EventBus.Subscribe(platev.EventPlatformConfigChanged, func(platev.Event) {
				if err := s.PlatformConfig.Refresh(context.Background()); err != nil {
					slog.Warn("platform_config: reload after change event failed", "error", err)
					return
				}
				// Re-apply breaker thresholds from the new config. This is the
				// path that makes the ctrl kill switch immediate on every
				// instance rather than a redeploy away.
				resilience.Default().Configure(s.PlatformConfig.ResilienceOverrides())
			})
		}
	}

	// Wire up notification dispatcher (Bowrain AD-014).
	if s.NotificationStore != nil {
		// targetFn resolves which users should receive a project event notification.
		// It queries workspace members (excluding the actor who triggered the event).
		var targetFn event.NotificationTarget
		if s.AuthStore != nil {
			targetFn = s.resolveNotificationTargets
		}
		s.NotificationDispatcher = event.NewNotificationDispatcher(
			s.EventBus, s.NotificationStore, s.PreferenceStore, targetFn)

		// Wire immediate email delivery for high-priority notifications, and
		// the assignment email for tasks marked high or urgent.
		if s.Mailer != nil && s.AuthStore != nil {
			s.NotificationDispatcher.SetMailer(
				event.NewMailerAdapter(s.Mailer, s.AuthStore, cfg.AppPublicURL))
		}
		if s.ContentStore != nil {
			s.NotificationDispatcher.SetProjectResolver(s.notifiedProject)
		}
		if s.AuthStore != nil {
			// Tasks are keyed by workspace id, while links and notification
			// preferences use the slug.
			s.NotificationDispatcher.SetWorkspaceSlugResolver(
				func(ctx context.Context, workspaceID string) (string, error) {
					ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
					if err != nil {
						return "", err
					}
					if ws == nil {
						return "", nil
					}
					return ws.Slug, nil
				})
		}

		// A failed job summons the person waiting on it. Separate from the
		// dispatcher's generic event map on purpose: that map fans out to every
		// member of the job's project, and a failure goes to whoever asked for
		// the work. See job_failure_summons.go.
		s.subscribeJobFailures()
		// A refused draft label on a pull request tells the project's
		// managers, whom the check on the pull request never names.
		s.subscribeDraftLabelRefusals()
	}
	// A source approval a push sent for review opens a task for the people
	// who may decide it, notified when the dispatcher is wired.
	s.subscribeSourceApprovalProposals()
	s.recordSourceApprovalLapses()

	// Wire up digest workers (Bowrain AD-014).
	if s.DigestStore != nil && s.Mailer != nil && s.AuthStore != nil {
		// The daily digests that are due go out once an hour.
		s.DailyDigestWorker = event.NewDigestWorker(
			s.NotificationStore, s.DigestStore, s.Mailer, s.digestRecipient, cfg.AppPublicURL,
			bstore.DigestDaily, 1*time.Hour,
		)
		s.DailyDigestWorker.Start()

		// The weekly digests that are due go out every six hours.
		s.WeeklyDigestWorker = event.NewDigestWorker(
			s.NotificationStore, s.DigestStore, s.Mailer, s.digestRecipient, cfg.AppPublicURL,
			bstore.DigestWeekly, 6*time.Hour,
		)
		s.WeeklyDigestWorker.Start()
	}

	// Wire up progress milestone tracker (Bowrain AD-014).
	if s.ContentStore != nil && s.NotificationDispatcher != nil {
		s.progressTracker = event.NewProgressTracker(s.ContentStore, s.NotificationDispatcher, s.EventBus)
	}

	// Wire up push completion tracker (Bowrain AD-014).
	if s.EventBus != nil && s.JobStore != nil {
		s.pushCompletionTracker = event.NewPushCompletionTracker(
			s.EventBus, s.JobStore, s.ExtractionJobStore, s.ContentStore,
			event.WithEventClaims(s.eventClaims()),
		)
		if s.AutomationRunStore != nil {
			s.pushCompletionTracker.SetRunStore(s.AutomationRunStore)
		}
	}

	// Wire up step completion tracker (Bowrain AD-013).
	if s.AutomationRunStore != nil && s.ExtractionJobStore != nil {
		s.stepCompletionTracker = event.NewStepCompletionTracker(s.AutomationRunStore, s.ExtractionJobStore)
		s.stepCompletionTracker.SetRunNotifier(s.runHub)
		if s.BillingHooks != nil {
			s.stepCompletionTracker.SetBillingHooks(s.BillingHooks)
		}
		if pgQuota, ok := s.QuotaStore.(*jobs.QuotaStoreDB); ok {
			s.stepCompletionTracker.SetQuotaStore(pgQuota)
		}
	}

	// Wire up run retention cleaner (Bowrain AD-013): delete runs older than 30 days, check daily.
	if s.AutomationRunStore != nil {
		s.runRetention = event.NewRunRetentionCleaner(s.AutomationRunStore, 30*24*time.Hour, 24*time.Hour)
	}

	// Wire up graph sync if graph store is available.
	if s.GraphStore != nil {
		s.graphSyncer = platgraph.NewGraphSyncer(s.GraphStore, s.EventBus)
	}
	// The context graph is rebuilt from what a push landed, so it stays in step
	// with the content the same way `kapi up` keeps a project's own graph in
	// step with its block cache.
	s.subscribeContextGraphOnPush()
	s.subscribePushChangeSets()
	// A landed push can open or clear a quality gate, so its gates are announced
	// from the push rather than from whoever reads the project next.
	s.subscribeShipGatesOnPush()
	// A landed push can make the project's term scan due, so the server
	// starts it rather than waiting for someone to ask.
	s.subscribeTermScanOnPush()
	s.subscribeSourceCheck()
	s.subscribeReachOnPush()
	// A stream that drafted translations and went quiet is followed by the
	// review plan's settle pass, when the policy in force leaves them to the
	// checks.
	s.subscribeSettleAfterRun()
	// The stream activity events create review tasks and announce ship
	// gates (convergence_consumers.go).
	s.subscribeConvergenceConsumers()
	// Tasks whose work is done close by themselves (task_settle.go).
	s.subscribeTaskSettle()
	s.subscribePendingCarries()
	// The review plan and the review inbox read a snapshot of each
	// project's counts, recomputed in the background after changes.
	s.startPlanSnapshots(defaultPlanSnapshotConfig)
	// A completed term scan or a new target language can leave concepts with
	// no term in a target language, so the server proposes them.
	s.subscribeTermProposals()

	// Initialize MCP server for voice + agent tools when stores are available.
	if s.VoiceStore != nil {
		ms, err := s.newMCPServer()
		if err != nil {
			slog.Warn("failed to initialize MCP server", "error", err)
		} else {
			s.mcpServer = ms
		}
	}

	// Wire Stripe's webhooks (Bowrain AD-018).
	if s.StripeClient != nil {
		if s.BillingStore != nil {
			s.WebhookHandler = s.newWebhookHandler(s.StripeClient, cfg.StripeWebhookSecret)
			// PostHog wiring deferred to after PostHog init below.
		}
		slog.Info("Stripe billing enabled")
	}
	if s.sandboxAccount = s.openSandboxAccount(cfg.StripeSandbox); s.sandboxAccount != nil {
		slog.Info("the Stripe sandbox is available for the workspaces that test payment")
	}
	// It needs the settings of the platform and the Stripe client.
	if err := s.applyWorkspacePlan(); err != nil {
		s.startupErr = err
	}

	// Initialize PostHog client (Bowrain AD-018).
	if cfg.PostHogAPIKey != "" {
		host := cfg.PostHogHost
		if host == "" {
			host = analytics.DefaultHost
		}
		phClient, err := analytics.NewPostHogClient(cfg.PostHogAPIKey, host, s.usageDataConsent)
		if err != nil {
			slog.Warn("failed to init PostHog client, analytics disabled", "error", err)
		} else {
			s.PostHogClient = phClient
			slog.Info("PostHog analytics enabled")
		}
	}

	// Wire PostHog to webhook handler now that both are initialized.
	if s.PostHogClient != nil && s.WebhookHandler != nil {
		s.WebhookHandler.SetEventTracker(s.PostHogClient)
	}

	// Wire PostHog into the service layer so domain events (flow runs,
	// connector publishes, workspace/member/project lifecycle) emit regardless
	// of the transport that invoked them (epic 018 workstream D).
	if s.PostHogClient != nil && s.Services != nil {
		s.Services.SetEventTracker(s.PostHogClient)
	}

	s.wireFlowAIProvider()

	// Initialize admin OIDC verifier (Bowrain AD-018).
	if cfg.AdminOIDCIssuerURL != "" && cfg.AdminOIDCClientID != "" {
		// Startup wiring, no request context exists yet.
		ctx := context.Background()
		verifier, err := auth.NewOIDCVerifier(ctx, cfg.AdminOIDCIssuerURL, cfg.AdminOIDCClientID)
		if err != nil {
			slog.Warn("failed to init admin OIDC verifier, admin API disabled", "error", err)
		} else {
			s.AdminVerifier = verifier
			// Access token verifier skips audience check (Keycloak uses aud="account").
			accessVerifier, err := auth.NewOIDCAccessTokenVerifier(ctx, cfg.AdminOIDCIssuerURL)
			if err != nil {
				slog.Warn("failed to init admin access token verifier", "error", err)
			} else {
				s.AdminAccessVerifier = accessVerifier
			}
			slog.Info("admin OIDC verifier enabled", "issuer", cfg.AdminOIDCIssuerURL)
		}
	}

	// Build billing hooks for credit deduction + Stripe meter reporting (Bowrain AD-018).
	// Must be after Stripe client init so StripeClient is available.
	if s.BillingStore != nil {
		// The emails about credits and payments. Nil when this server sends none.
		notifier := s.billingNotifier()

		// Wire notifier to webhook handler.
		if s.WebhookHandler != nil && notifier != nil {
			s.WebhookHandler.SetNotifier(notifier)
		}
		if s.sandboxAccount != nil && notifier != nil {
			s.sandboxAccount.webhooks.SetNotifier(notifier)
		}

		billingHooks := &billing.UsageHooks{
			Store:    s.BillingStore,
			Stripe:   s.StripeClient, // may be nil; hooks handle that
			Notifier: notifier,
			Gate:     s.writeGate(),
		}

		if s.sandboxAccount != nil {
			billingHooks.SandboxStripe = s.sandboxAccount.client
		}

		s.BillingHooks = billingHooks
	}
	s.startBillingEmails()
	s.startWithdrawals()

	return s
}

// configureIPExtractor pins echo's RealIP resolution to the client address
// appended by our trusted reverse proxy, closing the X-Forwarded-For spoofing
// hole that would otherwise let a client forge its per-IP identity.
//
// Deployment assumption: the server runs behind EXACTLY ONE trusted reverse
// proxy (Caddy on the box, or a cloud ALB). That proxy overwrites/append the
// real client IP as the right-most X-Forwarded-For hop; anything to its left is
// client-controlled and untrusted. echo.ExtractIPFromXFFHeader walks the header
// right-to-left, skipping trusted hops, and returns the first UNtrusted IP,
// i.e. exactly the address the proxy appended.
//
// Trust set: loopback + link-local + private ranges (echo defaults, covers a
// same-box Caddy or an ALB on a private subnet) plus any extra CIDRs from
// BOWRAIN_TRUSTED_PROXIES (comma/space-separated), for a proxy that presents a
// non-private source address. Invalid CIDRs are logged and skipped.
//
// c.Scheme() believes X-Forwarded-Proto from the same trust set, for the URLs
// requestBaseURL builds.
func configureIPExtractor(e *echo.Echo) {
	opts := []echo.TrustOption{
		echo.TrustLoopback(true),
		echo.TrustLinkLocal(true),
		echo.TrustPrivateNet(true),
	}
	for _, cidr := range parseTrustedProxyCIDRs(os.Getenv("BOWRAIN_TRUSTED_PROXIES")) {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			slog.Warn("ignoring invalid BOWRAIN_TRUSTED_PROXIES entry", "value", cidr, "error", err)
			continue
		}
		// Reject a default-route (/0) trust range. Trusting 0.0.0.0/0 or ::/0
		// makes EVERY hop trusted, so ExtractIPFromXFFHeader returns the
		// left-most (fully client-controlled) X-Forwarded-For entry, reopening
		// the XFF-spoofing hole this extractor exists to close (rate-limit key
		// forgery, audit-IP forgery, /metrics bypass). This is the one
		// misconfiguration that fails OPEN, so drop it with a loud warning.
		if ones, _ := ipNet.Mask.Size(); ones == 0 {
			slog.Warn("ignoring default-route BOWRAIN_TRUSTED_PROXIES entry (would trust all hops and reopen XFF spoofing)",
				"value", cidr)
			continue
		}
		opts = append(opts, echo.TrustIPRange(ipNet))
	}
	e.IPExtractor = echo.ExtractIPFromXFFHeader(opts...)
	e.SchemeExtractor = echo.ExtractSchemeFromHeaders(opts...)
}

// parseTrustedProxyCIDRs splits a comma/whitespace-separated list of CIDR
// ranges, dropping empty tokens.
func parseTrustedProxyCIDRs(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// SetupRoutes registers all API routes on the Echo instance.
func (s *Server) SetupRoutes(e *echo.Echo) {
	// Trust the client IP only as far as the reverse proxy in front of us.
	// Every per-IP control below (login/refresh/device/anonymous/AI rate
	// limits, the claim-email cap, the /metrics private-IP gate) keys on
	// c.RealIP(); without a configured IPExtractor echo would trust the
	// leftmost, client-controlled X-Forwarded-For / X-Real-IP value, so any of
	// them is bypassable by spoofing that header. Configuring the extractor
	// pins RealIP to the address our trusted proxy appended (the right-most XFF
	// hop), which the client cannot forge.
	configureIPExtractor(e)

	// Single, consistent error handler: unified ErrorResponse envelope, a
	// "reference" (request ID) on every error, no internal-detail leakage on
	// 5xx, and the Sentry capture seam. Replaces Echo's default handler.
	e.HTTPErrorHandler = s.httpErrorHandler

	// Echo's own messages (a write to a committed response) go through the
	// server's logger. Request bodies decode as requestJSONSerializer says.
	e.Logger = slog.Default()
	e.JSONSerializer = requestJSONSerializer{}
	e.Binder = &streamBinder{}

	// Middleware, order matters:
	// 1. Request ID (propagate/generate correlation ID)
	// 2. Structured request logging (includes request_id)
	// 3. Prometheus metrics
	// 4. Sentry transaction, after the request id it tags itself with, and
	//    before Recover so a recovered panic is still recorded on it
	// 5. Recovery, requests their client ended, body limit, CORS
	// 6. Security response headers
	e.Use(observe.RequestIDMiddleware())
	e.Use(observe.RequestLogMiddleware(slog.Default(), observe.RequestLogConfig{
		DefaultLevel:     slog.LevelInfo,
		ClientErrorLevel: slog.LevelWarn,
		ServerErrorLevel: slog.LevelError,
		SkipPaths:        []string{"/api/v1/health", "/metrics"},
	}))
	// Response-size histograms are opted in for the two payload-hot endpoints
	// (workspace project list, translation dashboard) so payload-shape
	// regressions there show up in Prometheus alongside the duration series.
	e.Use(observe.MetricsMiddleware(
		"/api/v1/:ws/projects",
		"/api/v1/:ws/:id/dashboard/:ref",
	))
	// One Sentry transaction per request. sentry-go does not auto-instrument, so
	// without this the traces sample rate the deployment sets samples nothing,
	// see observe/tracing.go. No-op when Sentry is unconfigured.
	e.Use(observe.TracingMiddleware())
	e.Use(recoverPanics())
	// Inside the log, the metrics and the trace, which record its status.
	e.Use(endLeftRequests())
	e.Use(limitBodies())
	e.Use(s.cors())
	// Baseline response headers (nosniff, frame policy, referrer policy, HSTS
	// over TLS, and a content policy for this server's own responses). Runs
	// after CORS so a preflight carries them too, and before every handler, so a
	// handler that needs a different policy, the document previews, the SPA in
	// development, overrides it rather than adding it.
	e.Use(securityHeaders())
	// No request may name the stream value that holds retired items.
	e.Use(refuseReservedStream())

	// Per-IP throttle knobs (env-overridable) used across the abuse-prone
	// public and pre-auth routes below.
	rl := loadRateLimitDefaults()
	s.claimEmailLimiter = newHourlyIPLimiter(rl.ClaimEmailPerHour)

	// Prometheus metrics endpoint. Gated (not public): a bearer token when
	// BOWRAIN_METRICS_TOKEN is set, otherwise restricted to loopback/private
	// source IPs so an in-cluster scraper works while external clients (via the
	// ingress, presenting a public RealIP) are refused.
	e.GET("/metrics", echo.WrapHandler(promhttp.Handler()),
		MetricsAccessMiddleware(os.Getenv("BOWRAIN_METRICS_TOKEN")))

	// pprof endpoints are served on a separate localhost-only listener
	// (see observe.StartPprofServer in main.go).

	// API v1 routes
	v1 := e.Group("/api/v1")

	// Public endpoints (no auth).
	v1.GET("/health", s.HandleHealth)
	v1.GET("/ready", s.HandleReady)
	v1.GET("/info", s.HandleInfo)
	v1.GET("/tools/:name/schema", s.HandleGetToolSchema)
	v1.GET("/config", s.HandleGetPublicConfig)

	// Public per-project ship-status feed (D-3): the hosted twin of `kapi status
	// --ship --emit ship.json`, byte-shape-identical so @neokapi/i18n-react's
	// loadShipStatus consumes it without a second code path. No auth, a language
	// picker on a public site reads it, and off unless the project opts in
	// (ShipFeedProperty), because a public feed is a disclosure. `?stream=`
	// selects a stream; the project's default otherwise.
	v1.GET("/projects/:id/ship.json", s.HandlePublicShipManifest)

	// Authenticated mode: auth routes, protected endpoints, workspace management.
	if s.Config.JWTSecret != "" {
		// Anonymous project creation (no auth required), IP-throttled: it
		// writes a project + claim token (and optionally sends an email) with no
		// credential, so it is a prime abuse target.
		v1.POST("/projects/anonymous", s.HandleCreateAnonymousProject,
			RateLimitByIP(rl.AnonPerMin, rl.AnonBurst))

		// Shared per-IP throttle for the unauthenticated / pre-auth token
		// endpoints (login, refresh, and every leg of the device flow, start,
		// verify, poll). One bucket across them so a client cannot fan a
		// brute-force / token-mint flood across endpoints; verify and poll are
		// in it because together they are what turns a guessed user code into a
		// session. OIDC redirect callbacks are intentionally excluded, they
		// carry provider state and must not be dropped.
		authThrottle := newIPThrottle(rl.AuthPerMin, rl.AuthBurst)
		authLimit := authThrottle.middleware(nil)

		// The device poll is a loop, not a one-shot: the CLI calls it every few
		// seconds until the browser leg finishes. A throttled poll therefore has
		// to say "wait longer" in the device flow's own vocabulary (RFC 8628
		// slow_down); the generic throttle error reads as fatal to the client,
		// which would abandon a sign-in that was going fine. Same bucket, so the
		// throttle still holds, only the way it answers changes.
		pollLimit := authThrottle.middleware(func(c *echo.Context) error {
			c.Response().Header().Set("Retry-After", "5")
			return apiErr(c, http.StatusTooManyRequests, "slow_down")
		})

		// Public auth routes (no token required)
		authGroup := v1.Group("/auth")
		authGroup.POST("/device/start", s.HandleDeviceAuthStart, authLimit)
		authGroup.POST("/device/poll", s.HandleDeviceAuthPoll, pollLimit)
		authGroup.POST("/refresh", s.HandleTokenRefresh, authLimit)
		authGroup.GET("/login", s.HandleAuthLogin, authLimit)
		authGroup.GET("/callback", s.HandleAuthCallback)
		authGroup.POST("/callback", s.HandleAuthCallback)
		authGroup.GET("/desktop/login", s.HandleDesktopLogin)
		authGroup.GET("/desktop/callback", s.HandleDesktopCallback)
		// A native client redeems its one-time sign-in code here with the PKCE
		// verifier; the tokens travel only in this response body.
		authGroup.POST("/desktop/token", s.HandleDesktopTokenExchange, authLimit)

		// Our own sign-in page. One sign-in makes about six requests, and the people of one
		// office share an address, so the page has a wider throttle of its own. The limits
		// that matter for codes are in signin_limits.go.
		s.signInRoutes(authGroup.Group("/signin", RateLimitByIP(rl.SignInPerMin, rl.SignInBurst)))

		// Device verification page (user opens in browser)
		authGroup.GET("/device/verify", s.HandleAuthCallback, authLimit)
		authGroup.POST("/device/verify", func(c *echo.Context) error {
			return s.handleDeviceVerification(c, c.FormValue("user_code"))
		}, authLimit)
		authGroup.GET("/device/callback", s.HandleDeviceAuthCallback)

		if s.Config.AllowInsecureDeviceAuth {
			slog.Warn("device authorization mounted with INSECURE direct approval: " +
				"/device/verify approves a pending device for the identity the request names, " +
				"with no identity-provider check. Do NOT use in production.")
		}

		// Back-channel logout (called server-to-server by Keycloak, unauthenticated)
		authGroup.POST("/backchannel-logout", s.HandleBackChannelLogout)

		// Slug availability check, public; reused by onboarding and the
		// profile rename form. Format and reservation rules enforced here
		// rather than the client.
		authGroup.GET("/check-slug", s.HandleCheckSlug)

		// Display-only identity probe, intentionally OUTSIDE the auth-required
		// group: it resolves the session cookie itself and always answers 200
		// ({authenticated:false} when there is none). The same-site marketing
		// landing reads it cross-origin (credentialed CORS) to render the
		// signed-in CTA. It returns only display fields, never a token.
		// siteCORSConfig opens this route, and no other, to that origin.
		authGroup.GET("/whoami", s.HandleAuthWhoami)

		// Email-change confirmation, token-authenticated, intentionally
		// outside the JWT-protected group so the link works in any browser
		// session (incl. one without an active Bowrain login).
		authGroup.POST("/email/confirm", s.HandleConfirmEmailChange)

		// Protected auth routes (require valid token)
		authProtected := authGroup.Group("")
		authProtected.Use(AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		authProtected.GET("/me", s.HandleAuthMe)
		authProtected.PATCH("/me", s.HandleUpdateMe)
		authProtected.GET("/me/onboarding", s.HandleGetOnboarding)
		// The languages waiting for the caller's review across workspaces.
		authProtected.GET("/me/review", s.HandleReviewInbox)
		authProtected.POST("/me/onboarding", s.HandleCompleteOnboarding)
		authProtected.GET("/me/email", s.HandleGetEmailChange)
		authProtected.POST("/me/email", s.HandleRequestEmailChange)
		authProtected.DELETE("/me/email", s.HandleCancelEmailChange)
		authProtected.POST("/me/email/code", s.HandleConfirmEmailCode)
		authProtected.POST("/me/terms", s.HandleAcceptTerms)
		// Whether the apps and the server may send how the caller uses Bowrain.
		authProtected.PUT("/me/usage-data", s.HandleAnswerUsageData)
		authProtected.POST("/me/usage-data/ask", s.HandleAskUsageData)
		authProtected.GET("/me/github", s.HandleGetGitHubAccount)
		authProtected.GET("/me/github/link-url", s.HandleGitHubLinkURL)
		authProtected.POST("/me/github", s.HandleLinkGitHubAccount)
		authProtected.DELETE("/me/github", s.HandleUnlinkGitHubAccount)
		authProtected.POST("/logout", s.HandleAuthLogout)
		authProtected.POST("/token/exchange", s.HandleTokenExchange)

		// Account self-service (Security section): passkey management via the
		// provider-neutral CredentialManager. Cookie-authenticated (CSRF gate on
		// the POST/DELETE routes is enforced by AuthMiddleware); state-changing
		// IdP calls run server-side with a user-scoped access token minted on
		// demand from the retained upstream refresh token, no IdP token reaches
		// the browser.
		accountGroup := v1.Group("/account")
		accountGroup.Use(AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		accountGroup.GET("/security", s.HandleAccountSecurity)
		// A fresh sign-in (top-level browser GET navigations, cookie-authenticated,
		// CSRF-exempt). The person reads what it returns, so it is always a page.
		elevateGroup := v1.Group("/account/security/elevate")
		elevateGroup.Use(s.sessionEndedPage, AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		elevateGroup.GET("", s.HandleSecurityElevate)
		elevateGroup.GET("/callback", s.HandleSecurityElevateCallback)
		accountGroup.GET("/passkeys", s.HandleListPasskeys)
		accountGroup.POST("/passkeys/register/start", s.HandleRegisterStart)
		accountGroup.POST("/passkeys/register/finish", s.HandleRegisterFinish)
		accountGroup.DELETE("/passkeys/:id", s.HandleDeletePasskey)
		accountGroup.GET("/deletion", s.HandleGetAccountDeletion)
		accountGroup.POST("/deletion", s.HandleDeleteAccount)

		// Per-IP throttles for invite and AI-consuming routes (env-overridable).
		// Shared instances so all invite routes / all AI routes each draw from a
		// single per-IP bucket.
		inviteLimit := RateLimitByIP(rl.InvitePerMin, rl.InviteBurst)
		aiLimit := RateLimitByIP(rl.AIPerMin, rl.AIBurst)

		// Project claim and invite acceptance (auth required, no workspace).
		jwtProtected := v1.Group("")
		jwtProtected.Use(AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		jwtProtected.POST("/projects/claim", s.HandleClaimProject)
		jwtProtected.POST("/join/:code", s.HandleAcceptInvite, inviteLimit)

		// Flat sync routes for unclaimed projects (claim-token or JWT auth).
		// Bowrain AD-011: /api/v1/projects/:id/sync/:ref/*
		if s.AuthStore != nil {
			syncRateLimit := RateLimitSyncPush(10, 3)
			// Chunk uploads need their own, more generous per-project bucket: one
			// push streams many 2 MiB chunks, so the commit cap would throttle a
			// legitimate large push. Without any cap an authenticated client can
			// upload chunks that are never committed (no manifest ⇒ the worker's
			// sweep never sees them) and grow blob storage unbounded; this bounds
			// the rate. The durable backstop is a bucket TTL in bowrain-infra.
			chunkRateLimit := RateLimitSyncPush(600, 120)
			flatSyncGroup := v1.Group("/projects/:id/sync/:ref")
			flatSyncGroup.Use(ClaimOrAuthMiddleware(s.Config.JWTSecret, s.AuthStore, s.openClaim))
			// Resolve the principal (claim-token grant, project membership, or
			// the project's workspace role, narrowed by an API token's scopes)
			// so the sync handlers' permission checks enforce rather than fail
			// open, and a scoped token cannot push or pull past its scopes.
			flatSyncGroup.Use(s.ProjectAccessMiddleware())
			flatSyncGroup.Use(s.WriteGateMiddleware())
			flatSyncGroup.GET("/pull", s.HandleSyncPull)
			flatSyncGroup.GET("/ref", s.HandleSyncRef)
			flatSyncGroup.GET("/blocks", s.HandleSyncGetBlocks)
			flatSyncGroup.GET("/status", s.HandleSyncPushStatus)
			flatSyncGroup.GET("/tree", s.HandleSyncTree)
			flatSyncGroup.POST("/tree", s.HandleSyncTree)
			flatSyncGroup.POST("/wordings", s.HandleSyncWordings)
			flatSyncGroup.GET("/blobs/:key", s.HandleBlobDownload)
			flatSyncGroup.POST("/push/init", s.HandleSyncPushInit)
			flatSyncGroup.POST("/push/uploads", s.HandleSyncPushUploads)
			flatSyncGroup.POST("/push/commit", s.HandleSyncPushCommit, syncRateLimit)
			flatSyncGroup.PUT("/push/chunks/:uploadId/:chunkIndex", s.HandleSyncProxyChunkUpload, chunkRateLimit)
			// Retired with the protocol it belonged to, and still routed so an
			// old plugin is told to upgrade instead of reading a bare 404.
			flatSyncGroup.POST("/push/diff", s.HandleSyncPushDiffRetired)

			// Flat project-scoped convergence for unclaimed projects:
			// /api/v1/projects/:id/convergence/....
			flatProjectGroup := v1.Group("/projects")
			flatProjectGroup.Use(ClaimOrAuthMiddleware(s.Config.JWTSecret, s.AuthStore, s.openClaim))
			flatProjectGroup.Use(s.ProjectAccessMiddleware())
			flatProjectGroup.Use(s.WriteGateMiddleware())
			s.registerConvergenceRoutes(flatProjectGroup)
		}

		// Workspace collection routes: list and create (require auth).
		// Bowrain AD-011: /api/v1/workspaces (collection noun for list/create)
		wsCollectionGroup := v1.Group("/workspaces")
		wsCollectionGroup.Use(AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		wsCollectionGroup.POST("", s.HandleCreateWorkspace)
		wsCollectionGroup.GET("", s.HandleListWorkspaces)

		// Workspace-specific routes: bare slug at /:ws (require auth + membership).
		// Bowrain AD-011: /api/v1/:ws (bare workspace slug)
		wsSpecific := v1.Group("/:ws")
		wsSpecific.Use(AuthMiddleware(s.Config.JWTSecret, s.AuthStore))
		if s.AuthStore != nil {
			wsSpecific.Use(WorkspaceAccessMiddleware(s.AuthStore))
			wsSpecific.Use(MonthlyAllocationMiddleware(s.BillingStore, s.ensureStartPlan))
			// Resolve effective feature overrides (instance-wide global flags
			// under per-workspace admin grants) so PlanGuard and client-surfaced
			// entitlements honor both.
			wsSpecific.Use(FeatureOverridesMiddleware(s.BillingStore, s.PlatformConfig.GlobalFeatures))
			wsSpecific.Use(s.WriteGateMiddleware())
		}
		wsSpecific.GET("", s.HandleGetWorkspace)
		wsSpecific.PUT("", s.HandleUpdateWorkspace)
		wsSpecific.PATCH("", s.HandleUpdateWorkspace)
		wsSpecific.DELETE("", s.HandleDeleteWorkspace)
		wsSpecific.GET("/deletion", s.HandleGetWorkspaceDeletion)
		wsSpecific.GET("/members", s.HandleListMembers)
		wsSpecific.POST("/members", s.HandleAddMember)
		wsSpecific.PUT("/members/:uid/role", s.HandleUpdateMemberRole)
		wsSpecific.POST("/members/:uid/hand-over", s.HandleHandOver)
		wsSpecific.DELETE("/members/:uid", s.HandleRemoveMember)

		// Unified change-event stream (SSE), keeps web views fresh on any
		// external change (other users, kapi push, connector sync, automations).
		// Optional ?project=<id> narrows the stream to one project.
		wsSpecific.GET("/events", s.HandleWorkspaceEventsSSE)

		// Invite routes (workspace-scoped, admin/owner only). Creation is
		// IP-throttled, it can trigger an outbound invite email per call.
		wsSpecific.POST("/invites", s.HandleCreateInvite, inviteLimit)
		wsSpecific.GET("/invites", s.HandleListInvites)
		wsSpecific.DELETE("/invites/:id", s.HandleDeleteInvite)

		// Role template routes (workspace-scoped, admin/owner only for mutations).
		wsSpecific.GET("/roles", s.HandleListRoleTemplates)
		wsSpecific.POST("/roles", s.HandleCreateRoleTemplate)
		wsSpecific.PUT("/roles/:rid", s.HandleUpdateRoleTemplate)
		wsSpecific.DELETE("/roles/:rid", s.HandleDeleteRoleTemplate)

		// Governance: groups, deny rules, role overrides, separation-of-duties
		// (workspace-scoped; mutations admin/owner only).
		wsSpecific.GET("/groups", s.HandleListGroups)
		wsSpecific.POST("/groups", s.HandleCreateGroup)
		wsSpecific.DELETE("/groups/:gid", s.HandleDeleteGroup)
		wsSpecific.GET("/groups/:gid/members", s.HandleListGroupMembers)
		wsSpecific.POST("/groups/:gid/members", s.HandleAddGroupMember)
		wsSpecific.DELETE("/groups/:gid/members/:uid", s.HandleRemoveGroupMember)
		wsSpecific.GET("/groups/:gid/bindings", s.HandleListGroupBindings)
		wsSpecific.POST("/groups/:gid/bindings", s.HandleAddGroupBinding)
		wsSpecific.DELETE("/groups/:gid/bindings/:bid", s.HandleRemoveGroupBinding)
		wsSpecific.GET("/deny-rules", s.HandleListDenyRules)
		wsSpecific.POST("/deny-rules", s.HandleCreateDenyRule)
		wsSpecific.DELETE("/deny-rules/:rid", s.HandleDeleteDenyRule)
		wsSpecific.GET("/role-overrides", s.HandleListRoleOverrides)
		wsSpecific.PUT("/role-overrides/:role", s.HandleSetRoleOverride)
		wsSpecific.GET("/sod", s.HandleGetSoD)
		wsSpecific.PUT("/sod", s.HandleSetSoD)

		// API token routes (workspace-scoped, for a plan with API access).
		tokenGroup := wsSpecific.Group("/tokens")
		tokenGroup.Use(billing.PlanGuard(billing.FeatureAPIAccess))
		tokenGroup.POST("", s.HandleCreateToken)
		tokenGroup.GET("", s.HandleListTokens)
		tokenGroup.DELETE("/:id", s.HandleDeleteToken)

		s.registerWorkspaceContentRoutes(wsSpecific, aiLimit)

		// Billing routes (Bowrain AD-018, workspace-scoped)
		billingGroup := wsSpecific.Group("/billing")
		billingGroup.GET("", s.HandleGetBilling)
		billingGroup.GET("/plans", s.HandleListPlans)
		billingGroup.GET("/usage", s.HandleGetBillingUsage)
		billingGroup.GET("/model-usage", s.HandleGetBillingModelUsage)
		billingGroup.GET("/invoices", s.HandleGetInvoices)
		billingGroup.GET("/account", s.HandleGetBillingAccount)
		billingGroup.GET("/purchases", s.HandleListPurchases)
		// A preview creates nothing in Stripe, and a payment that is complete must
		// reach the workspace, so neither has a limit.
		billingGroup.POST("/preview", s.HandlePreviewPlan)
		billingGroup.POST("/payments/finish", s.HandleFinishPayment)
		// These POSTs each create or change an object in Stripe, such as a Checkout
		// session or an invoice. An owner who repeats one in a loop
		// would pile up objects and API cost, so they have a limit.
		billingGroup.POST("/checkout", s.HandleCreateCheckout, aiLimit)
		billingGroup.POST("/portal", s.HandleCreatePortal, aiLimit)
		billingGroup.POST("/buy-credits", s.HandleBuyCredits, aiLimit)
		billingGroup.POST("/payments", s.HandleOpenPayment, aiLimit)
		billingGroup.POST("/change", s.HandleChangePlan, aiLimit)
		billingGroup.POST("/cancel", s.HandleCancelPlan, aiLimit)
		billingGroup.POST("/keep", s.HandleKeepPlan, aiLimit)
		billingGroup.POST("/pay", s.HandlePayInvoice, aiLimit)
		billingGroup.POST("/withdraw", s.HandleWithdraw, aiLimit)
	}

	// Stripe webhook (no auth, signature-verified) (Bowrain AD-018).
	e.POST("/api/webhooks/stripe", s.HandleStripeWebhook)
	e.POST("/api/webhooks/stripe/sandbox", s.HandleStripeSandboxWebhook)
	// Forge push webhooks (GitHub/GitLab). Unauthenticated like the Stripe
	// hook: verified by the connector's webhook secret, not a session.
	e.POST("/api/webhooks/forge/:configID", s.HandleForgeWebhook)
	// The app-level variant: one endpoint for every repository the GitHub App
	// is installed on, verified with the app's webhook secret.
	e.POST("/api/webhooks/github-app", s.HandleGitHubAppWebhook)

	// Admin routes (admin realm auth) (Bowrain AD-018).
	//
	// Authorization model:
	//   - When an admin-realm OIDC verifier is configured, gate every admin
	//     route with AdminGuard (validates an admin-realm token).
	//   - Otherwise the routes are NOT mounted. The plain user-JWT fallback is
	//     only used when explicitly opted in via AllowInsecureAdminAuth (local
	//     dev), because that fallback performs NO admin-role check and would
	//     otherwise let any regular-user JWT/session reach impersonation,
	//     credit-grant, and plan-management handlers (privilege escalation).
	//     Critically, AdminVerifier==nil && JWTSecret!="" is the normal
	//     production state for user auth and also the state after a transient
	//     admin-OIDC discovery failure, so failing open there is unacceptable.
	mountAdmin := false
	var adminMiddleware echo.MiddlewareFunc
	switch {
	case s.AdminVerifier != nil:
		accessVerifier := s.AdminAccessVerifier
		if accessVerifier == nil {
			accessVerifier = s.AdminVerifier
		}
		// Accept either the admin BFF session cookie (with CSRF) or an admin-realm
		// Bearer token. The cookie path is the ctrl SPA's default; the Bearer
		// fallback keeps any token-based admin client working.
		adminMiddleware = s.adminAuthMiddleware(billing.AdminGuard(s.AdminVerifier, accessVerifier))
		mountAdmin = true
	case s.Config.AllowInsecureAdminAuth && s.Config.JWTSecret != "":
		slog.Warn("admin API mounted with INSECURE user-JWT auth (no admin-role check); " +
			"set BOWRAIN_ADMIN_OIDC_ISSUER_URL to enable AdminGuard. Do NOT use in production.")
		adminMiddleware = AuthMiddleware(s.Config.JWTSecret, s.AuthStore)
		mountAdmin = true
	default:
		if s.Config.JWTSecret != "" {
			slog.Info("admin API disabled: no admin OIDC verifier configured " +
				"(set BOWRAIN_ADMIN_OIDC_ISSUER_URL, or AllowInsecureAdminAuth for local dev)")
		}
	}
	// Admin BFF auth (Bowrain AD-018): the ctrl SPA runs the admin-realm OIDC
	// flow in the browser and POSTs the resulting id_token here; the server
	// verifies it and sets an HttpOnly admin session cookie (no admin token in
	// the browser). These establish/clear the session, so they are
	// unauthenticated and registered OUTSIDE the admin guard. Only wired when an
	// admin OIDC verifier exists to verify the exchanged token.
	if s.AdminVerifier != nil {
		e.POST("/api/admin/auth/exchange", s.HandleAdminAuthExchange)
		e.POST("/api/admin/auth/logout", s.HandleAdminAuthLogout)
	}

	if mountAdmin {
		adminGroup := e.Group("/api/admin", adminMiddleware)
		adminGroup.GET("/auth/me", s.HandleAdminAuthMe)
		adminGroup.GET("/workspaces", s.HandleAdminListWorkspaces)
		adminGroup.GET("/workspaces/:id", s.HandleAdminGetWorkspace)
		adminGroup.PUT("/workspaces/:id/plan", s.HandleAdminUpdatePlan)
		adminGroup.PUT("/workspaces/:id/stripe-sandbox", s.HandleAdminSetStripeSandbox)
		adminGroup.POST("/workspaces/:id/credits", s.HandleAdminGrantCredits)
		adminGroup.GET("/workspaces/:id/feature-overrides", s.HandleAdminGetFeatureOverrides)
		adminGroup.PUT("/workspaces/:id/feature-overrides", s.HandleAdminSetFeatureOverrides)
		adminGroup.GET("/workspaces/:id/notes", s.HandleAdminGetNotes)
		adminGroup.POST("/workspaces/:id/notes", s.HandleAdminAddNote)
		adminGroup.GET("/workspaces/:id/ledger", s.HandleAdminGetLedger)
		adminGroup.GET("/workspaces/:id/model-usage", s.HandleAdminGetModelUsage)
		adminGroup.GET("/ai-usage", s.HandleAdminAIUsage)
		adminGroup.POST("/workspaces/:id/impersonate", s.HandleAdminImpersonate)
		adminGroup.POST("/workspaces/:id/members", s.HandleAdminAddMember)
		adminGroup.GET("/users", s.HandleAdminListUsers)
		adminGroup.GET("/users/:id", s.HandleAdminGetUser)
		adminGroup.PUT("/users/:id/internal-account", s.HandleAdminMarkInternalAccount)
		adminGroup.GET("/metrics", s.HandleAdminGetMetrics)
		adminGroup.GET("/health", s.HandleAdminHealth)
		adminGroup.GET("/events", s.HandleAdminListEvents)
		adminGroup.GET("/audit/gaps", s.HandleAdminAuditGaps)
		adminGroup.GET("/upsells", s.HandleAdminGetUpsells)
		adminGroup.GET("/overrides", s.HandleAdminListOverrides)
		adminGroup.GET("/slug-reservations", s.HandleAdminListSlugReservations)
		adminGroup.POST("/slug-reservations/release", s.HandleAdminReleaseSlugReservation)

		// Instance-wide platform configuration (AI provider/models, signups gate,
		// maintenance banner, new-workspace defaults, global feature flags).
		adminGroup.GET("/platform", s.HandleAdminGetPlatformConfig)
		adminGroup.PUT("/platform", s.HandleAdminUpdatePlatformConfig)
		adminGroup.GET("/payment", s.HandleAdminGetPayment)
		adminGroup.PUT("/payment", s.HandleAdminSetPayment)
	}

	// MCP server (voice resources, tools, prompts via Streamable HTTP).
	if s.mcpServer != nil {
		s.mcpServer.RegisterRoutes(e)
	}

	// Web UI static file serving (development and E2E only).
	// A single handler serves static files first and falls back to index.html
	// for SPA client-side routing. Using two separate handlers (e.Static + e.GET)
	// would conflict because Echo overwrites the first GET /* with the second.
	if s.Config.WebUIDir != "" {
		e.GET("/*", func(c *echo.Context) error {
			return serveSPAFile(c, s.Config.WebUIDir)
		})
	}
}

// serveSPAFile serves a static file from the given directory, falling back to index.html
// for SPA client-side routing (isAppRoute).
//
// This path exists only in development and E2E; production builds the SPAs in
// CI and serves them from the CDN, which owns their content policy. The
// server's own policy is cleared here so the document behaves the same in both
// places, see clearCSPForSPA. The rule that no copy is kept is for the answers of
// the API, so it is cleared for these files too.
func serveSPAFile(c *echo.Context, dir string) error {
	clearCSPForSPA(c)
	c.Response().Header().Del(echo.HeaderCacheControl)

	reqPath := c.Param("*")
	if reqPath == "" {
		reqPath = "index.html"
	}
	// Resolve both base and target to absolute paths to prevent path traversal.
	baseDir, err := filepath.Abs(dir)
	if err != nil {
		return c.String(http.StatusNotFound, "not found")
	}
	filePath := filepath.Join(baseDir, filepath.Clean(reqPath))
	if !strings.HasPrefix(filePath, baseDir+string(filepath.Separator)) && filePath != baseDir {
		return c.String(http.StatusNotFound, "not found")
	}
	// Served from the directory itself: Echo's default file system resolves
	// paths against the working directory, which need not contain dir.
	root := os.DirFS(baseDir)
	if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
		rel, err := filepath.Rel(baseDir, filePath)
		if err != nil {
			return c.String(http.StatusNotFound, "not found")
		}
		return c.FileFS(filepath.ToSlash(rel), root)
	}
	if !isAppRoute(reqPath) {
		return c.String(http.StatusNotFound, "not found")
	}
	return c.FileFS("index.html", root)
}

// isAppRoute reports whether reqPath, which names no file of the bundle, is a
// page of the application. A path that ends in a name with a dot is a missing
// file, except beneath /<workspace>/p/, where an address ends in the path of a
// document. The CDN's router follows the same rule in production, so a page
// that a browser cannot open there fails in development and E2E too.
func isAppRoute(reqPath string) bool {
	parts := strings.Split(strings.TrimPrefix(reqPath, "/"), "/")
	return !strings.Contains(parts[len(parts)-1], ".") || len(parts) > 1 && parts[1] == "p"
}

// registerWorkspaceContentRoutes registers all workspace-scoped content routes
// on the given route group (mounted at /:ws).
//
// Bowrain AD-011 URL patterns:
//   - Workspace-level: /:ws/translation-memory, /:ws/terms, /:ws/providers, etc.
//   - Project collection: /:ws/projects (list/create)
//   - Project-specific: /:ws/:id (bare slug, get/update/delete)
//   - Ref-scoped content: /:ws/:id/blocks/:ref, /:ws/:id/sync/:ref, etc.
//
// Note: During migration, handlers still extract project ID via c.Param("pid")
// or c.Param("id"). Slug-to-ID resolution middleware will be added separately.
//
// aiLimit is a per-IP throttle applied to the AI-consuming routes (ai-translate,
// voice check) so a single client cannot drive unbounded provider spend.
func (s *Server) registerWorkspaceContentRoutes(g *echo.Group, aiLimit echo.MiddlewareFunc) {
	// Resolve the request's principal: the project's permissions for routes
	// with :pid or :id params, the workspace's otherwise, narrowed by an API
	// token's scopes.
	if s.AuthStore != nil {
		g.Use(s.ProjectAccessMiddleware())
	}

	// -----------------------------------------------------------------------
	// Workspace-level resources (no project context)
	// -----------------------------------------------------------------------

	// content memory CRUD, Bowrain AD-011: /:ws/translation-memory
	g.GET("/translation-memory", s.HandleGetMemoryEntries)
	g.GET("/translation-memory/count", s.HandleGetMemoryCount)
	g.POST("/translation-memory", s.HandleAddMemoryEntry)
	g.PUT("/translation-memory/:eid", s.HandleUpdateMemoryEntry)
	g.DELETE("/translation-memory/:eid", s.HandleDeleteMemoryEntry)
	g.POST("/translation-memory/bulk-delete", s.HandleBulkDeleteMemoryEntries)

	// Brand knowledge graph, Bowrain AD-021. The concept API (/:ws/concepts)
	// is the workspace terminology surface; it replaces the former /:ws/terms
	// routes, and every consumer (web, desktop, MCP) uses it. Change-sets
	// (/:ws/changesets) carry the governed-edit lifecycle.
	s.registerConceptRoutes(g)
	s.registerChangesetRoutes(g)

	// Provider configs, Bowrain AD-011: /:ws/providers
	g.GET("/providers", s.HandleListProviderConfigs)
	g.POST("/providers", s.HandleSaveProviderConfig)
	g.DELETE("/providers/:id", s.HandleDeleteProviderConfig)
	g.POST("/providers/test", s.HandleTestProviderConfig)

	// Connectors, Bowrain AD-011: /:ws/connectors (workspace-scoped, not public)
	g.GET("/connectors", s.HandleListActiveConnectors)
	// GitHub App post-install setup: mint the state that ties an installation
	// to this workspace, redeem it on the way back, then list the
	// installation's repositories and bind one to a project (creating an
	// auth:app forge connector). Everything below the claim requires the
	// workspace to already own the installation.
	g.GET("/github/sign-in-url", s.HandleGitHubSignInURL)
	g.POST("/github/sign-in", s.HandleGitHubSignIn)
	g.GET("/github/installations/:installationID/repositories", s.HandleListInstallationRepos)
	g.POST("/github/installations/:installationID/repositories", s.HandleBindInstallationRepo)
	g.GET("/github/installations/:installationID/repositories/:owner/:name/detect", s.HandleDetectInstallationRepo)
	g.POST("/connectors", s.HandleAddConnector)
	g.PUT("/connectors/:id", s.HandleUpdateConnector)
	g.PUT("/connectors/:id/pull-request-comment", s.HandleSetPRComment)
	g.DELETE("/connectors/:id", s.HandleRemoveConnector)
	g.GET("/connectors/status", s.HandleConnectorStatusBatch)
	g.GET("/connectors/:id/status", s.HandleConnectorStatus)
	g.GET("/connectors/:id/content", s.HandleConnectorContent)
	g.POST("/connectors/:id/fetch", s.HandleFetch)
	g.POST("/connectors/:id/deliveries", s.HandleDeliverFiles)
	g.GET("/connectors/:id/deliveries/:delivery", s.HandleDeliveryStatus)

	// Governance profiles, the points the workspace's content occupies in the
	// context space, aggregated read-only from collections, voices and
	// vocabulary: /:ws/profiles
	g.GET("/profiles", s.HandleListContextProfiles)

	// Channel-slug equivalence the workspace observed between projects and
	// proposes without resolving: /:ws/context/channel-proposals. The judge
	// write settles a proposal, accepted or dismissed, and still rewrites no
	// project's slug.
	g.GET("/context/channel-proposals", s.HandleListChannelAliasProposals)
	g.POST("/context/channel-proposals/judge", s.HandleJudgeChannelAliasProposal)

	// The read surface over the workspace context graph the push writes.
	s.registerContextGraphRoutes(g)

	// Brand profiles, Bowrain AD-011: /:ws/voice-profiles
	g.GET("/permissions", s.HandleGetWorkspacePermissions)
	g.GET("/voice-profiles", s.HandleListVoiceProfiles)
	g.POST("/voice-profiles", s.HandleCreateVoiceProfile)
	g.GET("/voice-profiles/:id", s.HandleGetVoiceProfile)
	g.PATCH("/voice-profiles/:id", s.HandleUpdateVoiceProfile)
	g.DELETE("/voice-profiles/:id", s.HandleDeleteVoiceProfile)
	g.POST("/voice-profiles/:id/check", s.HandleCheckVoice, aiLimit)
	g.POST("/voice-profiles/from-starter", s.HandleCreateFromStarter)
	g.POST("/voice-profiles/rebuild", s.HandleRebuildVoice)
	g.GET("/voice-profiles/suggested-rules", s.HandleGetSuggestedRules)
	g.GET("/voice-profiles/:id/candidates", s.HandleListCandidates)
	g.POST("/voice-profiles/:id/promote-rule", s.HandlePromoteSuggestedRule)
	g.POST("/voice-profiles/:id/demote-rule", s.HandleDemoteSuggestedRule)
	g.POST("/voice-profiles/:id/reject-rule", s.refuseTool(s.HandleRejectSuggestedRule))
	g.POST("/voice-profiles/:id/evaluate-rule", s.HandleEvaluateRulePromotion)
	g.GET("/voice-profiles/starter-packs", s.HandleListStarterPacks)

	// Recipe changes an approval is waiting to put in a working tree. An
	// approved axis is not a coordinate until kapi.yaml says so and a push
	// carries it, so these three endpoints are the hand-off: propose, read what
	// is pending, settle it once a pull has taken it.
	g.POST("/projects/:id/axes", s.refuseTool(s.HandleApproveAxis))
	g.GET("/projects/:id/recipe-changes", s.HandleListPendingRecipeChanges)
	g.POST("/projects/:id/recipe-changes/:changeID/applied", s.HandleMarkRecipeChangeApplied)

	// Workspace voice compliance rollup, the all-surfaces board aggregating
	// the last recorded voice state of every project into one matrix: /:ws/voice/rollup
	g.GET("/voice/rollup", s.HandleGetVoiceRollup)

	// AI brand onboarding scans, epic 016: /:ws/context-scans. The scan
	// endpoint burns platform credits (QuotaGuard + the handler's 402
	// pre-check); the draft tester is deterministic (aiLimit only).
	g.POST("/context-scans/uploads", s.HandleContextScanUploads)
	g.POST("/context-scans", s.HandleCreateContextScan, aiLimit, billing.QuotaGuard(s.BillingStore, s.sellsCreditsHere))
	g.GET("/context-scans/:id", s.HandleGetContextScan)
	g.POST("/context-scans/:id/approve", s.refuseTool(s.HandleApproveContextScan))
	g.POST("/context-scans/check-draft", s.HandleCheckVoiceDraft, aiLimit)

	// Translation jobs, Bowrain AD-011: /:ws/jobs
	g.POST("/jobs/translate", s.HandleCreateTranslationJob)
	g.GET("/jobs", s.HandleListJobs)
	g.GET("/jobs/:id", s.HandleGetJob)
	g.DELETE("/jobs/:id", s.HandleDeleteJob)
	g.GET("/ai-usage", s.HandleGetAIUsage)

	// Notifications, Bowrain AD-011: /:ws/notifications
	g.GET("/notifications", s.HandleListNotifications)
	g.POST("/notifications/:nid/read", s.HandleMarkNotificationRead)
	g.POST("/notifications/read-all", s.HandleMarkAllNotificationsRead)
	g.DELETE("/notifications/:nid", s.HandleDeleteNotification)
	g.GET("/notification-preferences", s.HandleGetNotificationPreferences)
	g.PUT("/notification-preferences", s.HandleUpdateNotificationPreferences)
	g.GET("/digest-settings", s.HandleGetDigestSettings)
	g.PUT("/digest-settings", s.HandleUpdateDigestSettings)

	// What changed in the workspace, or in one project: /:ws/feed.
	g.GET("/feed", s.HandleFeed)
	g.GET("/feed/:entry/led-to", s.HandleFeedLedTo)

	// Where AI drafting stands still, and why: /:ws/drafting.
	g.GET("/drafting", s.HandleStoppedDrafting)

	// Workspace audit log, Bowrain AD-011: /:ws/audit-log
	g.GET("/audit-log", s.HandleListWorkspaceAuditLog)
	g.GET("/audit-log/verify", s.HandleVerifyWorkspaceAuditChain)

	// Archived projects, Bowrain AD-011: /:ws/archived-projects
	g.GET("/archived-projects", s.HandleListArchivedProjects)

	// -----------------------------------------------------------------------
	// Project collection routes: /:ws/projects
	// -----------------------------------------------------------------------

	g.GET("/projects", s.HandleListWorkspaceProjects)
	g.POST("/projects", s.HandleCreateWorkspaceProject)

	// -----------------------------------------------------------------------
	// Project-specific routes: /:ws/:id
	// Bowrain AD-011: bare project slug, no /p/ prefix
	// -----------------------------------------------------------------------

	// Project CRUD
	g.GET("/:id", s.HandleGetEditorProject)
	g.PUT("/:id", s.HandleUpdateEditorProject)
	g.PATCH("/:id", s.HandleUpdateEditorProject)
	g.DELETE("/:id", s.HandleDeleteEditorProject)
	g.POST("/:id/restore", s.HandleRestoreProject)
	g.DELETE("/:id/permanent", s.HandlePermanentlyDeleteProject)

	// What the caller may do here, so a surface offers only what the server
	// will accept.
	g.GET("/:id/permissions", s.HandleGetCallerPermissions)

	// Project members, Bowrain AD-011: /:ws/:id/members
	g.GET("/:id/members", s.HandleListProjectMembers)
	g.POST("/:id/members", s.HandleAddProjectMember)
	g.PUT("/:id/members/:uid", s.HandleUpdateProjectMember)
	g.DELETE("/:id/members/:uid", s.HandleRemoveProjectMember)

	// Context objects: /:ws/:id/context/objects. The objects a project's
	// context ledger is shared through, in the core/workspace layout.
	s.registerContextObjectRoutes(g)
	// Navigation over the project's context graph: /:ws/:id/context/neighbours,
	// /similar and /map, the answers `kapi context` gives locally.
	s.registerContextNavRoutes(g)
	s.registerPinnedRoutes(g)
	s.registerTermsSuggestionRoutes(g)
	s.registerVoiceSuggestionRoutes(g)
	// Decide: the questions about a project's suggestions, answered by a
	// member, and the workspace's queue of them.
	s.registerRulesDecideRoutes(g)
	// The context deck: the project's context items nobody has reviewed at
	// their current revision, kept, rejected or put off one card at a time.
	s.registerContextDeckRoutes(g)
	// Propose, with AI, the term each concept takes in each target language
	// that has none; the deck deals the proposals after their source terms.
	g.POST("/:id/context/term-proposals", s.refuseTool(s.HandleProposeTermTranslations), aiLimit, s.guardTermWorkCredits())
	// The Overview and the Reader: a project's stream at a glance, one item with
	// its findings and the rules at it, a project-wide check as a job, and a
	// fix filed as a source proposal.
	s.registerOverviewReaderRoutes(g)

	// Presence, /:ws/:id/presence. Reports the caller's editing focus; the
	// change relay fans it out to project watchers over the /:ws/events SSE
	// stream (per-cursor presence uses the Yjs awareness channel).
	g.POST("/:id/presence", s.HandleUpdatePresence)

	// Project settings, Bowrain AD-011: /:ws/:id/settings
	g.GET("/:id/settings/extraction", s.HandleGetExtractionSettings)
	g.PUT("/:id/settings/extraction", s.HandleUpdateExtractionSettings)
	// Read the files a connector's syncs left out: /:ws/:id/extraction/read
	g.POST("/:id/extraction/read", s.HandleReadLeftOut, aiLimit)

	// Measured steerability, model recommendation sweeps: /:ws/:id/model-recommendations
	g.GET("/:id/model-recommendations", s.HandleGetModelRecommendations)
	g.POST("/:id/model-recommendations/refresh", s.HandleRefreshModelRecommendations)

	// Project audit log, Bowrain AD-011: /:ws/:id/audit-log
	g.GET("/:id/audit-log", s.HandleListAuditLog)

	// Project feed: /:ws/:id/feed. One timeline of how the project changes.
	g.GET("/:id/feed", s.HandleProjectFeed)
	g.GET("/:id/feed/:entry/decisions", s.HandleFeedDecisions)
	g.GET("/:id/feed/:entry/touched", s.HandleFeedTouched)

	// Automations, Bowrain AD-011: /:ws/:id/automations
	g.GET("/:id/automations", s.HandleListAutomationRules)
	g.POST("/:id/automations", s.HandleCreateAutomationRule)
	g.PUT("/:id/automations/:ruleId", s.HandleUpdateAutomationRule)
	g.DELETE("/:id/automations/:ruleId", s.HandleDeleteAutomationRule)
	g.PATCH("/:id/automations/:ruleId/toggle", s.HandleToggleAutomationRule)
	g.GET("/:id/automations/events", s.HandleListAutomationEvents)
	g.GET("/:id/automations/history", s.HandleListAutomationHistory)

	// Flow definitions, Bowrain AD-013: /:ws/:id/flows
	// Server-side, project-scoped pipeline graphs that automation run_flow
	// actions reference. Built-in flows are merged into the listing; project
	// flows are persisted in the FlowDefStore.
	g.GET("/:id/flows", s.HandleListFlowDefinitions)
	g.POST("/:id/flows", s.HandleCreateFlowDefinition)
	g.GET("/:id/flows/:flowId", s.HandleGetFlowDefinition)
	g.PUT("/:id/flows/:flowId", s.HandleUpdateFlowDefinition)
	g.DELETE("/:id/flows/:flowId", s.HandleDeleteFlowDefinition)

	// Automation runs, Bowrain AD-011: /:ws/:id/automations/runs (nested)
	g.GET("/:id/automations/runs", s.HandleListAutomationRuns)
	g.GET("/:id/automations/runs/:runId", s.HandleGetAutomationRun)
	g.GET("/:id/automations/runs/:runId/steps", s.HandleListAutomationRunSteps)
	g.GET("/:id/automations/runs/:runId/steps/:stepId/logs", s.HandleListStepLogs)
	g.POST("/:id/automations/runs/:runId/cancel", s.HandleCancelAutomationRun)
	g.GET("/:id/automations/runs/:runId/events", s.HandleAutomationRunSSE)

	// Stream management, Bowrain AD-011: /:ws/:id/streams
	g.GET("/:id/streams", s.HandleListStreams)
	g.POST("/:id/streams", s.HandleCreateStream)
	g.GET("/:id/streams/:stream", s.HandleGetStream)
	g.PATCH("/:id/streams/:stream", s.HandleUpdateStream)
	g.PUT("/:id/streams/:stream/drafting", s.HandleSetOverlayDrafting)
	g.DELETE("/:id/streams/:stream", s.HandleArchiveStream)
	g.POST("/:id/streams/:stream/restore", s.HandleRestoreStream)
	g.POST("/:id/streams/:stream/merge", s.HandleMergeStream)
	g.GET("/:id/streams/:stream/diff", s.HandleDiffStream)
	g.POST("/:id/streams/:stream/lock", s.HandleLockStream)
	g.POST("/:id/streams/:stream/unlock", s.HandleUnlockStream)

	// The change contract (kapi.change/v1): the one route through which a
	// person changes a stream's content, decides on a translation and
	// annotates a block. Each operation addresses an item by its path.
	g.POST("/projects/:id/streams/:stream/changes", s.HandleApplyChanges)
	// The same change set, for a sender who may not edit the source: its
	// changes wait as source proposals for somebody who may.
	g.POST("/projects/:id/streams/:stream/changes/propose", s.HandleProposeChanges)
	// The contract's reads beside it: a page of an item's blocks as an
	// operation addresses them, what the stream accepts for a format, and an
	// edition's recorded changes.
	g.POST("/projects/:id/streams/:stream/changes/read", s.HandleReadChanges)
	g.POST("/projects/:id/streams/:stream/changes/describe", s.HandleDescribeChanges)
	g.POST("/projects/:id/streams/:stream/changes/history", s.HandleChangeHistory)
	// A place in its document, with what is recorded about it (core/passage).
	g.POST("/projects/:id/streams/:stream/passages/read", s.HandleReadPassage)
	// The documents of a stream, a page at a time.
	g.POST("/projects/:id/streams/:stream/documents/read", s.HandleReadDocuments)

	// Tags, Bowrain AD-011: /:ws/:id/tags (peer to streams)
	g.GET("/:id/tags", s.HandleListProjectTags)
	g.POST("/:id/tags", s.HandleCreateStreamTag)
	g.GET("/:id/tags/:tag", s.HandleGetStreamTag)
	g.DELETE("/:id/tags/:tag", s.HandleDeleteStreamTag)

	// Refs, Bowrain AD-011: /:ws/:id/refs (unified streams + tags listing)
	g.GET("/:id/refs", s.HandleListProjectRefs)

	// -----------------------------------------------------------------------
	// Ref-scoped content routes: /:ws/:id/<resource>/:ref
	// Bowrain AD-011: resource-first ref pattern (GitHub-style)
	// -----------------------------------------------------------------------

	syncRateLimit := RateLimitSyncPush(10, 3) // 10 pushes/min, burst of 3
	// Chunk uploads stream many 2 MiB blobs per push, so they draw on their own
	// more generous per-project bucket (see the flat sync group above). So do
	// pictures, video and sound sent through the server.
	chunkRateLimit := RateLimitSyncPush(600, 120)
	blobRateLimit := RateLimitSyncPush(600, 120)

	// Items, Bowrain AD-011: /:ws/:id/items/:ref
	g.GET("/:id/items/:ref", s.HandleGetFileBlocks) // list items
	// One item's metadata. Item names carry slashes, so the name is a query
	// parameter and the route needs its own segment beside the list route.
	g.GET("/:id/items/:ref/one", s.HandleGetItem) // ?item=path/to/file
	g.POST("/:id/items/:ref", s.HandleUploadFiles)
	g.DELETE("/:id/items/:ref", s.HandleRemoveFile) // ?item=path/to/file
	// The document in another language, written into the file a person gives
	// again. Reading and writing that file is throttled as a synchronous
	// translation is.
	g.GET("/:id/items/:ref/translated", s.HandleGetFileTranslation) // ?item=&locale=
	g.POST("/:id/items/:ref/translated", s.HandleTranslateFile, aiLimit)

	// Blocks, Bowrain AD-011: /:ws/:id/blocks/:ref
	g.GET("/:id/blocks/:ref", s.HandleGetFileBlocks) // ?item=&locale=&status=&q=&translatable=
	g.GET("/:id/blocks/:ref/counts", s.HandleGetBlockCounts)
	g.POST("/:id/blocks/:ref/bulk-review", s.refuseTool(s.HandleBulkReviewBlocks))
	g.GET("/:id/blocks/:ref/:bid", s.HandleGetBlock)
	// Who may change a block's content (the access ladder), which a change set
	// does not move.
	g.PUT("/:id/blocks/:ref/:bid/access", s.HandleSetBlockAccess)
	// Bulk approve every passing draft in one action, then continue the loop to
	// delivery (RV-D). Distinct path segment from /:id/review-queue below.
	g.POST("/:id/review/approve-passing", s.refuseTool(s.HandleApprovePassing))
	g.GET("/:id/review/plan", s.HandleGetReviewPlan)
	g.GET("/:id/review/coordinates", s.HandleGetReviewCoordinates)
	g.GET("/:id/review/plan/involvement", s.HandleGetReviewInvolvement)
	g.PUT("/:id/review/plan/involvement", s.refuseTool(s.HandlePutReviewInvolvement))
	g.PUT("/:id/review/plan/involvement/overrides", s.refuseTool(s.HandlePutReviewInvolvementOverrides))
	g.POST("/:id/review/plan/coordinates", s.refuseTool(s.HandleConfirmReviewCoordinates))
	g.POST("/:id/review/plan/settle", s.refuseTool(s.HandleSettleReviewPlan))
	g.POST("/:id/review/plan/scan", s.refuseTool(s.HandleStartReviewPlanScan), aiLimit, s.guardTermWorkCredits())
	// The languages the caller follows in the project, and the project's own.
	g.GET("/:id/review/languages", s.HandleGetReviewLanguages)
	g.PUT("/:id/review/languages", s.refuseTool(s.HandlePutReviewLanguages))
	g.POST("/:id/review/languages/project", s.refuseTool(s.HandleSetProjectLanguage))
	g.GET("/:id/blocks/:ref/:bid/history", s.HandleGetBlockHistory)
	g.POST("/:id/blocks/:ref/:bid/rollback", s.HandleRollbackBlock)
	g.POST("/:id/revert", s.HandleRevertBatch)
	g.POST("/:id/restore-to-point", s.HandleRestoreToPoint)
	g.GET("/:id/blocks/:ref/:bid/notes", s.HandleListBlockNotes)
	g.GET("/:id/blocks/:ref/:bid/tm-matches", s.HandleLookupMemoryForBlock)
	g.GET("/:id/blocks/:ref/:bid/term-matches", s.HandleLookupTermsForBlock)
	// The context a reviewer decides in, for one unit: what governs it, what
	// surrounds it, what was decided about it, what the checks found.
	g.GET("/:id/blocks/:ref/:bid/review-context", s.HandleGetReviewContext)
	g.GET("/:id/blocks/:ref/:bid/container", s.HandleGetReviewContainer)
	// The ready-made corrections the fix sheet offers for one translation.
	g.GET("/:id/blocks/:ref/:bid/fix-candidates", s.HandleGetFixCandidates)
	g.GET("/:id/blocks/:ref/:bid/html", s.HandleRenderBlockHTML)

	// Entities on blocks are annotations a change set writes; promoting one
	// to a term candidate or a concept is its own action.
	g.POST("/:id/blocks/:ref/:bid/entities/:idx/promote", s.HandlePromoteEntity)
	g.POST("/:id/blocks/:ref/:bid/entities/:idx/promote-to-concept", s.HandlePromoteEntityToConcept)

	// Actions, Bowrain AD-011: /:ws/:id/actions/:ref/<verb>
	g.POST("/:id/actions/:ref/pseudo-translate", s.HandlePseudoTranslate)
	// ai-translate enforces the credit gate INSIDE the handler via
	// billing.GuardSyncCredits (not QuotaGuard middleware) so it can exempt
	// bring-your-own-key requests, which the middleware cannot see in the body.
	// A per-IP AI throttle (003) still fronts it so a client cannot burst spend.
	g.POST("/:id/actions/:ref/ai-translate", s.HandleAITranslate, aiLimit)
	g.POST("/:id/actions/:ref/tm-translate", s.HandleMemoryTranslate)
	g.POST("/:id/actions/:ref/qa-check", s.HandleCheckFile)
	g.POST("/:id/actions/:ref/qa-check-block", s.HandleCheckBlock)
	g.POST("/:id/actions/:ref/term-enforce", s.HandleTermEnforce)

	// Preview and word count, Bowrain AD-011: /:ws/:id/preview/:ref, /:ws/:id/word-count/:ref
	g.GET("/:id/preview/:ref", s.HandleRenderDocumentPreview)
	g.GET("/:id/word-count/:ref", s.HandleGetWordCount)

	// Dashboard, Bowrain AD-011: /:ws/:id/dashboard/:ref
	g.GET("/:id/dashboard/:ref", s.HandleGetTranslationDashboard)

	// Sync, Bowrain AD-011: /:ws/:id/sync/:ref
	g.GET("/:id/sync/:ref/pull", s.HandleSyncPull)
	g.GET("/:id/sync/:ref/ref", s.HandleSyncRef)
	g.GET("/:id/sync/:ref/blocks", s.HandleSyncGetBlocks)
	g.GET("/:id/sync/:ref/status", s.HandleSyncPushStatus)
	g.GET("/:id/sync/:ref/tree", s.HandleSyncTree)
	g.POST("/:id/sync/:ref/tree", s.HandleSyncTree)
	g.POST("/:id/sync/:ref/wordings", s.HandleSyncWordings)
	g.GET("/:id/sync/:ref/blobs/:key", s.HandleBlobDownload)
	g.PUT("/:id/sync/:ref/blobs/:key", s.HandleBlobUpload, blobRateLimit)
	g.POST("/:id/sync/:ref/push/init", s.HandleSyncPushInit)
	g.POST("/:id/sync/:ref/push/uploads", s.HandleSyncPushUploads)
	g.POST("/:id/sync/:ref/push/commit", s.HandleSyncPushCommit, syncRateLimit)
	g.PUT("/:id/sync/:ref/push/chunks/:uploadId/:chunkIndex", s.HandleSyncProxyChunkUpload, chunkRateLimit)
	g.POST("/:id/sync/:ref/push/diff", s.HandleSyncPushDiffRetired)
	g.POST("/:id/sync/:ref/translate", s.HandleCreateProjectTranslationJob)

	// Collections, Bowrain AD-011: /:ws/:id/collections/:ref
	g.GET("/:id/collections/:ref", s.HandleListCollections)
	g.POST("/:id/collections/:ref", s.HandleCreateCollection)
	g.GET("/:id/collections/:ref/:cid", s.HandleGetCollection)
	g.PUT("/:id/collections/:ref/:cid", s.HandleUpdateCollection)
	g.DELETE("/:id/collections/:ref/:cid", s.HandleDeleteCollection)
	g.POST("/:id/collections/:ref/:cid/items", s.HandleUploadToCollection)
	// The story index the collection's preview host publishes, read here so the
	// application's connect-src stays 'self' and CORS stops being the
	// customer's problem, see handlers_preview_index.go.
	g.GET("/:id/collections/:ref/:cid/preview/index", s.HandlePreviewIndex)

	// Assets, Bowrain AD-011: /:ws/:id/assets/:ref
	g.POST("/:id/assets/:ref/upload-url", s.HandleAssetUploadURL)
	g.GET("/:id/assets/:ref", s.HandleListAssets)
	g.POST("/:id/assets/:ref", s.HandleCreateAsset)
	g.GET("/:id/assets/:ref/:aid", s.HandleGetAsset)
	g.DELETE("/:id/assets/:ref/:aid", s.HandleDeleteAsset)
	g.POST("/:id/assets/:ref/:aid/variants/upload-url", s.HandleVariantUploadURL)
	g.GET("/:id/assets/:ref/:aid/variants", s.HandleListVariants)
	g.POST("/:id/assets/:ref/:aid/variants", s.HandleCreateVariant)

	// Pending translation review, the session's server-side queue.
	g.GET("/:id/pending-review/:ref", s.HandleListPendingReview)
	// The same queue for one language, grouped and ordered as a review deck.
	g.GET("/:id/review-deck/:ref", s.HandleGetReviewDeck)
	// The same deck split by collection, to take one collection at a time.
	g.GET("/:id/review-deck/:ref/collections", s.HandleGetReviewDeckCollections)
	// The same deck by page: each component, and each document, with its
	// waiting count.
	g.GET("/:id/review-deck/:ref/pages", s.HandleGetReviewDeckPages)

	// Review queue, Bowrain AD-011: /:ws/:id/review-queue/:ref
	g.GET("/:id/review-queue/:ref", s.HandleListReviewQueue)
	g.GET("/:id/review-queue/:ref/:itemId", s.HandleGetReviewQueueItem)
	g.POST("/:id/review-queue/:ref/:itemId/decide", s.refuseTool(s.HandleDecideReviewItem))
	g.POST("/:id/review-queue/:ref/:itemId/assign", s.HandleAssignReviewItem)
	g.POST("/:id/review-queue/:ref/:itemId/split", s.HandleSplitReviewItem)
	g.POST("/:id/review-queue/:ref/batch-decide", s.refuseTool(s.HandleBatchDecideReviewItems))
	g.POST("/:id/review-queue/:ref/sync", s.refuseTool(s.HandleSyncReviewDecisions))

	// Back-to-source review (RV-F): a reviewer proposes a source-text fix; a
	// source owner (PermEditSource) approves it (applies + re-drafts every locale)
	// or rejects it. /:ws/:id/source-proposals
	g.GET("/:id/source-proposals", s.HandleListSourceProposals)
	g.POST("/:id/source-proposals", s.HandleCreateSourceProposal)
	g.POST("/:id/source-proposals/:pid/decide", s.refuseTool(s.HandleDecideSourceProposal))

	// A source text that changed on the server and in its file waits for a
	// person (PermEditSource): /:ws/:id/conflicts/:conflict/decide
	g.POST("/:id/conflicts/:conflict/decide", s.refuseTool(s.HandleDecideConflict))

	// Voice, Bowrain AD-011: /:ws/:id/voice/:ref
	g.GET("/:id/voice/:ref/summary", s.HandleGetVoiceSummary)
	g.GET("/:id/voice/:ref/trends", s.HandleGetVoiceTrends)
	g.GET("/:id/voice/:ref/drift", s.HandleGetVoiceDrift)
	g.POST("/:id/voice/:ref/drift-check", s.HandleRunVoiceDriftCheck)
	g.POST("/:id/voice/:ref/corrections", s.HandleCreateVoiceCorrection)

	// Collab, Bowrain AD-011: /:ws/:id/collab/:ref
	g.GET("/:id/collab/:ref", s.HandleCollabWebSocket)

	// Convergence runs (strategy 2026-07-kapi-up doc 03), project-scoped, not
	// ref-scoped: /:ws/:id/convergence/runs
	s.registerConvergenceRoutes(g)

	// Content delivery: the delivery bars and the manual publish,
	// /:ws/:id/delivery/...
	s.registerDeliveryRoutes(g)
}

// registerConvergenceRoutes wires the project-scoped convergence-run endpoints
// (estimate, start/list/get/cancel/events SSE) onto a group whose path already carries the project :id param. Shared between the
// workspace group (/:ws/:id/...) and the flat unclaimed group
// (/projects/:id/...) so both client route styles reach the same handlers.
func (s *Server) registerConvergenceRoutes(g *echo.Group) {
	g.GET("/:id/convergence/estimate", s.HandleConvergenceEstimate)
	g.POST("/:id/convergence/estimate", s.HandleCountConvergenceEstimate)
	g.POST("/:id/convergence/runs", s.HandleStartConvergenceRun)
	g.GET("/:id/convergence/runs", s.HandleListConvergenceRuns)
	g.GET("/:id/convergence/runs/:runID", s.HandleGetConvergenceRun)
	g.POST("/:id/convergence/runs/:runID/cancel", s.HandleCancelConvergenceRun)
	g.GET("/:id/convergence/runs/:runID/events", s.HandleConvergenceRunSSE)
	// Stream state (#4398): the state of each stream and its views. The run
	// routes above stay for the clients that read them.
	g.GET("/:id/convergence/streams", s.HandleListConvergenceStreams)
	g.GET("/:id/convergence/streams/:stream", s.HandleGetConvergenceStream)
	g.POST("/:id/convergence/streams/:stream/runs", s.HandleStartConvergenceStreamRun)
	g.POST("/:id/convergence/streams/:stream/needs-person/try-again", s.HandleTryNeedsPersonAgain)
	g.POST("/:id/convergence/streams/:stream/recheck", s.HandleRecheckStream)
	// The files of a first import, which wait for a person.
	g.GET("/:id/convergence/first-import", s.HandleGetFirstImport)
	g.POST("/:id/convergence/first-import", s.HandleTranslateFirstImport)
	g.GET("/:id/convergence/older-prompt", s.HandleGetOlderPrompt)
	g.POST("/:id/convergence/older-prompt/keep", s.HandleKeepOlderPrompt)
	g.POST("/:id/convergence/streams/:stream/older-prompt/retranslate", s.HandleRetranslateOlderPrompt)
}

// readHeaderTimeout limits the header-read phase to prevent slow clients from
// holding connections indefinitely. Both listeners use this deadline. Request
// bodies may contain large block pushes over slow links, so a whole-request
// ReadTimeout is not set.
const readHeaderTimeout = 30 * time.Second

// Start initializes the Echo server and starts listening.
// When GRPCServer is set, gRPC and HTTP are multiplexed on the same port
// using h2c (cleartext HTTP/2). Requests with Content-Type: application/grpc
// are routed to the gRPC server; all others go to Echo.
func (s *Server) Start(addr string) error {
	e := echo.New()
	s.Echo = e

	s.SetupRoutes(e)

	if addr == "" {
		addr = fmt.Sprintf("%s:%d", s.Config.Host, s.Config.Port)
	}

	// Construct the HTTP server explicitly to apply readHeaderTimeout. e.Start
	// would create a server with no header-read deadline.
	if s.GRPCServer == nil {
		srv := &http.Server{
			Addr:              addr,
			Handler:           e,
			ReadHeaderTimeout: readHeaderTimeout,
		}
		// Recorded for Shutdown.
		s.httpServer = srv
		slog.Info("starting Bowrain server", "addr", addr, "mode", "HTTP")
		return srv.ListenAndServe()
	}

	// Multiplex gRPC and HTTP on the same port via h2c.
	// Only check Content-Type (not ProtoMajor) because cloud platforms like
	// Azure Container Apps terminate TLS and may forward as HTTP/1.1 internally.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			s.GRPCServer.ServeHTTP(w, r)
		} else {
			e.ServeHTTP(w, r)
		}
	})

	// Serve HTTP/1.1 and cleartext HTTP/2 (h2c with prior knowledge, as used by
	// gRPC clients) on the same listener via the standard library's protocol
	// negotiation (Go 1.24+), replacing the deprecated
	// golang.org/x/net/http2/h2c handler.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	s.httpServer = srv
	slog.Info("starting Bowrain server", "addr", addr, "mode", "HTTP+gRPC")
	return srv.ListenAndServe()
}

// Shutdown gracefully shuts down the server and all background resources.
// The shutdown proceeds in four phases:
//  1. Stop accepting new work (HTTP + gRPC listeners) and end the open streams
//  2. Stop background workers (digest, deadline, progress, etc.)
//  3. Close event infrastructure (automation engine, audit logger, event bus)
//  4. Close data connections (stores, queues, analytics)
//
// A second call waits for the first and returns its result.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shutdownOnce.Do(func() { s.shutdownErr = s.shutdown(ctx) })
	return s.shutdownErr
}

func (s *Server) shutdown(ctx context.Context) error {
	var firstErr error
	collectErr := func(name string, err error) {
		if err != nil {
			slog.Error("shutdown error", "component", name, "error", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", name, err)
			}
		}
	}

	// Phase 1: stop accepting new connections, and end the open streams, which
	// would otherwise take all the time the phases after this one have.
	slog.Info("shutdown phase 1: stopping listeners")
	s.stopping.send()
	if s.GRPCServer != nil {
		s.GRPCServer.GracefulStop()
	}
	if s.httpServer != nil {
		collectErr("http-server", s.httpServer.Shutdown(ctx))
	}

	// Phase 2: stop background workers. These are safe to call on nil receivers
	// because each worker's Close checks internal state.
	slog.Info("shutdown phase 2: stopping background workers")
	// Automation actions first: they write through the stores the workers
	// below and the phases after this one are about to close, and each is
	// already bounded by its own timeout.
	s.awaitActions(ctx)
	s.awaitDeliveries(ctx)
	s.planSnapshots.Close(ctx)
	s.termsGraph.Close()
	if s.convergence != nil {
		s.convergence.Close(ctx)
	}
	if s.DailyDigestWorker != nil {
		s.DailyDigestWorker.Close()
	}
	if s.WeeklyDigestWorker != nil {
		s.WeeklyDigestWorker.Close()
	}
	if s.unclaimedPurger != nil {
		s.unclaimedPurger.Close()
	}
	if s.overlaySweeper != nil {
		s.overlaySweeper.Close()
	}
	if s.runRetention != nil {
		s.runRetention.Close()
	}
	if s.pendingCarryStop != nil {
		close(s.pendingCarryStop)
	}
	if s.stopPastRules != nil {
		s.stopPastRules()
	}
	if s.stopBillingEmails != nil {
		s.stopBillingEmails()
	}
	if s.stopWithdrawals != nil {
		s.stopWithdrawals()
	}
	if s.progressTracker != nil {
		s.progressTracker.Close()
	}
	if s.pushCompletionTracker != nil {
		s.pushCompletionTracker.Close()
	}
	if s.stepCompletionTracker != nil {
		s.stepCompletionTracker.Close()
	}
	if s.runManager != nil {
		s.runManager.Stop()
	}
	if s.ActivityRecorder != nil {
		s.ActivityRecorder.Close()
	}
	if s.changeRelay != nil {
		s.changeRelay.Close()
	}
	if s.NotificationDispatcher != nil {
		s.NotificationDispatcher.Close()
	}

	// Phase 3: close event infrastructure. Order matters, stop consumers
	// before closing the bus so in-flight events can drain.
	slog.Info("shutdown phase 3: closing event infrastructure")
	if s.AutomationEngine != nil {
		s.AutomationEngine.Close()
	}
	if s.AuditRetention != nil {
		s.AuditRetention.Close()
	}
	if s.AuditOutboxRelay != nil {
		s.AuditOutboxRelay.Close()
	}
	if s.deckSorter != nil {
		s.deckSorter.Close()
	}
	if s.shipJudge != nil {
		s.shipJudge.Close()
	}
	if s.SIEMExporter != nil {
		s.SIEMExporter.Close()
	}
	s.eventClaimSweeper.Close()
	if s.AuditLogger != nil {
		s.AuditLogger.Close()
	}
	if s.graphSyncer != nil {
		s.graphSyncer.Close()
	}
	if s.EventBus != nil {
		s.EventBus.Close()
	}

	// Phase 4: close data connections and external clients.
	slog.Info("shutdown phase 4: closing data connections")
	// Job-failure emails still waiting for their group to settle go out now,
	// with the count so far, while the stores they read are still open. The
	// bus is closed, so no new failure can queue another.
	s.flushJobFailureMail(ctx)
	if s.stopPoolLog != nil {
		s.stopPoolLog()
	}
	if s.JobQueue != nil {
		collectErr("job-queue", s.JobQueue.Close())
	}
	if s.ExtractionQueue != nil {
		collectErr("extraction-queue", s.ExtractionQueue.Close())
	}
	if s.ContextScanQueue != nil {
		collectErr("brand-scan-queue", s.ContextScanQueue.Close())
	}
	if s.PostHogClient != nil {
		collectErr("posthog", s.PostHogClient.Close())
	}
	// Close Redis session store if the implementation supports it.
	if c, ok := s.SessionStore.(io.Closer); ok {
		collectErr("session-store", c.Close())
	}
	if s.ContentStore != nil {
		collectErr("content-store", s.ContentStore.Close())
	}
	if s.AuthStore != nil {
		collectErr("auth-store", s.AuthStore.Close())
	}

	return firstErr
}

// OpenBlockstore returns a `blockstore.Store` bound to the given
// project/stream on this Server's ContentStore, the in-process
// adapter used by automation actions and server-side flow execution.
// See AD-013 and #385 for the design.
func (s *Server) OpenBlockstore(projectID, stream string) (coreblockstore.Store, error) {
	if s.ContentStore == nil {
		return nil, errors.New("OpenBlockstore: ContentStore not configured")
	}
	return bwblockstore.Open(s.ContentStore, projectID, stream)
}

// GetEcho returns the underlying Echo instance. Useful for testing.
//
// The first call builds the router, and every call waits until it is built:
// callers that arrive together never serve through a router whose routes are
// still being registered, which answers every request with Echo's 404.
func (s *Server) GetEcho() *echo.Echo {
	s.echoMu.Lock()
	defer s.echoMu.Unlock()
	if s.Echo == nil {
		e := echo.New()
		s.SetupRoutes(e)
		s.Echo = e
	}
	return s.Echo
}

// notifiedProject reads what a notification says about its project.
func (s *Server) notifiedProject(ctx context.Context, projectID string) (event.ProjectRef, error) {
	if s.ContentStore == nil {
		return event.ProjectRef{}, errors.New("no content store")
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return event.ProjectRef{}, err
	}
	return event.ProjectRef{Name: proj.Name, WorkspaceID: proj.WorkspaceID, WorkspaceSlug: s.workspaceSlugOf(ctx, proj.WorkspaceID)}, nil
}

// resolveNotificationTargets returns user IDs of workspace/project members
// who should receive a notification for a project event, excluding the actor.
func (s *Server) resolveNotificationTargets(ctx context.Context, projectID string, excludeActorID string) ([]string, error) {
	members, err := s.AuthStore.ListProjectMembers(ctx, projectID)
	if err != nil {
		return nil, err
	}

	userIDs := make([]string, 0, len(members))
	for _, m := range members {
		if m.UserID != excludeActorID {
			userIDs = append(userIDs, m.UserID)
		}
	}
	return userIDs, nil
}

// requestBaseURL returns the base URL (scheme + host) for the current request,
// respecting X-Forwarded-Host and X-Forwarded-Proto headers set by reverse
// proxies. Falls back to the direct request host and scheme.
//
// It is for an answer to the client that made the request. The links of an
// email start with mailOrigin.
func requestBaseURL(c *echo.Context) string {
	host := c.Request().Header.Get("X-Forwarded-Host")
	if host == "" {
		host = c.Request().Host
	}
	return fmt.Sprintf("%s://%s", c.Scheme(), host)
}

// corsConfig allows AppPublicURL in production. Config.DevMode additionally
// allows localhost origins for development. PublicSiteURL is not part of it: that
// origin reads one route, see siteCORSConfig.
//
// Origins must be explicit because credentialed requests cannot use a wildcard.
// State-changing cookie requests remain subject to AuthMiddleware's CSRF check.
func (s *Server) corsConfig() middleware.CORSConfig {
	cfg := middleware.CORSConfig{
		AllowMethods: []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodPost, http.MethodDelete, http.MethodOptions},
		AllowHeaders: []string{echo.HeaderOrigin, echo.HeaderContentType, echo.HeaderAccept, echo.HeaderAuthorization, "X-Requested-With", observe.RequestIDHeader},
		// Expose the correlation ID so cross-origin clients (desktop app, CLI)
		// can read it off any response and attach it as the error "reference".
		ExposeHeaders: []string{observe.RequestIDHeader},
		// Never combined with a "*" origin (see origin allowlist below).
		AllowCredentials: true,
	}

	landingOrigin := originOf(s.Config.PublicSiteURL)

	if !s.Config.DevMode {
		// Production: this app's own origin alone. An unset or unparsable
		// AppPublicURL is not a reason to widen the list. Same-origin requests
		// never consult CORS.
		if o := originOf(s.Config.AppPublicURL); o != "" {
			cfg.AllowOrigins = []string{o}
			return cfg
		}
		if landingOrigin != "" {
			// corsMiddleware answers "*" when a config has no origin at all. A
			// server with a site configured allows no other origin instead.
			cfg.UnsafeAllowOriginFunc = func(*echo.Context, string) (string, bool, error) {
				return "", false, nil
			}
			return cfg
		}
		slog.Warn("CORS: no cross-origin caller is allowed; set BOWRAIN_APP_PUBLIC_URL " +
			"(and BOWRAIN_PUBLIC_SITE_URL) if a different origin must reach this API")
		return cfg
	}

	// Development: allow localhost origins. Echo reflects only the matching
	// origin, never "*", so this stays credential-safe. Reached only when
	// DevMode was set deliberately.
	cfg.UnsafeAllowOriginFunc = func(_ *echo.Context, origin string) (string, bool, error) {
		u, err := url.Parse(origin)
		if err != nil {
			return "", false, nil
		}
		if u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" {
			return origin, true, nil
		}
		return "", false, nil
	}
	return cfg
}

// originOf reduces a URL to its scheme://host origin (dropping any path, query,
// or fragment). Returns "" when the input is empty or unparsable, callers omit
// it from the allowlist rather than allow a malformed origin.
func originOf(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// wsOriginPatterns lists the origins allowed to open one of this server's
// WebSockets, in the host-pattern form websocket.AcceptOptions expects.
//
// An upgrade is a GET, and SameSite=Lax still sends the session cookie from a
// sibling host under the same domain, so this origin check is what keeps the
// socket same-origin. The landing origin may read whoami, but nothing off-origin
// needs the notification stream or a collaboration room.
//
// Allowed: the public host from X-Forwarded-Host (a browser cannot set it on a
// handshake), the app's own public host (AppPublicURL), and any localhost
// origin when Config.DevMode is set. The library itself accepts an Origin
// matching r.Host, and a request with no Origin (the CLI, the Go SDK).
func (s *Server) wsOriginPatterns(c *echo.Context) []string {
	var patterns []string

	// Host patterns rather than scheme://host: a proxy that terminates TLS may
	// not set X-Forwarded-Proto, and a scheme guessed wrong here would reject
	// the app's own origin.
	if host := c.Request().Header.Get("X-Forwarded-Host"); host != "" {
		patterns = append(patterns, host)
	}

	// The app's own public host, for a deployment whose proxy does not rewrite
	// Host and where the browser therefore arrives on a name the library's
	// Origin-equals-Host check would not match.
	if h := hostOf(s.Config.AppPublicURL); h != "" {
		patterns = append(patterns, h)
	}

	// Development, gated exactly as corsConfig gates its dynamic branch, on
	// the explicit discriminator, not on whether some other field is populated.
	if s.Config.DevMode {
		patterns = append(patterns,
			"localhost", "localhost:*",
			"127.0.0.1", "127.0.0.1:*",
			"[::1]", "[::1]:*",
		)
	}

	return patterns
}

// hostOf returns the host[:port] of a URL, or "" if it has none. Host rather
// than origin because websocket.AcceptOptions matches on host patterns.
func hostOf(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
