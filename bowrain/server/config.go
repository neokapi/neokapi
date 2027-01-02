// Package server provides the REST and gRPC API server for Bowrain.
package server

import (
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// Config holds configuration for the REST API server.
//
// Auth behavior is determined by JWTSecret: when set, the server enables
// authentication, OIDC login, and workspace management. When empty (e.g.
// in tests), routes are registered without auth middleware.
type Config struct {
	// Port is the HTTP port to listen on.
	Port int

	// Host is the address to bind to (e.g., "0.0.0.0", "127.0.0.1").
	Host string

	// DataDir is the directory for temporary files during processing.
	DataDir string

	// DatabaseURL is a PostgreSQL connection string. Supported schemes:
	//   - postgres://user:pass@host/db  → PostgreSQL via pgx
	//   - postgresql://user@host/db     → PostgreSQL via pgx
	// Required for production deployments.
	DatabaseURL string

	// SecretsKey is a base64-encoded 32-byte key for AES-256-GCM encryption of
	// secret columns at rest (connector credentials). Empty disables encryption
	// (plaintext); existing plaintext is read transparently and re-sealed on the
	// next write once a key is set.
	SecretsKey string

	// Auth
	JWTSecret        string
	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string
	// OIDCPublicURL is the browser-facing URL of the *identity provider*, for
	// deployments where the issuer the server validates against is reachable
	// under a different name than the browser uses. Empty means the two are the
	// same, which every consumer already re-derives as
	// `!= "" && != OIDCIssuerURL`.
	//
	// It is NOT this application's origin, which is AppPublicURL, and it is not
	// defaulted to OIDCIssuerURL.
	OIDCPublicURL string

	// AppPublicURL is the browser-facing origin of *this* application (e.g.
	// "https://app.bowrain.cloud"). It is what the CORS allowlist and the
	// WebSocket origin allowlist are built from in production, and what the
	// links in emails start with.
	//
	// It exists because those two policies previously used OIDCPublicURL as a
	// stand-in. That was the wrong value twice over: it names the identity
	// provider rather than the app, so the production allowlist credentialed
	// the IdP's origin; and because it is optional, its emptiness was also
	// serving as the production/development discriminator, so a deployment
	// that set only BOWRAIN_OIDC_ISSUER_URL silently ran the development
	// policy. DevMode is that discriminator now. Set via BOWRAIN_APP_PUBLIC_URL.
	AppPublicURL string

	// DevMode marks this process as a development instance, and is the single
	// explicit answer to "is this production?".
	//
	// It carries the same signal as --allow-insecure-dev / BOWRAIN_ALLOW_INSECURE_DEV,
	// which already gates the startup-config check and direct device approval.
	// The reasoning there applies unchanged here, and is worth repeating: a
	// security policy rides on one deliberate "this is a development box"
	// statement, never on an inference from how some unrelated field happens to
	// be configured.
	//
	// False, the zero value, means production, so the strict policy is what
	// you get by omission and by mistake. Development is opted into.
	DevMode bool

	// PublicSiteURL is the origin of the marketing landing site (e.g.
	// "https://bowrain.cloud"). It is same-site with the app (shared registrable
	// domain) but a DIFFERENT origin, so the landing's credentialed fetch of
	// GET /api/v1/auth/whoami (used to render the signed-in CTA) needs CORS with
	// credentials. This exact origin may read that route and no other. Empty
	// (default) opens no route to a site. Set via BOWRAIN_PUBLIC_SITE_URL.
	PublicSiteURL string

	// Terms are the terms of service that people accept for an account. Set via
	// BOWRAIN_TERMS_URL, BOWRAIN_PRIVACY_URL and BOWRAIN_TERMS_VERSION.
	Terms TermsConfig

	// AuthProvider selects the upstream identity provider the server is wired
	// to: "keycloak" (default; self-host/dev) or "cognito" (hosted prod). The
	// OIDC verification path is provider-agnostic (issuer-URL driven either
	// way); this only steers provider-specific behavior: how an email address
	// changes and a sign-in is deleted (Keycloak's admin API, or the person's own
	// access with Cognito), and the logout URL (RP-initiated end_session vs Cognito's /logout). Empty
	// is treated as "keycloak".
	AuthProvider string

	// PasskeysEnabled gates the self-service passkey (WebAuthn) management
	// feature. Default (false) ships it dark: the CredentialManager is not
	// constructed, so the account-security endpoints return 503 and the web
	// Security card renders nothing. Enable it (BOWRAIN_PASSKEYS_ENABLED=true)
	// once the Cognito WebAuthn Relying Party ID and upstream-token retention
	// are verified in the target environment.
	PasskeysEnabled bool

	// CognitoEmailChange lets people change their email address with Cognito. The
	// user pool has to keep the old address active until the new one is verified
	// (user_attribute_update_settings), because otherwise a person can sign in with
	// neither address before they enter the code. The server cannot read that
	// setting, so the default is false, and the account page then shows the address
	// only. Set via BOWRAIN_COGNITO_EMAIL_CHANGE.
	CognitoEmailChange bool

	// SignInPage lets people sign up and sign in on Bowrain's own page, with a code by
	// email or a passkey. Only Cognito supports it. The user pool needs EMAIL_OTP as a
	// first factor, and the app client the flow ALLOW_USER_AUTH. Default (false) keeps the
	// provider's page. The web app has to have the page before this is set, and the
	// SecretsKey is required. Set via BOWRAIN_SIGNIN_PAGE.
	SignInPage bool

	// SignInCodeValidity is how long a code of that page is taken. It must not be longer
	// than the app client's AuthSessionValidity, which the server cannot read. Zero is
	// Cognito's default of three minutes. Set via BOWRAIN_SIGNIN_CODE_MINUTES.
	SignInCodeValidity time.Duration

	// AllowUnverifiedEmail opts OUT of requiring a verified email at login.
	// Default (false) is fail-safe: the OIDC callback rejects an ID token whose
	// email_verified claim is not true. This matters because login provisioning
	// links accounts by email, so an IdP that asserts an UNVERIFIED email (e.g. a
	// federated social provider) could otherwise link into an existing account.
	// Only set true for a trusted single-IdP dev setup that does not verify email.
	AllowUnverifiedEmail bool

	// ForceSecureCookies forces the Secure flag on session cookies regardless of
	// the request scheme. It matters in any TLS-fronted deployment (e.g. behind
	// CloudFront→ALB, where TLS terminates at the edge and the task sees the
	// scheme only via X-Forwarded-Proto), so a proxy-header change can never
	// silently emit non-Secure session cookies.
	//
	// Defaulted true whenever DevMode is false (see ApplyDefaults). Otherwise a
	// deployment that simply never heard of this setting depends on a header it
	// does not control for whether its session cookie is Secure, and echo's
	// Scheme() will believe four different forwarded-proto headers from anyone
	// who sends them. Development keeps it false: browsers drop Secure cookies
	// over plain http, which is what every local stack serves.
	ForceSecureCookies bool

	// Keycloak Admin API, used to write through email changes initiated
	// from the Bowrain UI. Empty values disable Bowrain-managed email change
	// (the UI surfaces an error if the user attempts the flow).
	//
	// KeycloakAdminURL should point at an in-cluster URL (e.g.
	// "http://keycloak.identity.svc.cluster.local:8080") so admin traffic
	// stays inside the cluster and never traverses the public ingress.
	// The token endpoint and admin endpoints both resolve from this URL,
	// not from the browser-facing OIDCPublicURL.
	KeycloakAdminURL          string
	KeycloakRealm             string // Realm name (default: "bowrain")
	KeycloakAdminClientID     string // Service-account client ID with realm-management:manage-users
	KeycloakAdminClientSecret string

	// Email: SMTP sender.
	// Set SMTPHost + SMTPFrom for unauthenticated relay (local dev / Mailpit).
	// Set SMTPUsername + SMTPPassword for authenticated SMTP (production).
	// Set SMTPUseTLS=true for implicit TLS (port 465 / SMTPS).
	SMTPHost     string // SMTP server host:port  (e.g. "smtp.example.com:587")
	SMTPFrom     string // Sender address         (e.g. "noreply@bowrain.cloud")
	SMTPUsername string // SMTP auth username     (empty = no auth)
	SMTPPassword string // SMTP auth password
	SMTPUseTLS   bool   // Use implicit TLS (SMTPS); false = try STARTTLS

	// Email: Resend API sender (alternative to SMTP for SaaS deployments).
	// When ResendAPIKey is set, Resend is used instead of SMTP.
	// SMTPFrom is reused as the "from" address.
	ResendAPIKey string // Resend API key (sk_live_…)

	// WebUIDir is the path to built web UI static files (development only).
	// In production, the web UI is served by a separate container (bowrain-web).
	WebUIDir string

	// GitHub App credentials (forge delivery in app mode). When all three are
	// set, the server authenticates to installed repositories as the app:
	// forge connectors with `auth: app` carry no tokens, and the app-level
	// webhook endpoint (/api/webhooks/github-app) accepts push events for
	// every installation. Register the app once (see the connectors guide);
	// GitHub generates the key and the app id at registration.
	GitHubAppID            string // numeric app id
	GitHubAppPrivateKey    string // PEM (the downloaded .pem file's contents)
	GitHubAppWebhookSecret string // the app's webhook secret
	// The app's OAuth client, for the GitHub sign-in that proves a person
	// administers an installation before a workspace may use it.
	GitHubAppClientID     string
	GitHubAppClientSecret string

	// GitHubAPIURL is the base URL of the GitHub REST API the app calls
	// (GITHUB_API_URL). Empty means https://api.github.com. A GitHub
	// Enterprise Server deployment sets https://<host>/api/v3. The value must
	// be an absolute http(s) URL; otherwise the app is disabled at boot.
	GitHubAPIURL string

	// Blob storage (Bowrain AD-007)
	BlobBackend         string // "s3", "local" (default: "local")
	BlobStorageLocalDir string // Local blob storage root directory

	// Sync protocol (Bowrain AD-009)
	MaxPushBytes int64 // Max total upload size per push (default: 256MB)

	// External services
	RedisURL      string // Redis connection string for caching and session state
	RedisPassword string // Redis password (overrides any password in RedisURL)

	// Platform AI provider: the server-chosen backend used for synchronous
	// editor translations on the platform (credit-metered) path, when the caller
	// brings no key of their own. It mirrors the worker's BOWRAIN_PLATFORM_*
	// selection so async jobs and interactive translation resolve the same
	// upstream. On the hosted cloud this is AWS Bedrock via the ECS task role
	// (PlatformProvider="bedrock", no API key); PlatformModel must be a Bedrock
	// inference-profile id. Empty on self-hosted deployments with no platform key.
	PlatformProvider string // aiprovider id (e.g. "bedrock", "openai"); "" = no platform provider
	PlatformModel    string // model / inference-profile id for the platform provider
	PlatformBaseURL  string // optional endpoint override for the platform provider

	// PseudoAI lists the workspaces allowed a provider config of type
	// pseudo-ai ($BOWRAIN_PSEUDO_AI_WORKSPACES), the simulated provider used
	// to exercise the AI path at no cost. Every other workspace is refused
	// when it saves, tests or translates with one. The zero value allows none.
	PseudoAI jobs.PseudoAIAccess

	// ConnectorDeliveryMax is how many forge file deliveries this instance
	// runs at once, across workspaces. Each holds its files in memory.
	ConnectorDeliveryMax int // default: 4

	// ConnectorDeliveryWorkspaceMax is how many of those one workspace may
	// run, so one workspace cannot take every slot.
	ConnectorDeliveryWorkspaceMax int // default: 2

	// Billing (Bowrain AD-018)
	StripeSecretKey     string
	StripeWebhookSecret string
	// StripePublishableKey is the key the browser uses for the payment form in
	// the Billing page. Without it the page opens Stripe's own pages.
	StripePublishableKey string
	// StripeOptions change the client of StripeSecretKey. A test sends the requests
	// to a server of its own with them.
	StripeOptions []billing.StripeOption
	// StripeSandbox is the account of the workspaces that test payment.
	StripeSandbox StripeSandboxConfig
	// WorkspacePlan is the plan of every workspace on a server that sells none
	// (billing.ParseWorkspacePlan). Empty gives a new account its trial.
	WorkspacePlan billing.Plan
	PostHogAPIKey string
	PostHogHost   string

	// Admin control plane (Bowrain AD-018)
	AdminOIDCIssuerURL    string
	AdminOIDCClientID     string
	AdminOIDCClientSecret string

	// AllowInsecureAdminAuth opts the /api/admin/* control plane into the
	// plain user-JWT fallback when no admin OIDC verifier is configured.
	//
	// SECURITY: with this enabled and no AdminVerifier, ANY valid user JWT or
	// session is accepted by admin routes, with no admin-role check. This
	// is intended only for local development. It is deliberately NOT the
	// default: in production the admin API must be gated by AdminGuard (an
	// admin-realm OIDC verifier), and absent that the routes are not mounted at
	// all so a missing/failed admin-OIDC config can never silently fall back to
	// accepting regular-user tokens (privilege escalation).
	AllowInsecureAdminAuth bool

	// AllowInsecureDeviceAuth opts the device authorization flow (RFC 8628)
	// into direct approval: /device/verify marks the pending device code
	// authorized straight from the browser request instead of routing the
	// person at the keyboard through the identity provider.
	//
	// SECURITY: with this enabled, an unauthenticated request authorizes a
	// pending device for whatever identity it names, and the subsequent poll
	// mints a platform token for the EXISTING account with that email, with no
	// proof of identity. It exists so local development and the e2e and
	// harness stacks can complete the device flow without a browser login.
	// It is off by default, with no silent fallback. With it off, verification
	// always goes through OIDC. A server with no OIDC provider refuses to
	// verify: a misconfigured production deploy lands in that state, and
	// failing open there would hand out sessions for the asking.
	AllowInsecureDeviceAuth bool

	// DisposableStack marks the server as a disposable test stack, reported
	// on /api/v1/health. The e2e suites delete every project in the
	// workspace they use and run only against a server that reports it. It
	// is accepted only on a development server (AllowInsecureDeviceAuth).
	DisposableStack bool

	// Audit (Phase 2). AuditRetentionDays prunes audit_log rows older than the
	// given number of days (0 = keep forever). AuditSIEMWebhookURL forwards
	// every event as NDJSON to an external SIEM/log sink (empty = disabled).
	AuditRetentionDays  int
	AuditSIEMWebhookURL string
}

// ServerConfig is a deprecated alias for [Config].
//
// Deprecated: Use [Config] instead.
type ServerConfig = Config

// Auth provider identifiers for [Config.AuthProvider]. Empty is treated as
// [AuthProviderKeycloak].
const (
	AuthProviderKeycloak = "keycloak"
	AuthProviderCognito  = "cognito"
)

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		Port: 8080,
		Host: "0.0.0.0",
	}
}

// DefaultServerConfig is a deprecated alias for [DefaultConfig].
//
// Deprecated: Use [DefaultConfig] instead.
func DefaultServerConfig() Config {
	return DefaultConfig()
}
