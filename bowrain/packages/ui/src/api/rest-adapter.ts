import type {
  BillingAccount,
  BillingInvoice,
  ContextCard,
  ContextDecision,
  ContextDecisionResult,
  ContextItemRef,
  EditorSeats,
  PaymentForm,
  FormLook,
  PaymentFormRequest,
  PaymentOutcome,
  PlanChangePreview,
  PlanChoice,
  Purchase,
  ReviewInvolvement,
  ServerBillingAccount,
  ServerBillingInvoice,
  ServerEditorSeats,
  ServerPaymentForm,
  ServerPaymentOutcome,
  ServerPlanChangePreview,
  ServerPurchase,
  ServerReviewPlan,
  WithdrawalStatus,
} from "@neokapi/bowrain-client";
import {
  ROUTES as BOWRAIN_ROUTES,
  billingAccountFromServer,
  billingInvoiceFromServer,
  editorSeatsFromServer,
  feedQueryString,
  lensFromServer,
  normalizeFeedEntry,
  paymentFormFromServer,
  paymentFormToServer,
  paymentOutcomeFromServer,
  planChangePreviewFromServer,
  planChangeToServer,
  purchaseFromServer,
} from "@neokapi/bowrain-client";
import { CHANGE_RESULT_SCHEMA_ID } from "@neokapi/contract-types";
import type {
  FieldSave,
  Passage,
  PassageRequest,
  ReadPage,
  ReadRequest,
} from "@neokapi/contract-types";
import type { ComponentSchema } from "@neokapi/ui-primitives";
import type {
  KeptRule,
  QueuePage,
  ReaderFile,
  KeepAsked,
  RuleConsequence,
  RuleDecideResult,
  RulesDecideView,
  ScreenMember,
} from "@neokapi/project-screens";
import { knownKinds } from "@neokapi/project-screens";
import { ApiError, apiErrorFromResponse } from "../errors/ApiError";
import { asFlowChanged } from "../errors/FlowChangedError";
import { asNetworkError } from "../errors/NetworkError";
import type { ApiAdapter } from "./adapter";
import type { ChangeResult, ContentChangeSet } from "@neokapi/editor";
import type {
  User,
  Workspace,
  HandOverResponse,
  AccountDeletion,
  WorkspaceDeletion,
  Membership,
  ProjectInfo,
  CallerPermissions,
  WorkspacePermissions,
  WorkspaceReadOnly,
  ProjectReadOptions,
  UploadFilesResult,
  ConfigResponse,
  PublicPlatformConfig,
  BlockInfo,
  TranslationStats,
  WordCountResult,
  FileTranslation,
  TranslatedFile,
  TranslatedFileRequest,
  ProviderConfig,
  ProviderConfigWithKey,
  MemoryEntryInfo,
  MemorySearchResult,
  MemoryUpdateRequest,
  MemoryMatchInfo,
  ConceptInfo,
  TermSearchResult,
  AddConceptRequest,
  BlockTermMatch,
  ReviewContext,
  BlockNote,
  BlockHistoryEntry,
  LocaleInfo,
  FormatInfo,
  ToolInfo,
  FlowDefinitionInfo,
  Invite,
  AcceptInviteResponse,
  ClaimProjectResponse,
  ApiToken,
  CreateApiTokenResponse,
  CheckIssue,
  FileCheckResult,
  AutomationRule,
  AutomationEvent,
  AutomationRun,
  AutomationStep,
  AutomationLogEntry,
  SaveAutomationRuleRequest,
  NotificationInfo,
  StreamInfo,
  StreamDiffResult,
  StreamMergeResult,
  CreateStreamRequest,
  StreamTag,
  StreamTagKind,
  CreateStreamTagRequest,
  CollectionInfo,
  DocumentsPage,
  DocumentsRequest,
  ReviewLanguagesInfo,
  CreateCollectionRequest,
  ConnectorInfo,
  PullRequestCommentMode,
  ConnectorDeliveryOutcome,
  ConnectorSyncStatus,
  ConnectorContentItem,
  AuditEntry,
  AuditQuery,
  AuditChainVerification,
  BlockWorkflowStatus,
  SoDMode,
  Group,
  GroupRoleBinding,
  DenyRule,
  DenyRuleInput,
  RestorePointOptions,
  ArchivedProject,
  TranslationDashboardStats,
  TranslationDashboardItemOpts,
  FeedLedShow,
  FeedLedToPage,
  FeedPage,
  FeedQuery,
  ConvergePolicy,
  ConvergenceRun,
  ConvergenceStream,
  StoppedDrafting,
  FirstImport,
  FirstImportStarted,
  TryAgainResult,
  RecheckResult,
  OlderPrompt,
  OlderPromptDecision,
  ConvergenceEstimate,
  NotificationPreference,
  NotificationPreferenceChange,
  BillingOverview,
  BillingPlan,
  BillingStatus,
  BillingPlansResponse,
  BillingUsageBreakdown,
  ModelUsageResponse,
  CreditLedgerEntry,
  RoleTemplate,
  ProjectMembership,
  DigestSettingsDTO,
  OnboardingStatus,
  SlugCheckResponse,
  EmailChange,
  EmailChangeConfirmResponse,
  GitHubAccount,
  Terms,
  UsageData,
  AccountSecurity,
  PasskeyListResponse,
  PasskeyRegisterStartResponse,
  PasskeyRegisterFinishRequest,
  SlugReservation,
  ApprovePassingRequest,
  ApprovePassingResult,
  SourceProposal,
  SourceProposalDecision,
  CreateSourceProposalRequest,
  ConflictAnswer,
  DecideConflictResult,
  DecideSourceProposalResult,
  ContextScanRequest,
  ContextScanUploadResult,
  ContextScanJob,
  ContextScanCheckResult,
  GitHubSignInResult,
  InstallationRepo,
  BindInstallationRepoRequest,
  BindInstallationRepoResult,
  RepoDetection,
  RepoDetectOptions,
  ModelRecommendationsResponse,
  ReviewQueueQuery,
  ContextUses,
  PendingReviewEntry,
  BlockQueryOptions,
  BlockCounts,
  ItemInfo,
  BulkDeleteResult,
  ConnectorStatusBatch,
  AutomationHistoryPage,
  CreditLedgerQuery,
  CreditLedgerPage,
  ContextScanApproveRequest,
  ContextScanApproveResult,
  ApproveAxisRequest,
  PendingRecipeChange,
  ProjectCheckStarted,
  JobState,
  ProposedChanges,
  DecideRuleRequest,
  SuggestionAssignment,
} from "../types/api";
import type {
  VoiceProfile,
  VoiceSummary,
  ScoreTrend,
  CreateVoiceProfileRequest,
  DriftResult,
  VoiceRollup,
  VoiceRollupOptions,
  VoiceCorrectionRequest,
  VoiceCorrectionResult,
} from "../voice/types";
import type {
  ListConceptsParams,
  ConceptStory,
  ConceptRelation,
  ConceptUsage,
  AddConceptRelationRequest,
  RelationScope,
  Observation,
  AddObservationRequest,
  Comment,
  AddCommentRequest,
  Market,
  MarketRequest,
  ChangeSet,
  ChangeSetDetail,
  ChangeSetStatus,
  ChangeSetOp,
  AddChangeSetOpRequest,
  CreateChangeSetRequest,
  UpdateChangeSetRequest,
  ReviewRequest,
  ChangeSetImpact,
  ConceptStatusCounts,
  LocaleCoverageReport,
  MergeResult,
} from "../types/brand-graph";
import type { ContextProfilesResponse } from "../types/context-profiles";
import type {
  ChannelAliasJudgement,
  ChannelAliasProposal,
  ChannelAliasProposalsResponse,
  ChannelProposalStatus,
} from "../types/channel-proposals";
import type { ConceptProjects, ConceptProjectsQuery } from "../types/context-graph";
import type {
  CreatePinnedInput,
  DecisionContextAnswer,
  ExplainAnswer,
  FeedTouched,
  AxisFilter,
  ImpactAnswer,
  ImpactChange,
  LensQuery,
  LensSummary,
  MapSummary,
  NeighboursAnswer,
  PinnedCollection,
  PinnedItemInput,
  PinnedListAnswer,
  PinnedReview,
  RedraftRequest,
  RedraftResult,
  RenamePinnedInput,
  SimilarAnswer,
  SimilarMode,
} from "@neokapi/context-explorer";
import { flowDefinitionFromWire, flowDefinitionsFromWire } from "./flowDefinition";

/**
 * Encode a value for use as a single URL path segment, preserving the colon.
 * Concept IDs may be `term:<hash>`; `:` is path-legal (RFC 3986 pchar) and the
 * server stores/matches IDs verbatim, so encodeURIComponent's `%3A` would 404.
 * Everything else (notably `/`) is still encoded.
 */
function encodeConceptSegment(id: string): string {
  return encodeURIComponent(id).replace(/%3A/gi, ":");
}

/**
 * The billing payloads exactly as the server sends them (Go JSON, snake_case).
 * They exist so the mapping into the UI's camelCase billing types is typed rather
 * than a cast: the previous code declared the server returned the UI shape, which
 * it never did, and TypeScript had no way to notice.
 */
interface BillingSubscriptionDTO {
  plan: BillingPlan;
  status: BillingStatus;
  seat_count: number;
  stripe_customer_id?: string;
  stripe_subscription_id?: string;
  current_period_start?: string;
  current_period_end?: string;
  cancel_at?: string;
  trial_ends_at?: string;
  sandbox?: boolean;
}

interface CreditLedgerEntryDTO {
  id: number | string;
  amount: number;
  balance_after: number;
  operation: string;
  reference_id?: string;
  created_at: string;
}

/**
 * Connector sync status exactly as the Go server marshals it: `connector.SyncStatus`
 * has no JSON tags, so every field is PascalCase. Mapped into the UI's camelCase
 * ConnectorSyncStatus so consumers never touch the wire casing.
 */
/**
 * The wire shape of `core/venue/connector.SyncStatus`, which the per-connector and
 * batch status routes answer with, together with the connector's last delivery.
 * The adapter normalises it into the camelCase {@link ConnectorSyncStatus} the
 * surfaces read.
 */
interface ConnectorSyncStatusDTO {
  connector_id: string;
  last_sync: string;
  item_count: number;
  file_count: number;
  word_count: number;
  pending_pull: number;
  pending_push: number;
  errors: string[] | null;
}

interface ConnectorStatusResponseDTO extends ConnectorSyncStatusDTO {
  last_delivery?: ConnectorLastDeliveryDTO;
  files_not_read?: number;
  files_not_translated?: number;
}

/** The wire shape of `store.ConnectorLastDelivery`. */
interface ConnectorLastDeliveryDTO {
  project_id: string;
  at: string;
  outcome: ConnectorDeliveryOutcome;
  files: number;
  left_out: number;
  left_out_paths: string[];
}

/** One DTO → the camelCase status, shared by the single and batch reads. */
function connectorSyncStatus(dto: ConnectorStatusResponseDTO): ConnectorSyncStatus {
  return {
    connectorId: dto.connector_id,
    lastSync: dto.last_sync,
    itemCount: dto.item_count,
    fileCount: dto.file_count,
    wordCount: dto.word_count,
    pendingPull: dto.pending_pull,
    pendingPush: dto.pending_push,
    errors: dto.errors ?? [],
    lastDelivery: dto.last_delivery && {
      at: dto.last_delivery.at,
      outcome: dto.last_delivery.outcome,
      files: dto.last_delivery.files,
      leftOut: dto.last_delivery.left_out,
      leftOutPaths: dto.last_delivery.left_out_paths,
    },
    filesNotRead: dto.files_not_read,
    filesNotTranslated: dto.files_not_translated,
  };
}

/**
 * RestApiAdapter talks to the neokapi REST server.
 * Used by the web apps (apps/web and apps/kapi-web).
 *
 * Supports two auth modes:
 * - Bearer token mode (desktop/CLI): token set via setToken(), sent as Authorization header.
 * - Cookie mode (web): no token set, browser sends HttpOnly cookies automatically.
 */
/**
 * A fetch-compatible transport. Defaults to the global `fetch`; the desktop
 * passes one backed by a Wails ProxyRequest binding so all server calls the
 * desktop doesn't implement with a dedicated binding go Go-side (keychain auth,
 * no webview-origin/CORS concerns) through this same adapter.
 */
export type ApiTransport = (input: string, init?: RequestInit) => Promise<Response>;

/**
 * Build the typed ApiError thrown on a non-OK response: the server's error
 * envelope parsed into `{ code, message, referenceId, status, details }`,
 * tolerating legacy shapes (no message/reference, plain-text bodies).
 *
 * The reference falls back to the `X-Request-ID` response header so it is
 * available even when the body is not our JSON envelope (gateway 502s, empty
 * bodies, text/blob endpoints).
 */
function httpError(resp: Response, body: string): Error {
  return apiErrorFromResponse(resp.status, body, resp.headers.get("X-Request-ID"));
}

/** Names a request, so that its sender knows the events the server relays about it. */
const requestIdHeader = (id: string | undefined): Record<string, string> =>
  id ? { "X-Request-ID": id } : {};

/** Whether a response body is a change result (kapi.change-result/v1). */
function isChangeResult(body: unknown): body is ChangeResult {
  return (
    typeof body === "object" &&
    body !== null &&
    (body as { schema?: unknown }).schema === CHANGE_RESULT_SCHEMA_ID
  );
}

export class RestApiAdapter implements ApiAdapter {
  private baseUrl: string;
  private token: string | null;
  private refreshToken: string | null;
  protected fetchImpl: ApiTransport;

  /** Called when tokens are refreshed so the consumer can persist them. */
  onTokenRefresh?: (token: string, refreshToken: string) => void;

  /** Called when the session is invalid and the user must re-authenticate. */
  onSessionExpired?: () => void;

  private refreshPromise: Promise<boolean> | null = null;

  constructor(baseUrl: string = "", token: string | null = null, transport?: ApiTransport) {
    this.baseUrl = baseUrl;
    this.token = token;
    this.refreshToken = null;
    const send: ApiTransport = transport ?? ((input, init) => fetch(input, init));
    // A request that never reached the server rejects as a NetworkError, which
    // the error notice renders as such rather than as the browser's message.
    this.fetchImpl = (input, init) =>
      send(input, init).catch((e: unknown) => {
        throw asNetworkError(e);
      });
  }

  setToken(token: string) {
    this.token = token || null;
  }

  getToken(): string | null {
    return this.token;
  }

  setRefreshToken(rt: string) {
    this.refreshToken = rt || null;
  }

  private headers(): Record<string, string> {
    const h: Record<string, string> = { "Content-Type": "application/json" };
    if (this.token) {
      h["Authorization"] = `Bearer ${this.token}`;
    } else {
      // Cookie (BFF) mode: send the CSRF header the server requires on
      // cookie-authenticated, state-changing requests. Any non-empty value
      // works: the guard is header *presence*, which a cross-origin page
      // cannot forge without a CORS preflight the server rejects. Omitted in
      // Bearer mode (native apps), where token auth is CSRF-exempt server-side
      // and a cross-origin custom header would force an unwanted preflight.
      h["X-Bowrain-Csrf"] = "1";
    }
    return h;
  }

  /**
   * Use the shared authentication and CSRF headers for multipart requests.
   * Omit Content-Type so the browser supplies the multipart boundary.
   */
  private uploadHeaders(): Record<string, string> {
    const h = this.headers();
    delete h["Content-Type"];
    return h;
  }

  /**
   * Attempt a session refresh, one for all that ask at the same time, without
   * carrying a request. An event stream that was refused with a 401 calls it
   * before it is opened again.
   */
  async refreshSession(): Promise<boolean> {
    if (!this.refreshPromise) {
      this.refreshPromise = this.tryRefresh().finally(() => {
        this.refreshPromise = null;
      });
    }
    return this.refreshPromise;
  }

  /**
   * Refresh the access token using the saved token or HttpOnly refresh cookie.
   * False means that the server refused, so the session is over. A server that
   * does not answer, or fails, has said nothing about the session: this rejects,
   * and the request that needed the token fails with the same error.
   * Cookie mode sends an empty body. Derive headers from headers() so the
   * state-changing cookie request includes the required CSRF token.
   */
  private async tryRefresh(): Promise<boolean> {
    const resp = await this.fetchImpl(`${this.baseUrl}/api/v1/auth/refresh`, {
      method: "POST",
      headers: this.headers(),
      credentials: "same-origin",
      body: JSON.stringify(this.refreshToken ? { refresh_token: this.refreshToken } : {}),
    });
    if (resp.status >= 500 || resp.status === 429) throw httpError(resp, await resp.text());
    if (!resp.ok) return false;
    const data = await resp.json();
    if (data.access_token) {
      this.token = data.access_token;
      this.refreshToken = data.refresh_token;
      this.onTokenRefresh?.(data.access_token, data.refresh_token);
    }
    return true;
  }

  /**
   * Sends one request and answers its response. An expired session is renewed
   * once and the request sent again; a refusal is thrown as an ApiError.
   */
  private async send(
    path: string,
    init: RequestInit | undefined,
    headers: () => Record<string, string>,
  ): Promise<Response> {
    const request = () =>
      this.fetchImpl(`${this.baseUrl}${path}`, {
        ...init,
        headers: { ...headers(), ...(init?.headers as Record<string, string>) },
        credentials: "same-origin",
      });
    let resp = await request();
    if (resp.status === 401) {
      if (!(await this.refreshSession())) {
        this.onSessionExpired?.();
        // Block forever: the page is redirecting to login. Throwing would cause
        // React Query to flash error UI before the navigation completes.
        return new Promise<Response>(() => {});
      }
      resp = await request(); // with the new token
    }
    if (!resp.ok) throw httpError(resp, await resp.text());
    return resp;
  }

  private async fetchJSON<T>(path: string, init?: RequestInit): Promise<T> {
    const resp = await this.send(path, init, () => this.headers());
    if (resp.status === 204) return undefined as T;
    return resp.json();
  }

  private async fetchText(path: string, init?: RequestInit): Promise<string> {
    return (await this.send(path, init, () => this.headers())).text();
  }

  /** Returns the ref path segment (defaults to "main"). */
  private ref(stream?: string): string {
    return encodeURIComponent(stream || "main");
  }

  /** Project prefix: /api/v1/{ws}/{projectId} */
  private projectEp(ws: string, projectId: string): string {
    return `/api/v1/${ws}/${encodeURIComponent(projectId)}`;
  }

  // ── Config ──────────────────────────────────────────────────────────────

  async getConfig(): Promise<ConfigResponse> {
    return this.fetchJSON("/api/v1/info");
  }

  async getPublicPlatformConfig(): Promise<PublicPlatformConfig> {
    return this.fetchJSON("/api/v1/config");
  }

  // ── Auth ─────────────────────────────────────────────────────────────────

  async getCurrentUser(): Promise<User | null> {
    // Bypass the standard fetchJSON 401-handling path. fetchJSON treats 401
    // as "session expired" and redirects via onSessionExpired, returning a
    // never-resolving promise to suppress error flicker during navigation.
    // That's wrong for getCurrentUser: this method IS the check for
    // "do we have a session?", and an unauthenticated 401 is the expected
    // negative answer, not a session-expiry. Returning null lets callers
    // (ClaimPage, JoinPage) render their unauthenticated UI instead of
    // hanging on the loading spinner forever.
    //
    // A 401 also comes back when only the access token has expired. The refresh
    // tells the two apart: after it, the request goes out once more.
    const request = () =>
      this.fetchImpl(`${this.baseUrl}/api/v1/auth/me`, {
        headers: this.headers(),
        credentials: "same-origin",
      });
    try {
      let resp = await request();
      if (resp.status === 401 && (await this.refreshSession())) resp = await request();
      if (!resp.ok) return null;
      return (await resp.json()) as User;
    } catch {
      return null;
    }
  }

  // ── Account management ──────────────────────────────────────────────────
  // Onboarding picks the personal-workspace handle on first sign-in. Email
  // change is Bowrain-managed: a verification link is sent to the new
  // address; confirmation writes through to Keycloak via its admin API and
  // updates the local user record.

  async getOnboardingStatus(): Promise<OnboardingStatus> {
    return this.fetchJSON("/api/v1/auth/me/onboarding");
  }

  async completeOnboarding(
    slug: string,
    displayName?: string,
    termsVersion?: string,
  ): Promise<Workspace> {
    return this.fetchJSON("/api/v1/auth/me/onboarding", {
      method: "POST",
      body: JSON.stringify({
        slug,
        display_name: displayName ?? "",
        terms_version: termsVersion,
      }),
    });
  }

  async acceptTerms(version: string): Promise<Terms> {
    return this.fetchJSON("/api/v1/auth/me/terms", {
      method: "POST",
      body: JSON.stringify({ version }),
    });
  }

  async checkSlug(slug: string): Promise<SlugCheckResponse> {
    return this.fetchJSON(`/api/v1/auth/check-slug?slug=${encodeURIComponent(slug)}`);
  }

  async getEmailChange(): Promise<EmailChange> {
    return this.fetchJSON("/api/v1/auth/me/email");
  }

  async requestEmailChange(newEmail: string, returnPath: string): Promise<{ sign_in_url: string }> {
    return this.fetchJSON("/api/v1/auth/me/email", {
      method: "POST",
      body: JSON.stringify({ new_email: newEmail, return: returnPath }),
    });
  }

  async confirmEmailCode(code: string): Promise<EmailChangeConfirmResponse> {
    return this.fetchJSON("/api/v1/auth/me/email/code", {
      method: "POST",
      body: JSON.stringify({ code }),
    });
  }

  async cancelEmailChange(): Promise<void> {
    await this.fetchJSON("/api/v1/auth/me/email", { method: "DELETE" });
  }

  async answerUsageData(allowed: boolean): Promise<UsageData> {
    return this.fetchJSON("/api/v1/auth/me/usage-data", {
      method: "PUT",
      body: JSON.stringify({ allowed }),
    });
  }

  async askUsageData(): Promise<{ ask: boolean }> {
    return this.fetchJSON("/api/v1/auth/me/usage-data/ask", { method: "POST" });
  }

  async getGitHubAccount(): Promise<GitHubAccount> {
    return this.fetchJSON("/api/v1/auth/me/github");
  }

  async githubAccountLinkUrl(): Promise<{ url: string }> {
    return this.fetchJSON("/api/v1/auth/me/github/link-url");
  }

  async linkGitHubAccount(code: string, state: string): Promise<GitHubAccount> {
    return this.fetchJSON("/api/v1/auth/me/github", {
      method: "POST",
      body: JSON.stringify({ code, state }),
    });
  }

  async unlinkGitHubAccount(): Promise<GitHubAccount> {
    return this.fetchJSON("/api/v1/auth/me/github", { method: "DELETE" });
  }

  async confirmEmailChange(token: string): Promise<EmailChangeConfirmResponse> {
    return this.fetchJSON("/api/v1/auth/email/confirm", {
      method: "POST",
      body: JSON.stringify({ token }),
    });
  }

  // ── Account security (passkeys) ─────────────────────────────────────────
  // The server relays only the WebAuthn ceremony (no identity-provider token
  // reaches the browser): the browser runs navigator.credentials.* on a
  // challenge and posts the result back. Managing credentials needs a
  // short-lived, self-service-scoped token the server obtains via an explicit
  // step-up; a 409 with error "elevation_required" means the caller should send
  // the user through /api/v1/account/security/elevate (see beginElevation).

  async getAccountSecurity(): Promise<AccountSecurity> {
    return this.fetchJSON("/api/v1/account/security");
  }

  async listPasskeys(): Promise<PasskeyListResponse> {
    return this.fetchJSON("/api/v1/account/passkeys");
  }

  async passkeyRegisterStart(): Promise<PasskeyRegisterStartResponse> {
    return this.fetchJSON("/api/v1/account/passkeys/register/start", {
      method: "POST",
    });
  }

  async passkeyRegisterFinish(req: PasskeyRegisterFinishRequest): Promise<void> {
    await this.fetchJSON("/api/v1/account/passkeys/register/finish", {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async deletePasskey(id: string): Promise<void> {
    await this.fetchJSON(`/api/v1/account/passkeys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  async adminListSlugReservations(): Promise<SlugReservation[]> {
    return this.fetchJSON("/api/admin/slug-reservations");
  }

  async adminReleaseSlugReservation(slug: string): Promise<void> {
    await this.fetchJSON("/api/admin/slug-reservations/release", {
      method: "POST",
      body: JSON.stringify({ slug }),
    });
  }

  // ── Workspaces ───────────────────────────────────────────────────────────

  async listWorkspaces(): Promise<Workspace[]> {
    return this.fetchJSON("/api/v1/workspaces");
  }

  async createWorkspace(name: string, slug: string): Promise<Workspace> {
    return this.fetchJSON("/api/v1/workspaces", {
      method: "POST",
      body: JSON.stringify({ name, slug }),
    });
  }

  async getWorkspace(slug: string): Promise<Workspace> {
    return this.fetchJSON(`/api/v1/${slug}`);
  }

  async updateWorkspace(slug: string, data: Partial<Workspace>): Promise<Workspace> {
    return this.fetchJSON(`/api/v1/${slug}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async getWorkspaceDeletion(slug: string): Promise<WorkspaceDeletion> {
    return this.fetchJSON(`/api/v1/${slug}/deletion`);
  }

  async deleteWorkspace(slug: string, name: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${slug}`, { method: "DELETE", body: JSON.stringify({ name }) });
  }

  async getAccountDeletion(): Promise<AccountDeletion> {
    return this.fetchJSON("/api/v1/account/deletion");
  }

  async deleteAccount(email: string, workspaceIds: string[]): Promise<{ sign_in_url: string }> {
    return this.fetchJSON("/api/v1/account/deletion", {
      method: "POST",
      body: JSON.stringify({ email, workspace_ids: workspaceIds }),
    });
  }

  // ── Members ──────────────────────────────────────────────────────────────

  async listMembers(workspaceSlug: string): Promise<Membership[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/members`);
  }

  async addMember(workspaceSlug: string, userId: string, role: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/members`, {
      method: "POST",
      body: JSON.stringify({ user_id: userId, role }),
    });
  }

  async updateMemberRole(workspaceSlug: string, userId: string, role: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/members/${userId}/role`, {
      method: "PUT",
      body: JSON.stringify({ role }),
    });
  }

  async removeMember(workspaceSlug: string, userId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/members/${userId}`, {
      method: "DELETE",
    });
  }

  async handOverWorkspace(workspaceSlug: string, userId: string): Promise<HandOverResponse> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/members/${userId}/hand-over`, {
      method: "POST",
    });
  }

  // ── Invites ──────────────────────────────────────────────────────────────

  async listInvites(workspaceSlug: string): Promise<Invite[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/invites`);
  }

  async createInvite(
    workspaceSlug: string,
    email: string,
    role: string,
    maxUses: number,
  ): Promise<Invite> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/invites`, {
      method: "POST",
      body: JSON.stringify({ email, role, max_uses: maxUses }),
    });
  }

  async deleteInvite(workspaceSlug: string, inviteId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/invites/${inviteId}`, {
      method: "DELETE",
    });
  }

  // ── Role Templates ───────────────────────────────────────────────────

  async listRoleTemplates(workspaceSlug: string): Promise<RoleTemplate[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/roles`);
  }

  async createRoleTemplate(
    workspaceSlug: string,
    data: {
      name: string;
      display_name: string;
      description: string;
      permissions: string[];
      position?: number;
    },
  ): Promise<RoleTemplate> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/roles`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateRoleTemplate(
    workspaceSlug: string,
    roleId: string,
    data: {
      name?: string;
      display_name?: string;
      description?: string;
      permissions?: string[];
      position?: number;
    },
  ): Promise<RoleTemplate> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/roles/${roleId}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteRoleTemplate(workspaceSlug: string, roleId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/roles/${roleId}`, {
      method: "DELETE",
    });
  }

  // ── Project Members ─────────────────────────────────────────────────

  async listProjectMembers(workspaceSlug: string, projectId: string): Promise<ProjectMembership[]> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/members`);
  }

  async addProjectMember(
    workspaceSlug: string,
    projectId: string,
    data: {
      user_id: string;
      role_id: string;
      languages?: string[];
      coordinates?: Record<string, string>;
    },
  ): Promise<ProjectMembership> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/members`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateProjectMember(
    workspaceSlug: string,
    projectId: string,
    userId: string,
    data: {
      role_id: string;
      languages?: string[];
      coordinates?: Record<string, string>;
    },
  ): Promise<ProjectMembership> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/members/${userId}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async removeProjectMember(
    workspaceSlug: string,
    projectId: string,
    userId: string,
  ): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/members/${userId}`, {
      method: "DELETE",
    });
  }

  // ── API Tokens ─────────────────────────────────────────────────────────

  async listApiTokens(workspaceSlug: string): Promise<ApiToken[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/tokens`);
  }

  async createApiToken(
    workspaceSlug: string,
    name: string,
    expireDays: number,
    scopes?: string[],
    toolName?: string,
  ): Promise<CreateApiTokenResponse> {
    const body: Record<string, unknown> = { name, expire_days: expireDays };
    if (scopes && scopes.length > 0) {
      body.scopes = scopes;
    }
    if (toolName) {
      body.tool_name = toolName;
    }
    return this.fetchJSON(`/api/v1/${workspaceSlug}/tokens`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async deleteApiToken(workspaceSlug: string, tokenId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/tokens/${tokenId}`, {
      method: "DELETE",
    });
  }

  async acceptInvite(code: string): Promise<AcceptInviteResponse> {
    return this.fetchJSON(`/api/v1/join/${code}`, { method: "POST" });
  }

  async claimProject(claimToken: string): Promise<ClaimProjectResponse> {
    return this.fetchJSON(`/api/v1/projects/claim`, {
      method: "POST",
      body: JSON.stringify({ claim_token: claimToken }),
    });
  }

  // ── Streams ─────────────────────────────────────────────────────────────

  private streamEp(ws: string, projectId: string) {
    return `${this.projectEp(ws, projectId)}/streams`;
  }

  async listStreams(workspaceSlug: string, projectId: string): Promise<StreamInfo[]> {
    return this.fetchJSON(this.streamEp(workspaceSlug, projectId));
  }

  async createStream(
    workspaceSlug: string,
    projectId: string,
    req: CreateStreamRequest,
  ): Promise<StreamInfo> {
    return this.fetchJSON(this.streamEp(workspaceSlug, projectId), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async getStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
  ): Promise<StreamInfo> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}`,
    );
  }

  async updateStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    data: { description?: string; properties?: Record<string, string> },
  ): Promise<StreamInfo> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}`,
      {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(data),
      },
    );
  }

  async deleteStream(workspaceSlug: string, projectId: string, streamName: string): Promise<void> {
    await this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}`,
      {
        method: "DELETE",
      },
    );
  }

  async diffStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    offset = 0,
  ): Promise<StreamDiffResult> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/diff?offset=${offset}`,
    );
  }

  async mergeStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    dryRun?: boolean,
  ): Promise<StreamMergeResult> {
    const params = dryRun ? "?dry_run=true" : "";
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/merge${params}`,
      {
        method: "POST",
      },
    );
  }

  async lockStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
  ): Promise<StreamInfo> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/lock`,
      { method: "POST" },
    );
  }

  async unlockStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
  ): Promise<StreamInfo> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/unlock`,
      { method: "POST" },
    );
  }

  // ── Stream Tags ────────────────────────────────────────────────────────────

  async listStreamTags(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
  ): Promise<StreamTag[]> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/tags`,
    );
  }

  async createStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    req: CreateStreamTagRequest,
  ): Promise<StreamTag> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/tags`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(req),
      },
    );
  }

  async getStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    tagName: string,
  ): Promise<StreamTag> {
    return this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/tags/${encodeURIComponent(tagName)}`,
    );
  }

  async deleteStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    tagName: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/tags/${encodeURIComponent(tagName)}`,
      { method: "DELETE" },
    );
  }

  async listProjectTags(
    workspaceSlug: string,
    projectId: string,
    kind?: StreamTagKind,
  ): Promise<StreamTag[]> {
    const params = kind ? `?kind=${encodeURIComponent(kind)}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/tags${params}`);
  }

  // ── Projects ─────────────────────────────────────────────────────────────

  async listProjects(workspaceSlug: string): Promise<ProjectInfo[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/projects`);
  }

  async createProject(
    workspaceSlug: string,
    name: string,
    defaultSourceLanguage: string,
    targetLanguages: string[],
  ): Promise<ProjectInfo> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/projects`, {
      method: "POST",
      body: JSON.stringify({
        name,
        default_source_language: defaultSourceLanguage,
        target_languages: targetLanguages,
      }),
    });
  }

  async getProject(
    workspaceSlug: string,
    projectId: string,
    _stream?: string,
    opts?: ProjectReadOptions,
  ): Promise<ProjectInfo> {
    // The default (no query) is the server's full detail shape. `view=summary`
    // drops the embedded item array, which the server would otherwise pay a
    // block read per item to build.
    const query = opts?.view === "summary" ? "?view=summary" : "";
    return this.fetchJSON(this.projectEp(workspaceSlug, projectId) + query);
  }

  async getCallerPermissions(workspaceSlug: string, projectId: string): Promise<CallerPermissions> {
    return this.fetchJSON(this.projectEp(workspaceSlug, projectId) + "/permissions");
  }

  async getWorkspacePermissions(workspaceSlug: string): Promise<WorkspacePermissions> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/permissions`);
  }

  async updateProject(
    workspaceSlug: string,
    projectId: string,
    data: {
      name?: string;
      target_languages?: string[];
      dashboard_visibility?: string;
      converge_policy?: ConvergePolicy;
      properties?: Record<string, string>;
    },
  ): Promise<ProjectInfo> {
    return this.fetchJSON(this.projectEp(workspaceSlug, projectId), {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(data),
    });
  }

  // Measured steerability (model recommendation sweeps).
  async getModelRecommendations(
    workspaceSlug: string,
    projectId: string,
  ): Promise<ModelRecommendationsResponse> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/model-recommendations`);
  }

  async refreshModelRecommendations(
    workspaceSlug: string,
    projectId: string,
  ): Promise<{ enqueued: number; locales: string[] }> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/model-recommendations/refresh`,
      { method: "POST" },
    );
  }

  async deleteProject(workspaceSlug: string, projectId: string): Promise<void> {
    await this.fetchJSON(this.projectEp(workspaceSlug, projectId), {
      method: "DELETE",
    });
  }

  async restoreProject(workspaceSlug: string, projectId: string): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/restore`, {
      method: "POST",
    });
  }

  async permanentlyDeleteProject(workspaceSlug: string, projectId: string): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/permanent`, {
      method: "DELETE",
    });
  }

  async listArchivedProjects(workspaceSlug: string): Promise<ArchivedProject[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/archived-projects`);
  }

  async restoreStream(workspaceSlug: string, projectId: string, streamName: string): Promise<void> {
    await this.fetchJSON(
      `${this.streamEp(workspaceSlug, projectId)}/${encodeURIComponent(streamName)}/restore`,
      { method: "POST" },
    );
  }

  async uploadFiles(
    workspaceSlug: string,
    projectId: string,
    files: File[],
    stream?: string,
  ): Promise<UploadFilesResult> {
    const formData = new FormData();
    for (const file of files) {
      formData.append("files", file);
    }
    const url = `${this.projectEp(workspaceSlug, projectId)}/items/${this.ref(stream)}`;
    const resp = await this.fetchImpl(`${this.baseUrl}${url}`, {
      method: "POST",
      headers: this.uploadHeaders(),
      credentials: "same-origin",
      body: formData,
    });
    if (!resp.ok) {
      const body = await resp.text();
      throw httpError(resp, body);
    }
    return resp.json();
  }

  async removeFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<ProjectInfo> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/items/${this.ref(stream)}?item=${encodeURIComponent(fileName)}`,
      { method: "DELETE" },
    );
  }

  // ── Collections ─────────────────────────────────────────────────────────

  /** A project's collections, which the server addresses by stream. */
  private collectionsEp(ws: string, projectId: string, stream?: string): string {
    return `${this.projectEp(ws, projectId)}/collections/${this.ref(stream)}`;
  }

  async listCollections(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<CollectionInfo[]> {
    return this.fetchJSON(this.collectionsEp(workspaceSlug, projectId, stream));
  }

  async createCollection(
    workspaceSlug: string,
    projectId: string,
    req: CreateCollectionRequest,
  ): Promise<CollectionInfo> {
    return this.fetchJSON(this.collectionsEp(workspaceSlug, projectId), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(req),
    });
  }

  async getCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<CollectionInfo> {
    return this.fetchJSON(
      `${this.collectionsEp(workspaceSlug, projectId)}/${encodeURIComponent(collectionId)}`,
    );
  }

  async updateCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    req: Partial<CreateCollectionRequest>,
  ): Promise<CollectionInfo> {
    return this.fetchJSON(
      `${this.collectionsEp(workspaceSlug, projectId)}/${encodeURIComponent(collectionId)}`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(req),
      },
    );
  }

  async deleteCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.collectionsEp(workspaceSlug, projectId)}/${encodeURIComponent(collectionId)}`,
      { method: "DELETE" },
    );
  }

  // ── Integration connectors (Bowrain AD-011) ─────────────────────────────
  // /:ws/connectors: workspace-scoped CMS/design/marketing integrations.
  // A connector is added once per workspace; fetch/publish carry the project
  // in the body so one connector can serve any project in the workspace.

  async listConnectors(workspaceSlug: string): Promise<ConnectorInfo[]> {
    return (await this.fetchJSON<ConnectorInfo[]>(`/api/v1/${workspaceSlug}/connectors`)) ?? [];
  }

  async addConnector(
    workspaceSlug: string,
    type: string,
    config: Record<string, string>,
  ): Promise<ConnectorInfo> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/connectors`, {
      method: "POST",
      body: JSON.stringify({ type, config }),
    });
  }

  async githubSignInUrl(workspaceSlug: string): Promise<{ url: string }> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/github/sign-in-url`);
  }

  async githubSignIn(
    workspaceSlug: string,
    code: string,
    state: string,
  ): Promise<GitHubSignInResult> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/github/sign-in`, {
      method: "POST",
      body: JSON.stringify({ code, state }),
    });
  }

  async listInstallationRepos(
    workspaceSlug: string,
    installationId: string,
  ): Promise<InstallationRepo[]> {
    return (
      (await this.fetchJSON<InstallationRepo[]>(
        `/api/v1/${workspaceSlug}/github/installations/${encodeURIComponent(installationId)}/repositories`,
      )) ?? []
    );
  }

  async detectInstallationRepo(
    workspaceSlug: string,
    installationId: string,
    repository: string,
    opts?: RepoDetectOptions,
  ): Promise<RepoDetection> {
    const slash = repository.indexOf("/");
    const owner = slash >= 0 ? repository.slice(0, slash) : repository;
    const name = slash >= 0 ? repository.slice(slash + 1) : "";
    const params = new URLSearchParams();
    if (opts?.scope) params.set("scope", opts.scope);
    if (opts?.patterns) params.set("patterns", opts.patterns);
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/github/installations/${encodeURIComponent(installationId)}/repositories/${encodeURIComponent(owner)}/${encodeURIComponent(name)}/detect${query}`,
    );
  }

  async bindInstallationRepo(
    workspaceSlug: string,
    installationId: string,
    req: BindInstallationRepoRequest,
  ): Promise<BindInstallationRepoResult> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/github/installations/${encodeURIComponent(installationId)}/repositories`,
      { method: "POST", body: JSON.stringify(req) },
    );
  }

  async updateConnector(
    workspaceSlug: string,
    connectorId: string,
    config: Record<string, string>,
  ): Promise<ConnectorInfo> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}`,
      { method: "PUT", body: JSON.stringify({ config }) },
    );
  }

  async removeConnector(workspaceSlug: string, connectorId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}`, {
      method: "DELETE",
    });
  }

  async setPullRequestComment(
    workspaceSlug: string,
    connectorId: string,
    mode: PullRequestCommentMode,
  ): Promise<void> {
    await this.fetchJSON(
      `/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}/pull-request-comment`,
      { method: "PUT", body: JSON.stringify({ mode }) },
    );
  }

  async getConnectorStatus(
    workspaceSlug: string,
    connectorId: string,
    opts?: { probe?: boolean },
  ): Promise<ConnectorSyncStatus> {
    // Default = the server's cheap stored read; probe=1 opts into the deep
    // live probe (a clone for git/forge) for explicit "Test"/manual paths.
    const dto = await this.fetchJSON<ConnectorStatusResponseDTO>(
      `/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}/status${
        opts?.probe ? "?probe=1" : ""
      }`,
    );
    return connectorSyncStatus(dto);
  }

  async getConnectorStatuses(
    workspaceSlug: string,
    connectorIds: string[],
    opts?: { probe?: boolean },
  ): Promise<ConnectorStatusBatch> {
    if (connectorIds.length === 0) return { statuses: {}, unknown: [] };
    const q = new URLSearchParams({ ids: connectorIds.join(",") });
    if (opts?.probe) q.set("probe", "1");
    const raw = await this.fetchJSON<{
      statuses: Record<string, ConnectorStatusResponseDTO>;
      unknown: string[] | null;
    }>(`/api/v1/${workspaceSlug}/connectors/status?${q.toString()}`);
    const statuses: Record<string, ConnectorSyncStatus> = {};
    for (const [id, dto] of Object.entries(raw.statuses ?? {})) {
      statuses[id] = connectorSyncStatus(dto);
    }
    return { statuses, unknown: raw.unknown ?? [] };
  }

  async readConnectorFiles(
    workspaceSlug: string,
    projectId: string,
    connectorId: string,
    files: number,
  ): Promise<{ files: number; files_not_read: number }> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/${encodeURIComponent(projectId)}/extraction/read`,
      { method: "POST", body: JSON.stringify({ connector_id: connectorId, files }) },
    );
  }

  async getFirstImport(workspaceSlug: string, projectId: string): Promise<FirstImport> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/${encodeURIComponent(projectId)}/convergence/first-import`,
    );
  }

  async translateFirstImport(
    workspaceSlug: string,
    projectId: string,
  ): Promise<FirstImportStarted> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/${encodeURIComponent(projectId)}/convergence/first-import`,
      { method: "POST" },
    );
  }

  async fetchConnector(
    workspaceSlug: string,
    connectorId: string,
    projectId: string,
    paths?: string[],
  ): Promise<{ items_fetched: number }> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}/fetch`,
      {
        method: "POST",
        body: JSON.stringify({ connector_id: connectorId, project_id: projectId, paths }),
      },
    );
  }

  async listConnectorContent(
    workspaceSlug: string,
    connectorId: string,
    projectId?: string,
  ): Promise<ConnectorContentItem[]> {
    // The server marshals connector.ContentItem verbatim (PascalCase), so the
    // items already match ConnectorContentItem, so no field mapping is needed.
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : "";
    const res = await this.fetchJSON<{ items?: ConnectorContentItem[] | null }>(
      `/api/v1/${workspaceSlug}/connectors/${encodeURIComponent(connectorId)}/content${query}`,
    );
    return res?.items ?? [];
  }

  async uploadToCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    files: File[],
    stream?: string,
  ): Promise<UploadFilesResult> {
    const formData = new FormData();
    for (const file of files) {
      formData.append("files", file);
    }
    const url = `${this.collectionsEp(workspaceSlug, projectId, stream)}/${encodeURIComponent(collectionId)}/items`;
    const resp = await this.fetchImpl(`${this.baseUrl}${url}`, {
      method: "POST",
      headers: this.uploadHeaders(),
      credentials: "same-origin",
      body: formData,
    });
    if (!resp.ok) {
      const body = await resp.text();
      throw httpError(resp, body);
    }
    return resp.json();
  }

  // ── Editor ───────────────────────────────────────────────────────────────

  async getFileBlocks(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
    opts?: BlockQueryOptions,
  ): Promise<BlockInfo[]> {
    const q = new URLSearchParams({ item: fileName });
    if (opts?.locale) q.set("locale", opts.locale);
    if (opts?.status) q.set("status", opts.status);
    if (opts?.q) q.set("q", opts.q);
    if (opts?.translatable !== undefined) q.set("translatable", String(opts.translatable));
    if (opts?.limit !== undefined) q.set("limit", String(opts.limit));
    if (opts?.offset !== undefined) q.set("offset", String(opts.offset));
    return this.fetchJSON<BlockInfo[]>(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}?${q.toString()}`,
    );
  }

  async getBlockCounts(
    workspaceSlug: string,
    projectId: string,
    item?: string,
    locale?: string,
    stream?: string,
    opts?: { q?: string; translatable?: boolean },
  ): Promise<BlockCounts> {
    const q = new URLSearchParams();
    if (item) q.set("item", item);
    if (locale) q.set("locale", locale);
    if (opts?.q) q.set("q", opts.q);
    if (opts?.translatable !== undefined) q.set("translatable", String(opts.translatable));
    const qs = q.toString();
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/counts${qs ? `?${qs}` : ""}`,
    );
  }

  async getBlock(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    stream?: string,
  ): Promise<BlockInfo> {
    return this.fetchJSON<BlockInfo>(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${encodeURIComponent(blockId)}`,
    );
  }

  async getItem(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    stream?: string,
  ): Promise<ItemInfo> {
    // The item name is a query parameter, not a path segment: names carry
    // slashes, and /items/:ref is the list route.
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/items/${this.ref(stream)}/one?item=${encodeURIComponent(itemName)}`,
    );
  }

  async applyChanges(
    workspaceSlug: string,
    projectId: string,
    set: ContentChangeSet,
    stream?: string,
    requestId?: string,
  ): Promise<ChangeResult> {
    // POST /:ws/projects/:id/streams/:stream/changes. A refused change set is
    // answered with the status its refusal maps to (409 stale, 403, 422, …) and
    // a change result as the body; that result is the answer, not an error.
    try {
      return await this.fetchJSON<ChangeResult>(
        `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/streams/${this.ref(stream)}/changes`,
        { method: "POST", body: JSON.stringify(set), headers: requestIdHeader(requestId) },
      );
    } catch (err) {
      if (err instanceof ApiError && isChangeResult(err.body)) return err.body;
      throw err;
    }
  }

  async proposeChanges(
    workspaceSlug: string,
    projectId: string,
    set: ContentChangeSet,
    stream?: string,
    requestId?: string,
  ): Promise<ProposedChanges> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/streams/${this.ref(stream)}/changes/propose`,
      { method: "POST", body: JSON.stringify(set), headers: requestIdHeader(requestId) },
    );
  }

  async redraft(
    workspaceSlug: string,
    projectId: string,
    text: { block: string; document: string; locale: string },
    stream?: string,
  ): Promise<{ job_id: string }> {
    const q = stream ? `?${new URLSearchParams({ stream }).toString()}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/redraft${q}`, {
      method: "POST",
      body: JSON.stringify(text),
    });
  }

  async pseudoTranslateFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    targetLocale: string,
    stream?: string,
  ): Promise<TranslationStats> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/actions/${this.ref(stream)}/pseudo-translate`,
      {
        method: "POST",
        body: JSON.stringify({ item: fileName, target_locale: targetLocale }),
      },
    );
  }

  async memoryTranslateFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    targetLocale: string,
    stream?: string,
  ): Promise<TranslationStats> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/actions/${this.ref(stream)}/tm-translate`,
      {
        method: "POST",
        body: JSON.stringify({ item: fileName, target_locale: targetLocale }),
      },
    );
  }

  async getWordCount(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<WordCountResult> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/word-count/${this.ref(stream)}?item=${encodeURIComponent(fileName)}`,
    );
  }

  /** The address of an item's file in a language. */
  private translatedFileEp(
    workspaceSlug: string,
    projectId: string,
    { item, locale, stream }: TranslatedFileRequest,
  ): string {
    return `${this.projectEp(workspaceSlug, projectId)}/items/${this.ref(stream)}/translated?item=${encodeURIComponent(item)}&locale=${encodeURIComponent(locale)}`;
  }

  async getFileTranslation(
    workspaceSlug: string,
    projectId: string,
    request: TranslatedFileRequest,
  ): Promise<FileTranslation> {
    return this.fetchJSON(this.translatedFileEp(workspaceSlug, projectId, request));
  }

  async translateFile(
    workspaceSlug: string,
    projectId: string,
    request: TranslatedFileRequest,
    original: File,
    partial?: boolean,
  ): Promise<TranslatedFile> {
    const body = new FormData();
    body.append("files", original);
    const resp = await this.send(
      this.translatedFileEp(workspaceSlug, projectId, request) + (partial ? "&partial=true" : ""),
      { method: "POST", body },
      () => this.uploadHeaders(),
    );
    return {
      content: await resp.blob(),
      translated: Number(resp.headers.get("X-Bowrain-Translated")),
      texts: Number(resp.headers.get("X-Bowrain-Texts")),
    };
  }

  async getTranslationDashboard(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
    opts?: TranslationDashboardItemOpts,
  ): Promise<TranslationDashboardStats> {
    const params = new URLSearchParams();
    if (opts?.itemCollection) params.set("collection", opts.itemCollection);
    if (opts?.itemUngrouped) params.set("ungrouped", "1");
    if (opts?.itemLimit !== undefined) params.set("limit", String(opts.itemLimit));
    if (opts?.itemOffset) params.set("offset", String(opts.itemOffset));
    if (opts?.itemSort) params.set("sort", opts.itemSort);
    if (opts?.itemDir) params.set("dir", opts.itemDir);
    const qs = params.size > 0 ? `?${params.toString()}` : "";
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/dashboard/${this.ref(stream)}${qs}`,
    );
  }

  async lookupMemoryForBlock(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<MemoryMatchInfo[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/tm-matches?item=${encodeURIComponent(itemName)}&target_locale=${targetLocale}`,
    );
  }

  async lookupTermsForBlock(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<BlockTermMatch[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/term-matches?item=${encodeURIComponent(itemName)}&target_locale=${targetLocale}`,
    );
  }

  async getReviewContext(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<ReviewContext> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/review-context?item=${encodeURIComponent(itemName)}&target_locale=${encodeURIComponent(targetLocale)}`,
    );
  }

  // ── Block History ────────────────────────────────────────────────────────

  async getBlockHistory(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    limit?: number,
    stream?: string,
  ): Promise<BlockHistoryEntry[]> {
    const params = new URLSearchParams({ locale });
    if (limit) params.set("limit", String(limit));
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/history?${params}`,
    );
  }

  // ── Rollback / restore (#778) ────────────────────────────────────────────

  async rollbackBlock(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    toSeq: number,
    locale: string,
    stream?: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/rollback`,
      { method: "POST", body: JSON.stringify({ locale, to_seq: toSeq }) },
    );
  }

  async revertBatch(
    workspaceSlug: string,
    projectId: string,
    correlationId: string,
    stream?: string,
  ): Promise<{ reverted: number }> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/revert`, {
      method: "POST",
      body: JSON.stringify({ correlation_id: correlationId, stream }),
    });
  }

  async restoreToPoint(
    workspaceSlug: string,
    projectId: string,
    opts: RestorePointOptions,
  ): Promise<{ restored: number }> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/restore-to-point`, {
      method: "POST",
      body: JSON.stringify(opts),
    });
  }

  async setBlockStatus(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    status: BlockWorkflowStatus,
    reason?: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref()}/${blockId}/access`,
      { method: "PUT", body: JSON.stringify({ access: status, reason }) },
    );
  }

  async getReviewQueue(workspaceSlug: string, query: ReviewQueueQuery = {}): Promise<QueuePage> {
    const q = new URLSearchParams();
    // The empty collection is the documents in none, so its presence counts.
    for (const [key, value] of Object.entries(query)) {
      if (value !== undefined && (value !== "" || key === "collection")) q.set(key, String(value));
    }
    return knownKinds(
      await this.fetchJSON<QueuePage>(`/api/v1/${workspaceSlug}/review/queue?${q.toString()}`),
    );
  }

  async getPendingTranslation(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    stream?: string,
  ): Promise<PendingReviewEntry | null> {
    const q = new URLSearchParams({ locales: locale, block: blockId });
    const page = await this.fetchJSON<{ entries: PendingReviewEntry[] | null }>(
      `${this.projectEp(workspaceSlug, projectId)}/pending-review/${this.ref(stream)}?${q.toString()}`,
    );
    const entry = page.entries?.find((e) => e.locale === locale);
    return entry ? { ...entry, collection_id: entry.collection_id ?? "" } : null;
  }

  async getContextCard(
    workspaceSlug: string,
    projectId: string,
    item: ContextItemRef,
  ): Promise<ContextCard> {
    const q = new URLSearchParams({ kind: item.kind, item: item.id });
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/context/deck/card?${q.toString()}`,
    );
  }

  async decideContextCard(
    workspaceSlug: string,
    projectId: string,
    decision: ContextDecision,
  ): Promise<ContextDecisionResult> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/deck/decide`, {
      method: "POST",
      body: JSON.stringify(decision),
    });
  }

  async getContextUses(
    workspaceSlug: string,
    projectId: string,
    forms: string[],
    stream?: string,
  ): Promise<ContextUses> {
    const q = stream ? `?${new URLSearchParams({ stream }).toString()}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/uses${q}`, {
      method: "POST",
      body: JSON.stringify({ forms }),
    });
  }

  async approvePassingReview(
    workspaceSlug: string,
    projectId: string,
    req: ApprovePassingRequest = {},
  ): Promise<ApprovePassingResult> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/approve-passing`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async getReviewPlan(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ServerReviewPlan> {
    const q = stream ? `?stream=${encodeURIComponent(stream)}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/plan${q}`);
  }

  async confirmReviewCoordinates(workspaceSlug: string, projectId: string): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/plan/coordinates`, {
      method: "POST",
    });
  }

  async setReviewInvolvement(
    workspaceSlug: string,
    projectId: string,
    involvement: ReviewInvolvement,
  ): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/plan/involvement`, {
      method: "PUT",
      body: JSON.stringify({ involvement }),
    });
  }

  async settleReviewPlan(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<{ approved: number; first_pass: boolean }> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/plan/settle`, {
      method: "POST",
      body: JSON.stringify({ stream }),
    });
  }

  async startReviewPlanScan(workspaceSlug: string, projectId: string): Promise<void> {
    await this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/plan/scan`, {
      method: "POST",
    });
  }

  async createSourceProposal(
    workspaceSlug: string,
    projectId: string,
    req: CreateSourceProposalRequest,
  ): Promise<SourceProposal> {
    // The source-proposal route carries no :ref segment, so the block's stream
    // rides as a query param (the server's streamParam reads ?stream=).
    const q = req.stream ? `?stream=${encodeURIComponent(req.stream)}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/source-proposals${q}`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async listSourceProposals(workspaceSlug: string, projectId: string): Promise<SourceProposal[]> {
    const res = await this.fetchJSON<{ proposals: SourceProposal[] }>(
      `${this.projectEp(workspaceSlug, projectId)}/source-proposals`,
    );
    return res.proposals ?? [];
  }

  async decideSourceProposal(
    workspaceSlug: string,
    projectId: string,
    proposalId: string,
    decision: SourceProposalDecision,
    reason?: string,
    sourceRevision?: string,
  ): Promise<DecideSourceProposalResult> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/source-proposals/${encodeURIComponent(proposalId)}/decide`,
      {
        method: "POST",
        body: JSON.stringify({ decision, reason, source_revision: sourceRevision }),
      },
    );
  }

  async decideConflict(
    workspaceSlug: string,
    projectId: string,
    conflictId: string,
    answer: ConflictAnswer,
  ): Promise<DecideConflictResult> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/conflicts/${encodeURIComponent(conflictId)}/decide`,
      { method: "POST", body: JSON.stringify(answer) },
    );
  }

  // ── The project screens ────────────────────────────────────────────────

  async getReaderFile(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    stream?: string,
    language?: string,
  ): Promise<ReaderFile> {
    const query = new URLSearchParams({ item: itemName, ...(language && { language }) });
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/reader/${this.ref(stream)}?${query}`,
    );
  }

  async getDecideView(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
    { counts = true, signal }: { counts?: boolean; signal?: AbortSignal } = {},
  ): Promise<RulesDecideView> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/decide${counts ? "" : "?counts=false"}`,
      { signal },
    );
  }

  async getDecideConsequence(
    workspaceSlug: string,
    projectId: string,
    asked: KeepAsked,
    stream?: string,
  ): Promise<RuleConsequence> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/decide/consequence`,
      { method: "POST", body: JSON.stringify(asked) },
    );
  }

  async readPassage(
    workspaceSlug: string,
    projectId: string,
    request: PassageRequest,
    stream?: string,
  ): Promise<Passage> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/streams/${this.ref(stream)}/passages/read`,
      { method: "POST", body: JSON.stringify(request) },
    );
  }

  async readTexts(
    workspaceSlug: string,
    projectId: string,
    request: ReadRequest,
    stream?: string,
  ): Promise<ReadPage> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/streams/${this.ref(stream)}/changes/read`,
      { method: "POST", body: JSON.stringify(request) },
    );
  }

  async readDocuments(
    workspaceSlug: string,
    projectId: string,
    request: DocumentsRequest,
    stream?: string,
  ): Promise<DocumentsPage> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/streams/${this.ref(stream)}/documents/read`,
      { method: "POST", body: JSON.stringify(request) },
    );
  }

  async getReviewLanguages(workspaceSlug: string, projectId: string): Promise<ReviewLanguagesInfo> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/languages`);
  }

  async setReviewLanguages(
    workspaceSlug: string,
    projectId: string,
    followed: string[],
  ): Promise<ReviewLanguagesInfo> {
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/review/languages`, {
      method: "PUT",
      body: JSON.stringify({ followed }),
    });
  }

  async decideRule(
    workspaceSlug: string,
    projectId: string,
    req: DecideRuleRequest,
    stream?: string,
  ): Promise<RuleDecideResult> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/decide`,
      { method: "POST", body: JSON.stringify(req) },
    );
  }

  async assignSuggestion(
    workspaceSlug: string,
    projectId: string,
    id: string,
    userId: string | null,
    stream?: string,
  ): Promise<SuggestionAssignment> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/assign`,
      { method: "POST", body: JSON.stringify({ id, user_id: userId }) },
    );
  }

  async getKeptRules(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<KeptRule[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/kept`,
    );
  }

  async getRuleAssignees(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ScreenMember[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/rules/${this.ref(stream)}/assignees`,
    );
  }

  async runProjectChecks(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ProjectCheckStarted> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/map/${this.ref(stream)}/check`,
      { method: "POST" },
    );
  }

  async getJob(workspaceSlug: string, jobId: string): Promise<JobState> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/jobs/${encodeURIComponent(jobId)}`);
  }

  async promoteEntityToConcept(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    entityKey: string,
    stream?: string,
  ): Promise<{ ok: boolean; concept: ConceptInfo }> {
    // The popover passes the overlay key ("entity:N"); the route takes the index.
    const idx = entityKey.replace(/^entity:/, "");
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${encodeURIComponent(blockId)}/entities/${encodeURIComponent(idx)}/promote-to-concept?item=${encodeURIComponent(itemName)}`,
      { method: "POST" },
    );
  }

  async recordVoiceCorrection(
    workspaceSlug: string,
    projectId: string,
    req: VoiceCorrectionRequest,
    stream?: string,
  ): Promise<VoiceCorrectionResult> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/voice/${this.ref(stream)}/corrections`,
      { method: "POST", body: JSON.stringify(req) },
    );
  }

  // ── Governance (#778) ─────────────────────────────────────────────────────

  async listGroups(workspaceSlug: string): Promise<Group[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/groups`);
  }
  async createGroup(workspaceSlug: string, name: string, description?: string): Promise<Group> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/groups`, {
      method: "POST",
      body: JSON.stringify({ name, description }),
    });
  }
  async deleteGroup(workspaceSlug: string, groupId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}`, {
      method: "DELETE",
    });
  }
  async listGroupMembers(workspaceSlug: string, groupId: string): Promise<string[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/members`);
  }
  async addGroupMember(workspaceSlug: string, groupId: string, userId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/members`, {
      method: "POST",
      body: JSON.stringify({ user_id: userId }),
    });
  }
  async removeGroupMember(workspaceSlug: string, groupId: string, userId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/members/${userId}`, {
      method: "DELETE",
    });
  }
  async listGroupBindings(workspaceSlug: string, groupId: string): Promise<GroupRoleBinding[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/bindings`);
  }
  async addGroupBinding(
    workspaceSlug: string,
    groupId: string,
    projectId: string,
    roleId: string,
    languages?: string[],
  ): Promise<GroupRoleBinding> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/bindings`, {
      method: "POST",
      body: JSON.stringify({
        project_id: projectId,
        role_id: roleId,
        languages,
      }),
    });
  }
  async removeGroupBinding(
    workspaceSlug: string,
    groupId: string,
    bindingId: string,
  ): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/groups/${groupId}/bindings/${bindingId}`, {
      method: "DELETE",
    });
  }
  async listDenyRules(workspaceSlug: string): Promise<DenyRule[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/deny-rules`);
  }
  async createDenyRule(workspaceSlug: string, rule: DenyRuleInput): Promise<DenyRule> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/deny-rules`, {
      method: "POST",
      body: JSON.stringify(rule),
    });
  }
  async deleteDenyRule(workspaceSlug: string, ruleId: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/deny-rules/${ruleId}`, {
      method: "DELETE",
    });
  }
  async getSoDMode(workspaceSlug: string): Promise<{ mode: SoDMode }> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/sod`);
  }
  async setSoDMode(workspaceSlug: string, mode: SoDMode): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/sod`, {
      method: "PUT",
      body: JSON.stringify({ mode }),
    });
  }
  async listRoleOverrides(workspaceSlug: string): Promise<Record<string, string[]>> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/role-overrides`);
  }
  async setRoleOverride(workspaceSlug: string, role: string, permissions: string[]): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/role-overrides/${role}`, {
      method: "PUT",
      body: JSON.stringify({ permissions }),
    });
  }
  async demoteVoiceRule(workspaceSlug: string, profileId: string, term: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/voice-profiles/${profileId}/demote-rule`, {
      method: "POST",
      body: JSON.stringify({ term }),
    });
  }

  // ── Block Notes ──────────────────────────────────────────────────────────

  async listBlockNotes(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    stream?: string,
  ): Promise<BlockNote[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/notes`,
    );
  }

  // ── Checks ─────────────────────────────────────────────────────────────

  async runCheck(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    stream?: string,
  ): Promise<CheckIssue[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/actions/${this.ref(stream)}/qa-check-block`,
      {
        method: "POST",
        body: JSON.stringify({ block_id: blockId, locale }),
      },
    );
  }

  async runFileCheck(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    locale: string,
    stream?: string,
  ): Promise<FileCheckResult[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/actions/${this.ref(stream)}/qa-check`,
      {
        method: "POST",
        body: JSON.stringify({ item: fileName, locale }),
      },
    );
  }

  // ── Preview ────────────────────────────────────────────────────────────

  async renderDocumentPreview(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<string> {
    return this.fetchText(
      `${this.projectEp(workspaceSlug, projectId)}/preview/${this.ref(stream)}?item=${encodeURIComponent(fileName)}`,
    );
  }

  async renderBlockHTML(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<string> {
    return this.fetchText(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref(stream)}/${blockId}/html?locale=${targetLocale}`,
    );
  }

  // ── Content Memory ───────────────────────────────────────────────────

  private memoryEp(ws: string) {
    return `/api/v1/${ws}/translation-memory`;
  }

  async getMemoryEntries(
    workspaceSlug: string,
    query: string,
    defaultSourceLanguage: string,
    targetLocale: string,
    offset: number,
    limit: number,
  ): Promise<MemorySearchResult> {
    const params = new URLSearchParams({
      q: query,
      default_source_language: defaultSourceLanguage,
      target_locale: targetLocale,
      offset: String(offset),
      limit: String(limit),
    });
    return this.fetchJSON(`${this.memoryEp(workspaceSlug)}?${params}`);
  }

  async getMemoryCount(workspaceSlug: string): Promise<number> {
    const resp: { count: number } = await this.fetchJSON(`${this.memoryEp(workspaceSlug)}/count`);
    return resp.count;
  }

  async addMemoryEntry(
    workspaceSlug: string,
    source: string,
    target: string,
    defaultSourceLanguage: string,
    targetLocale: string,
  ): Promise<MemoryEntryInfo> {
    return this.fetchJSON(this.memoryEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify({
        source,
        target,
        default_source_language: defaultSourceLanguage,
        target_locale: targetLocale,
      }),
    });
  }

  async updateMemoryEntry(workspaceSlug: string, req: MemoryUpdateRequest): Promise<void> {
    await this.fetchJSON(`${this.memoryEp(workspaceSlug)}/${req.entry_id}`, {
      method: "PUT",
      body: JSON.stringify(req),
    });
  }

  async deleteMemoryEntry(
    workspaceSlug: string,
    entryId: string,
    baseRevision: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.memoryEp(workspaceSlug)}/${encodeURIComponent(entryId)}?base_revision=${encodeURIComponent(baseRevision)}`,
      { method: "DELETE" },
    );
  }

  async bulkDeleteMemoryEntries(
    workspaceSlug: string,
    entryIds: string[],
    revisions: Record<string, string>,
  ): Promise<BulkDeleteResult> {
    return this.fetchJSON(`${this.memoryEp(workspaceSlug)}/bulk-delete`, {
      method: "POST",
      body: JSON.stringify({ ids: entryIds, revisions }),
    });
  }

  // ── Terminology ──────────────────────────────────────────────────────────

  private termsEp(ws: string) {
    return `/api/v1/${ws}/concepts`;
  }

  async getTerms(
    workspaceSlug: string,
    query: string,
    defaultSourceLanguage: string,
    targetLocale: string,
    offset: number,
    limit: number,
  ): Promise<TermSearchResult> {
    const params = new URLSearchParams({
      q: query,
      default_source_language: defaultSourceLanguage,
      target_locale: targetLocale,
      offset: String(offset),
      limit: String(limit),
    });
    return this.fetchJSON(`${this.termsEp(workspaceSlug)}?${params}`);
  }

  async getTermCount(workspaceSlug: string): Promise<number> {
    const resp: { count: number } = await this.fetchJSON(`${this.termsEp(workspaceSlug)}/count`);
    return resp.count;
  }

  async addConcept(workspaceSlug: string, req: AddConceptRequest): Promise<ConceptInfo> {
    return this.fetchJSON(this.termsEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async updateConcept(
    workspaceSlug: string,
    conceptId: string,
    save: FieldSave,
  ): Promise<ConceptInfo | null> {
    const answer = await this.fetchJSON<ConceptInfo | { status: "suggested" }>(
      `${this.termsEp(workspaceSlug)}/${conceptId}`,
      { method: "PATCH", body: JSON.stringify(save) },
    );
    return "id" in answer ? answer : null;
  }

  async widenConcept(workspaceSlug: string, conceptId: string): Promise<void> {
    await this.fetchJSON(`${this.termsEp(workspaceSlug)}/${conceptId}/widen`, {
      method: "POST",
    });
  }

  async deleteConcept(workspaceSlug: string, conceptId: string): Promise<void> {
    await this.fetchJSON(`${this.termsEp(workspaceSlug)}/${conceptId}`, {
      method: "DELETE",
    });
  }

  async bulkDeleteConcepts(workspaceSlug: string, conceptIds: string[]): Promise<never> {
    // The batch is validated and then refused with the same 409 and change-set
    // hint the per-concept route returns.
    return this.fetchJSON(`${this.termsEp(workspaceSlug)}/bulk-delete`, {
      method: "POST",
      body: JSON.stringify({ ids: conceptIds }),
    });
  }

  async importTermsCSV(
    workspaceSlug: string,
    csvContent: string,
    defaultSourceLanguage: string,
    targetLocale: string,
    domain: string,
    hasHeader: boolean,
  ): Promise<number> {
    const resp: { imported: number } = await this.fetchJSON(
      `${this.termsEp(workspaceSlug)}/import/csv`,
      {
        method: "POST",
        body: JSON.stringify({
          csv_content: csvContent,
          default_source_language: defaultSourceLanguage,
          target_locale: targetLocale,
          domain,
          has_header: hasHeader,
        }),
      },
    );
    return resp.imported;
  }

  async importTermsJSON(workspaceSlug: string, jsonContent: string): Promise<number> {
    const resp: { imported: number } = await this.fetchJSON(
      `${this.termsEp(workspaceSlug)}/import/json`,
      {
        method: "POST",
        body: JSON.stringify({ json_content: jsonContent }),
      },
    );
    return resp.imported;
  }

  async exportTermsJSON(workspaceSlug: string, name: string): Promise<string> {
    return this.fetchJSON(
      `${this.termsEp(workspaceSlug)}/export/json?name=${encodeURIComponent(name)}`,
    );
  }

  // ── Providers ────────────────────────────────────────────────────────────

  async listProviderConfigs(workspaceSlug: string): Promise<ProviderConfig[]> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/providers`);
  }

  async saveProviderConfig(
    workspaceSlug: string,
    cfg: ProviderConfigWithKey,
  ): Promise<ProviderConfig> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/providers`, {
      method: "POST",
      body: JSON.stringify(cfg),
    });
  }

  async deleteProviderConfig(workspaceSlug: string, id: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/providers/${id}`, {
      method: "DELETE",
    });
  }

  async testProviderConfig(workspaceSlug: string, cfg: ProviderConfigWithKey): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/providers/test`, {
      method: "POST",
      body: JSON.stringify(cfg),
    });
  }

  // ── Automations ────────────────────────────────────────────────────────

  private automationsEp(ws: string, projectId: string) {
    return `${this.projectEp(ws, projectId)}/automations`;
  }

  async listAutomationRules(workspaceSlug: string, projectId: string): Promise<AutomationRule[]> {
    return this.fetchJSON(this.automationsEp(workspaceSlug, projectId));
  }

  async createAutomationRule(
    workspaceSlug: string,
    projectId: string,
    data: SaveAutomationRuleRequest,
  ): Promise<AutomationRule> {
    return this.fetchJSON(this.automationsEp(workspaceSlug, projectId), {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateAutomationRule(
    workspaceSlug: string,
    projectId: string,
    ruleId: string,
    data: SaveAutomationRuleRequest,
  ): Promise<AutomationRule> {
    return this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/${encodeURIComponent(ruleId)}`,
      {
        method: "PUT",
        body: JSON.stringify(data),
      },
    );
  }

  async deleteAutomationRule(
    workspaceSlug: string,
    projectId: string,
    ruleId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/${encodeURIComponent(ruleId)}`,
      {
        method: "DELETE",
      },
    );
  }

  async toggleAutomationRule(
    workspaceSlug: string,
    projectId: string,
    ruleId: string,
    enabled: boolean,
  ): Promise<AutomationRule> {
    return this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/${encodeURIComponent(ruleId)}/toggle`,
      {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled }),
      },
    );
  }

  async listAutomationEvents(workspaceSlug: string, projectId: string): Promise<AutomationEvent[]> {
    return this.fetchJSON(`${this.automationsEp(workspaceSlug, projectId)}/events`);
  }

  async listAutomationHistory(
    workspaceSlug: string,
    projectId: string,
    opts?: { limit?: number; cursor?: string },
  ): Promise<AutomationHistoryPage> {
    const q = new URLSearchParams();
    if (opts?.limit !== undefined) q.set("limit", String(opts.limit));
    if (opts?.cursor) q.set("cursor", opts.cursor);
    const qs = q.toString();
    return this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/history${qs ? `?${qs}` : ""}`,
    );
  }

  // ── Automation Runs (Bowrain AD-013) ──────────────────────────────────────────

  async listAutomationRuns(
    workspaceSlug: string,
    projectId: string,
    status?: string,
    limit?: number,
  ): Promise<AutomationRun[]> {
    let qs = `limit=${limit ?? 20}`;
    if (status) qs += `&status=${status}`;
    const resp: { runs: AutomationRun[] } = await this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/runs?${qs}`,
    );
    return resp.runs;
  }

  async getAutomationRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<{ run: AutomationRun; steps: AutomationStep[] }> {
    return this.fetchJSON(`${this.automationsEp(workspaceSlug, projectId)}/runs/${runId}`);
  }

  async listStepLogs(
    workspaceSlug: string,
    projectId: string,
    runId: string,
    stepId: string,
    limit?: number,
  ): Promise<AutomationLogEntry[]> {
    const resp: { logs: AutomationLogEntry[] } = await this.fetchJSON(
      `${this.automationsEp(workspaceSlug, projectId)}/runs/${runId}/steps/${stepId}/logs?limit=${limit ?? 100}`,
    );
    return resp.logs;
  }

  async cancelAutomationRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<void> {
    await this.fetchJSON(`${this.automationsEp(workspaceSlug, projectId)}/runs/${runId}/cancel`, {
      method: "POST",
    });
  }

  // ── Flow definitions (Bowrain AD-013) ──────────────────────────────────

  private flowsEp(ws: string, projectId: string) {
    return `${this.projectEp(ws, projectId)}/flows`;
  }

  async listFlowDefinitions(
    workspaceSlug: string,
    projectId: string,
  ): Promise<FlowDefinitionInfo[]> {
    return flowDefinitionsFromWire(await this.fetchJSON(this.flowsEp(workspaceSlug, projectId)));
  }

  async getFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    flowId: string,
  ): Promise<FlowDefinitionInfo> {
    return flowDefinitionFromWire(
      await this.fetchJSON(
        `${this.flowsEp(workspaceSlug, projectId)}/${encodeURIComponent(flowId)}`,
      ),
    );
  }

  async createFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    def: FlowDefinitionInfo,
  ): Promise<FlowDefinitionInfo> {
    return flowDefinitionFromWire(
      await this.fetchJSON(this.flowsEp(workspaceSlug, projectId), {
        method: "POST",
        body: JSON.stringify(def),
      }),
    );
  }

  async updateFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    flowId: string,
    def: FlowDefinitionInfo,
  ): Promise<FlowDefinitionInfo> {
    try {
      return flowDefinitionFromWire(
        await this.fetchJSON(
          `${this.flowsEp(workspaceSlug, projectId)}/${encodeURIComponent(flowId)}`,
          {
            method: "PUT",
            // The revision the edit was based on, so a stale save is refused.
            body: JSON.stringify({ ...def, base_revision: def.revision }),
          },
        ),
      );
    } catch (e) {
      throw asFlowChanged(e) ?? e;
    }
  }

  async deleteFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    flowId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.flowsEp(workspaceSlug, projectId)}/${encodeURIComponent(flowId)}`,
      {
        method: "DELETE",
      },
    );
  }

  // ── Notifications ──────────────────────────────────────────────────────

  async listNotifications(
    workspaceSlug: string,
    limit?: number,
    unreadOnly?: boolean,
  ): Promise<{ notifications: NotificationInfo[]; unread_count: number }> {
    const params = new URLSearchParams();
    if (limit) params.set("limit", String(limit));
    if (unreadOnly) params.set("unread", "true");
    return this.fetchJSON(`/api/v1/${workspaceSlug}/notifications?${params}`);
  }

  async markNotificationRead(workspaceSlug: string, id: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/notifications/${id}/read`, {
      method: "POST",
    });
  }

  async markAllNotificationsRead(workspaceSlug: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/notifications/read-all`, {
      method: "POST",
    });
  }

  async deleteNotification(workspaceSlug: string, id: string): Promise<void> {
    await this.fetchJSON(`/api/v1/${workspaceSlug}/notifications/${id}`, {
      method: "DELETE",
    });
  }

  // ── Digest Settings ──────────────────────────────────────────────────────

  async getDigestSettings(workspaceSlug: string): Promise<DigestSettingsDTO> {
    return this.fetchJSON<DigestSettingsDTO>(`/api/v1/${workspaceSlug}/digest-settings`);
  }

  async updateDigestSettings(
    workspaceSlug: string,
    settings: DigestSettingsDTO,
  ): Promise<DigestSettingsDTO> {
    return this.fetchJSON<DigestSettingsDTO>(`/api/v1/${workspaceSlug}/digest-settings`, {
      method: "PUT",
      body: JSON.stringify(settings),
    });
  }

  // ── Entity Annotations ──────────────────────────────────────────────────

  async promoteEntity(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    entityKey: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/blocks/${this.ref()}/${blockId}/entities/${encodeURIComponent(entityKey)}/promote`,
      { method: "POST", body: JSON.stringify({ item_name: itemName }) },
    );
  }

  // ── Voice ──────────────────────────────────────────────────────────

  private voiceEp(ws: string) {
    return `/api/v1/${ws}/voice-profiles`;
  }

  async listVoiceProfiles(workspaceSlug: string): Promise<VoiceProfile[]> {
    return this.fetchJSON(this.voiceEp(workspaceSlug));
  }

  async listContextProfiles(workspaceSlug: string): Promise<ContextProfilesResponse> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/profiles`);
  }

  async listChannelProposals(
    workspaceSlug: string,
    status?: ChannelProposalStatus,
  ): Promise<ChannelAliasProposalsResponse> {
    const query = status ? `?status=${encodeURIComponent(status)}` : "";
    return this.fetchJSON(`/api/v1/${workspaceSlug}/context/channel-proposals${query}`);
  }

  async judgeChannelProposal(
    workspaceSlug: string,
    judgement: ChannelAliasJudgement,
  ): Promise<ChannelAliasProposal> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/context/channel-proposals/judge`, {
      method: "POST",
      body: JSON.stringify(judgement),
    });
  }

  async getVoiceProfile(workspaceSlug: string, profileId: string): Promise<VoiceProfile> {
    return this.fetchJSON(`${this.voiceEp(workspaceSlug)}/${encodeURIComponent(profileId)}`);
  }

  async createVoiceProfile(
    workspaceSlug: string,
    data: CreateVoiceProfileRequest,
  ): Promise<VoiceProfile | null> {
    return this.voiceSaved(this.voiceEp(workspaceSlug), "POST", data);
  }

  /** The voice profile as a write left it, or null for a write that stands as a suggestion. */
  private async voiceSaved(
    url: string,
    method: "POST" | "PATCH",
    body: unknown,
  ): Promise<VoiceProfile | null> {
    const answer = await this.fetchJSON<VoiceProfile | { suggestion: string }>(url, {
      method,
      body: JSON.stringify(body),
    });
    return "id" in answer ? answer : null;
  }

  async updateVoiceProfile(
    workspaceSlug: string,
    profileId: string,
    save: FieldSave,
  ): Promise<VoiceProfile | null> {
    return this.voiceSaved(
      `${this.voiceEp(workspaceSlug)}/${encodeURIComponent(profileId)}`,
      "PATCH",
      save,
    );
  }

  async deleteVoiceProfile(
    workspaceSlug: string,
    profileId: string,
    baseRevision: string,
  ): Promise<boolean> {
    const suggested = await this.fetchJSON<{ suggestion: string } | undefined>(
      `${this.voiceEp(workspaceSlug)}/${encodeURIComponent(profileId)}?base_revision=${encodeURIComponent(baseRevision)}`,
      { method: "DELETE" },
    );
    return !suggested;
  }

  async getVoiceSummary(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<VoiceSummary> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/voice/${this.ref(stream)}/summary`,
    );
  }

  async getVoiceTrends(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ScoreTrend[]> {
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/voice/${this.ref(stream)}/trends`,
    );
  }

  async getVoiceRollup(workspaceSlug: string, opts?: VoiceRollupOptions): Promise<VoiceRollup> {
    const q = new URLSearchParams();
    if (opts?.limit) q.set("limit", String(opts.limit));
    if (opts?.offset) q.set("offset", String(opts.offset));
    if (opts?.recentDays) q.set("recent_days", String(opts.recentDays));
    if (opts?.minScore) q.set("min_score", String(opts.minScore));
    if (opts?.dropPoints) q.set("drop_points", String(opts.dropPoints));
    const qs = q.toString();
    return this.fetchJSON(`/api/v1/${workspaceSlug}/voice/rollup${qs ? `?${qs}` : ""}`);
  }

  // ── Correction-learning loop (AD-019) ──────────────────────────────────────

  async promoteVoiceRule(
    workspaceSlug: string,
    profileId: string,
    rule: { term: string; replacement?: string; correction_count?: number },
  ): Promise<{ promoted: boolean }> {
    return this.fetchJSON(
      `${this.voiceEp(workspaceSlug)}/${encodeURIComponent(profileId)}/promote-rule`,
      { method: "POST", body: JSON.stringify(rule) },
    );
  }

  async rejectVoiceRule(
    workspaceSlug: string,
    profileId: string,
    rule: { term: string; replacement?: string },
  ): Promise<void> {
    await this.fetchJSON(
      `${this.voiceEp(workspaceSlug)}/${encodeURIComponent(profileId)}/reject-rule`,
      { method: "POST", body: JSON.stringify(rule) },
    );
  }

  async getVoiceDrift(
    workspaceSlug: string,
    projectId: string,
    opts?: { stream?: string; recentDays?: number; minScore?: number; dropPoints?: number },
  ): Promise<DriftResult> {
    const q = new URLSearchParams();
    if (opts?.recentDays) q.set("recent_days", String(opts.recentDays));
    if (opts?.minScore) q.set("min_score", String(opts.minScore));
    if (opts?.dropPoints) q.set("drop_points", String(opts.dropPoints));
    const qs = q.toString();
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/voice/${this.ref(opts?.stream)}/drift${qs ? `?${qs}` : ""}`,
    );
  }

  async createProfileFromStarter(
    workspaceSlug: string,
    pack: string,
    name?: string,
  ): Promise<VoiceProfile | null> {
    return this.voiceSaved(`${this.voiceEp(workspaceSlug)}/from-starter`, "POST", {
      pack,
      ...(name ? { name } : {}),
    });
  }

  // ── Context scan (AI brand onboarding, epic 016) ─────────────────────────────

  private contextScanEp(ws: string) {
    return `/api/v1/${ws}/context-scans`;
  }

  async uploadContextScanSources(
    workspaceSlug: string,
    files: File[],
  ): Promise<ContextScanUploadResult> {
    const formData = new FormData();
    for (const file of files) {
      formData.append("files", file);
    }
    const resp = await this.fetchImpl(
      `${this.baseUrl}${this.contextScanEp(workspaceSlug)}/uploads`,
      {
        method: "POST",
        headers: this.uploadHeaders(),
        credentials: "same-origin",
        body: formData,
      },
    );
    if (!resp.ok) {
      const body = await resp.text();
      throw httpError(resp, body);
    }
    return resp.json();
  }

  async startContextScan(
    workspaceSlug: string,
    req: ContextScanRequest,
  ): Promise<{ job_id: string }> {
    return this.fetchJSON(this.contextScanEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async getContextScan(workspaceSlug: string, jobId: string): Promise<ContextScanJob> {
    return this.fetchJSON(`${this.contextScanEp(workspaceSlug)}/${encodeURIComponent(jobId)}`);
  }

  async approveContextScan(
    workspaceSlug: string,
    scanId: string,
    req: ContextScanApproveRequest,
  ): Promise<ContextScanApproveResult> {
    return this.fetchJSON(
      `${this.contextScanEp(workspaceSlug)}/${encodeURIComponent(scanId)}/approve`,
      { method: "POST", body: JSON.stringify(req) },
    );
  }

  async checkVoiceDraft(
    workspaceSlug: string,
    profile: VoiceProfile,
    text: string,
  ): Promise<ContextScanCheckResult> {
    return this.fetchJSON(`${this.contextScanEp(workspaceSlug)}/check-draft`, {
      method: "POST",
      body: JSON.stringify({ profile, text }),
    });
  }

  async approveAxis(
    workspaceSlug: string,
    projectId: string,
    req: ApproveAxisRequest,
  ): Promise<PendingRecipeChange> {
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/projects/${encodeURIComponent(projectId)}/axes`,
      { method: "POST", body: JSON.stringify(req) },
    );
  }

  // ── Activities (Bowrain AD-014) ─────────────────────────────────────────────────

  listFeed(workspaceSlug: string, query?: FeedQuery): Promise<FeedPage> {
    return this.readFeed(BOWRAIN_ROUTES.workspaceFeed(workspaceSlug), query);
  }

  async getFeedLedTo(
    workspaceSlug: string,
    entryId: string,
    query: { show: FeedLedShow; project?: string; limit?: number; offset?: number },
  ): Promise<FeedLedToPage> {
    const params = new URLSearchParams({ show: query.show });
    if (query.project) params.set("project_id", query.project);
    if (query.limit) params.set("limit", String(query.limit));
    if (query.offset) params.set("offset", String(query.offset));
    return this.fetchJSON(
      `/api/v1${BOWRAIN_ROUTES.workspaceFeed(workspaceSlug)}/${encodeURIComponent(entryId)}/led-to?${params}`,
    );
  }

  private async readFeed(route: string, query?: FeedQuery): Promise<FeedPage> {
    const page = await this.fetchJSON<FeedPage>(`/api/v1${route}${feedQueryString(query)}`);
    return {
      entries: (page.entries ?? []).map(normalizeFeedEntry),
      next_cursor: page.next_cursor || undefined,
    };
  }

  async listStoppedDrafting(
    workspaceSlug: string,
    scope: { project?: string; stream?: string } = {},
  ): Promise<StoppedDrafting[]> {
    const params = new URLSearchParams();
    if (scope.project) params.set("project_id", scope.project);
    if (scope.project && scope.stream) params.set("stream", scope.stream);
    const query = params.size > 0 ? `?${params}` : "";
    const { stopped } = await this.fetchJSON<{ stopped: StoppedDrafting[] }>(
      `/api/v1/${workspaceSlug}/drafting${query}`,
    );
    return stopped;
  }

  // ── Convergence runs (server-side `kapi up`) ──────────────────────────

  private convergenceRunsEp(ws: string, projectId: string) {
    return `${this.projectEp(ws, projectId)}/convergence/runs`;
  }

  /**
   * A stream's state and its recent views, or null from a server that
   * predates stream state (404), whose caller reads the run list instead.
   */
  async getConvergenceStream(
    workspaceSlug: string,
    projectId: string,
    stream: string,
  ): Promise<ConvergenceStream | null> {
    try {
      return await this.fetchJSON<ConvergenceStream>(
        `${this.projectEp(workspaceSlug, projectId)}/convergence/streams/${encodeURIComponent(stream || "main")}`,
      );
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    }
  }

  async getConvergenceRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<ConvergenceRun> {
    return this.fetchJSON(
      `${this.convergenceRunsEp(workspaceSlug, projectId)}/${encodeURIComponent(runId)}`,
    );
  }

  async startConvergenceRun(
    workspaceSlug: string,
    projectId: string,
    opts?: {
      trigger?: string;
      locales?: string[];
      stream?: string;
      confirmed?: boolean;
    },
  ): Promise<ConvergenceRun> {
    return this.fetchJSON(this.convergenceRunsEp(workspaceSlug, projectId), {
      method: "POST",
      body: JSON.stringify({
        trigger: opts?.trigger ?? "manual",
        locales: opts?.locales,
        stream: opts?.stream,
        confirmed: opts?.confirmed,
      }),
    });
  }

  async cancelConvergenceRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.convergenceRunsEp(workspaceSlug, projectId)}/${encodeURIComponent(runId)}/cancel`,
      { method: "POST" },
    );
  }

  async tryNeedsPersonAgain(
    workspaceSlug: string,
    projectId: string,
    stream: string,
    opts?: { locale?: string; items?: string[] },
  ): Promise<TryAgainResult> {
    return this.fetchJSON<TryAgainResult>(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/streams/${encodeURIComponent(stream || "main")}/needs-person/try-again`,
      {
        method: "POST",
        body: JSON.stringify({ locale: opts?.locale ?? "", items: opts?.items ?? [] }),
      },
    );
  }

  async recheckStream(
    workspaceSlug: string,
    projectId: string,
    stream: string,
    opts?: { locale?: string },
  ): Promise<RecheckResult> {
    return this.fetchJSON<RecheckResult>(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/streams/${encodeURIComponent(stream || "main")}/recheck`,
      { method: "POST", body: JSON.stringify({ locale: opts?.locale ?? "" }) },
    );
  }

  async getOlderPrompt(workspaceSlug: string, projectId: string): Promise<OlderPrompt> {
    return this.fetchJSON<OlderPrompt>(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/older-prompt`,
    );
  }

  async keepOlderPrompt(workspaceSlug: string, projectId: string): Promise<OlderPromptDecision> {
    return this.fetchJSON<OlderPromptDecision>(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/older-prompt/keep`,
      { method: "POST" },
    );
  }

  async retranslateOlderPrompt(
    workspaceSlug: string,
    projectId: string,
    stream: string,
  ): Promise<OlderPromptDecision> {
    return this.fetchJSON<OlderPromptDecision>(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/streams/${encodeURIComponent(stream || "main")}/older-prompt/retranslate`,
      { method: "POST" },
    );
  }

  async estimateConvergence(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ConvergenceEstimate> {
    const query = stream ? `&stream=${encodeURIComponent(stream)}` : "";
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/estimate?wait=false${query}`,
    );
  }

  async countConvergenceEstimate(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ConvergenceEstimate> {
    const query = stream ? `?stream=${encodeURIComponent(stream)}` : "";
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/convergence/estimate${query}`,
      { method: "POST" },
    );
  }

  // ── Notification Preferences (Bowrain AD-014) ─────────────────────────────────

  async getNotificationPreferences(
    workspaceSlug: string,
  ): Promise<{ preferences: NotificationPreference[] }> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/notification-preferences`);
  }

  async updateNotificationPreferences(
    workspaceSlug: string,
    preferences: NotificationPreferenceChange[],
  ): Promise<{ preferences: NotificationPreference[] }> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/notification-preferences`, {
      method: "PUT",
      body: JSON.stringify({ preferences }),
    });
  }

  // ── Audit Log ───────────────────────────────────────────────────────────

  async listWorkspaceAuditLog(workspaceSlug: string, query?: AuditQuery): Promise<AuditEntry[]> {
    const params = new URLSearchParams();
    if (query?.project) params.set("project", query.project);
    if (query?.type) params.set("type", query.type);
    if (query?.actor) params.set("actor", query.actor);
    if (query?.resource_type) params.set("resource_type", query.resource_type);
    if (query?.effect) params.set("effect", query.effect);
    if (query?.search) params.set("search", query.search);
    if (query?.limit) params.set("limit", String(query.limit));
    if (query?.offset) params.set("offset", String(query.offset));
    const qs = params.toString();
    return this.fetchJSON(`/api/v1/${workspaceSlug}/audit-log${qs ? `?${qs}` : ""}`);
  }

  async verifyWorkspaceAuditChain(workspaceSlug: string): Promise<AuditChainVerification> {
    return this.fetchJSON(`/api/v1/${workspaceSlug}/audit-log/verify`);
  }

  // ── Billing (Bowrain AD-018) ────────────────────────────────────────────────────

  private billingEp(ws: string) {
    return `/api/v1/${ws}/billing`;
  }

  // The server speaks Go/snake_case; the UI types are camelCase. The mapping
  // lives here, in the adapter, and nowhere else. (It was missing entirely: the
  // page read overview.credits and overview.stripeCustomerId from a payload that
  // never carried those keys, so the credit card and the Manage-Subscription
  // button silently never rendered.)
  async billingGetOverview(workspaceSlug: string): Promise<BillingOverview> {
    const raw = await this.fetchJSON<{
      plan: BillingPlan;
      status: BillingSubscriptionDTO["status"];
      credits_total: number;
      credits_used: number;
      credits_remaining: number;
      spendable_credits?: number;
      trial_credits?: number;
      credits_from: string;
      next_credits_at?: string;
      credits_until?: string;
      subscription?: BillingSubscriptionDTO;
      payment_open?: boolean;
      read_only?: WorkspaceReadOnly | null;
    }>(this.billingEp(workspaceSlug));

    return {
      subscription: {
        plan: raw.subscription?.plan ?? raw.plan,
        status: raw.subscription?.status ?? raw.status,
        // A workspace always has at least one seat. The synthesized free-plan
        // subscription the server returns for a workspace with no row carries
        // seat_count 0, which `??` would happily pass through as "0 seats".
        seatCount: Math.max(raw.subscription?.seat_count ?? 1, 1),
        currentPeriodStart: raw.subscription?.current_period_start,
        currentPeriodEnd: raw.subscription?.current_period_end,
        cancelAt: raw.subscription?.cancel_at,
        trialEndsAt: raw.subscription?.trial_ends_at,
      },
      credits: {
        creditsTotal: raw.credits_total,
        creditsUsed: raw.credits_used,
        creditsRemaining: raw.credits_remaining,
        from: raw.credits_from,
        nextAt: raw.next_credits_at,
        until: raw.credits_until,
      },
      spendableCredits: raw.spendable_credits ?? raw.credits_remaining,
      trialCredits: raw.trial_credits,
      stripeCustomerId: raw.subscription?.stripe_customer_id || undefined,
      stripeSubscriptionId: raw.subscription?.stripe_subscription_id || undefined,
      paymentOpen: raw.payment_open ?? false,
      testMode: raw.subscription?.sandbox || undefined,
      readOnly: raw.read_only ?? undefined,
    };
  }

  async billingGetUsage(workspaceSlug: string): Promise<BillingUsageBreakdown> {
    const raw = await this.fetchJSON<{ usage_by_operation?: Record<string, number> }>(
      `${this.billingEp(workspaceSlug)}/usage`,
    );
    const byOp = raw.usage_by_operation ?? {};
    const total = Object.values(byOp).reduce((sum, n) => sum + n, 0);
    return {
      aiTranslation: byOp.ai_translation ?? 0,
      aiQualityCheck: byOp.ai_quality_check ?? 0,
      aiFlowRuns: byOp.ai_flow_run ?? 0,
      automationRuns: byOp.automation_run ?? 0,
      // The total is the sum of everything charged, not of the four named rows:
      // a new operation type (context_scan, say) must land in the total rather than
      // vanish from it.
      total,
    };
  }

  async billingGetPlans(workspaceSlug: string): Promise<BillingPlansResponse> {
    return this.fetchJSON(`${this.billingEp(workspaceSlug)}/plans`);
  }

  async billingGetModelUsage(
    workspaceSlug: string,
    from?: string,
    to?: string,
  ): Promise<ModelUsageResponse> {
    const params = new URLSearchParams();
    if (from) params.set("from", from);
    if (to) params.set("to", to);
    const qs = params.toString();
    return this.fetchJSON(`${this.billingEp(workspaceSlug)}/model-usage${qs ? `?${qs}` : ""}`);
  }

  async billingCreateCheckout(
    workspaceSlug: string,
    plan: BillingPlan,
    successUrl: string,
    cancelUrl: string,
    seats: number | undefined,
    startNow: boolean,
  ): Promise<{ url: string }> {
    const { checkout_url } = await this.fetchJSON<{ checkout_url: string }>(
      `${this.billingEp(workspaceSlug)}/checkout`,
      {
        method: "POST",
        body: JSON.stringify({
          plan,
          seats,
          success_url: successUrl,
          cancel_url: cancelUrl,
          start_now: startNow,
        }),
      },
    );
    return { url: checkout_url };
  }

  async billingBuyCredits(
    workspaceSlug: string,
    successUrl: string,
    cancelUrl: string,
    startNow: boolean,
  ): Promise<{ url: string }> {
    const { checkout_url } = await this.fetchJSON<{ checkout_url: string }>(
      `${this.billingEp(workspaceSlug)}/buy-credits`,
      {
        method: "POST",
        body: JSON.stringify({
          success_url: successUrl,
          cancel_url: cancelUrl,
          start_now: startNow,
        }),
      },
    );
    return { url: checkout_url };
  }

  async billingCreatePortal(workspaceSlug: string, returnUrl: string): Promise<{ url: string }> {
    const { portal_url } = await this.fetchJSON<{ portal_url: string }>(
      `${this.billingEp(workspaceSlug)}/portal`,
      {
        method: "POST",
        body: JSON.stringify({ return_url: returnUrl }),
      },
    );
    return { url: portal_url };
  }

  async billingGetAccount(workspaceSlug: string): Promise<BillingAccount> {
    return billingAccountFromServer(
      await this.fetchJSON<ServerBillingAccount>(`${this.billingEp(workspaceSlug)}/account`),
    );
  }

  async billingGetInvoices(workspaceSlug: string): Promise<BillingInvoice[]> {
    const { invoices } = await this.fetchJSON<{ invoices?: ServerBillingInvoice[] }>(
      `${this.billingEp(workspaceSlug)}/invoices`,
    );
    return (invoices ?? []).map(billingInvoiceFromServer);
  }

  async billingGetPurchases(workspaceSlug: string): Promise<Purchase[]> {
    const { purchases } = await this.fetchJSON<{ purchases?: ServerPurchase[] }>(
      `${this.billingEp(workspaceSlug)}/purchases`,
    );
    return (purchases ?? []).map(purchaseFromServer);
  }

  async billingWithdraw(workspaceSlug: string, purchaseId: string): Promise<WithdrawalStatus> {
    const { status } = await this.postBilling<{ status: WithdrawalStatus }>(
      workspaceSlug,
      "withdraw",
      { id: purchaseId },
    );
    return status;
  }

  async billingGetEditors(workspaceSlug: string): Promise<EditorSeats> {
    return editorSeatsFromServer(
      await this.fetchJSON<ServerEditorSeats>(`${this.billingEp(workspaceSlug)}/editors`),
    );
  }

  private postBilling<T>(workspaceSlug: string, path: string, body: object = {}): Promise<T> {
    return this.fetchJSON<T>(`${this.billingEp(workspaceSlug)}/${path}`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  private async changeBilling(
    workspaceSlug: string,
    path: string,
    body?: object,
  ): Promise<PaymentOutcome> {
    return paymentOutcomeFromServer(
      await this.postBilling<ServerPaymentOutcome>(workspaceSlug, path, body),
    );
  }

  async billingPreviewChange(
    workspaceSlug: string,
    { plan, seats }: PlanChoice,
  ): Promise<PlanChangePreview> {
    return planChangePreviewFromServer(
      await this.postBilling<ServerPlanChangePreview>(workspaceSlug, "preview", { plan, seats }),
    );
  }

  billingChangePlan(
    workspaceSlug: string,
    confirmed: PlanChangePreview,
    startNow: boolean,
  ): Promise<PaymentOutcome> {
    return this.changeBilling(workspaceSlug, "change", planChangeToServer(confirmed, startNow));
  }

  billingCancelPlan(workspaceSlug: string): Promise<PaymentOutcome> {
    return this.changeBilling(workspaceSlug, "cancel");
  }

  billingKeepPlan(workspaceSlug: string): Promise<PaymentOutcome> {
    return this.changeBilling(workspaceSlug, "keep");
  }

  billingPayInvoice(workspaceSlug: string): Promise<PaymentOutcome> {
    return this.changeBilling(workspaceSlug, "pay");
  }

  async billingOpenPayment(
    workspaceSlug: string,
    request: PaymentFormRequest,
    returnUrl: string,
    startNow: boolean,
    look?: FormLook,
  ): Promise<PaymentForm> {
    return paymentFormFromServer(
      await this.postBilling<ServerPaymentForm>(
        workspaceSlug,
        "payments",
        paymentFormToServer(request, returnUrl, startNow, look),
      ),
    );
  }

  billingFinishPayment(workspaceSlug: string, id: string): Promise<PaymentOutcome> {
    return this.changeBilling(workspaceSlug, "payments/finish", { id });
  }

  // The ledger is the `entries` of the usage response; there is no /ledger route
  // (the old call to one 404'd, which is why Credit Transactions was always
  // empty).
  async billingGetLedger(
    workspaceSlug: string,
    from?: string,
    to?: string,
    opts?: { limit?: number; offset?: number; operation?: string },
  ): Promise<CreditLedgerEntry[]> {
    const page = await this.billingGetLedgerPage(workspaceSlug, { from, to, ...opts });
    return page.entries;
  }

  async billingGetLedgerPage(
    workspaceSlug: string,
    query?: CreditLedgerQuery,
  ): Promise<CreditLedgerPage> {
    const params = new URLSearchParams();
    if (query?.from) params.set("from", query.from);
    if (query?.to) params.set("to", query.to);
    if (query?.limit !== undefined) params.set("limit", String(query.limit));
    if (query?.offset !== undefined) params.set("offset", String(query.offset));
    if (query?.operation) params.set("operation", query.operation);
    const qs = params.toString();
    const raw = await this.fetchJSON<{
      entries?: CreditLedgerEntryDTO[];
      total?: number;
      limit?: number;
      offset?: number;
      usage_by_operation?: Record<string, number>;
      net_by_operation?: Record<string, number>;
      from?: string;
      to?: string;
    }>(`${this.billingEp(workspaceSlug)}/usage${qs ? `?${qs}` : ""}`);
    return {
      entries: (raw.entries ?? []).map((e) => ({
        id: String(e.id),
        amount: e.amount,
        balanceAfter: e.balance_after,
        operation: e.operation,
        referenceId: e.reference_id,
        createdAt: e.created_at,
      })),
      total: raw.total ?? 0,
      limit: raw.limit ?? 0,
      offset: raw.offset ?? 0,
      usage_by_operation: raw.usage_by_operation ?? {},
      net_by_operation: raw.net_by_operation ?? {},
      from: raw.from ?? "",
      to: raw.to ?? "",
    };
  }

  // ── Brand knowledge graph: concepts ───────────────────────────────────
  // The concept routes share the /concepts base (termsEp) with the Terminology
  // block above; these add the graph/governance surface.

  private conceptEp(ws: string, conceptId: string) {
    // Concept IDs are path segments that may carry a colon (e.g. the
    // terms's `term:<hash>` IDs). `:` is path-legal (RFC 3986 pchar) and the
    // server stores/matches IDs raw, so we must NOT percent-encode it:
    // encodeURIComponent's `%3A` would 404. Encode everything else (notably `/`).
    return `${this.termsEp(ws)}/${encodeConceptSegment(conceptId)}`;
  }

  private marketsEp(ws: string) {
    return `/api/v1/${ws}/markets`;
  }

  private changesetsEp(ws: string) {
    return `/api/v1/${ws}/changesets`;
  }

  private changesetEp(ws: string, id: string) {
    return `${this.changesetsEp(ws)}/${encodeURIComponent(id)}`;
  }

  async listConcepts(
    workspaceSlug: string,
    params?: ListConceptsParams,
  ): Promise<TermSearchResult> {
    const q = new URLSearchParams();
    if (params?.q) q.set("q", params.q);
    if (params?.status) q.set("status", params.status);
    if (params?.domain) q.set("domain", params.domain);
    if (params?.market) q.set("market", params.market);
    if (params?.locale) q.set("locale", params.locale);
    if (params?.source) q.set("source", params.source);
    if (params?.stream) q.set("stream", params.stream);
    if (params?.project_id) q.set("project_id", params.project_id);
    if (params?.at) q.set("at", params.at);
    if (params?.sort) q.set("sort", params.sort);
    if (params?.offset !== undefined) q.set("offset", String(params.offset));
    if (params?.limit !== undefined) q.set("limit", String(params.limit));
    const qs = q.toString();
    return this.fetchJSON(`${this.termsEp(workspaceSlug)}${qs ? `?${qs}` : ""}`);
  }

  async getConceptStatusCounts(workspaceSlug: string): Promise<ConceptStatusCounts> {
    return this.fetchJSON(`${this.termsEp(workspaceSlug)}/status-counts`);
  }

  async getConceptLocaleCoverage(workspaceSlug: string): Promise<LocaleCoverageReport> {
    return this.fetchJSON(`${this.termsEp(workspaceSlug)}/locale-coverage`);
  }

  async getConcept(workspaceSlug: string, conceptId: string): Promise<ConceptInfo> {
    return this.fetchJSON(this.conceptEp(workspaceSlug, conceptId));
  }

  async createConcept(workspaceSlug: string, req: AddConceptRequest): Promise<ConceptInfo> {
    return this.fetchJSON(this.termsEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async getConceptStory(workspaceSlug: string, conceptId: string): Promise<ConceptStory> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/story`);
  }

  async listConceptRelations(
    workspaceSlug: string,
    conceptId: string,
    scope?: RelationScope,
  ): Promise<ConceptRelation[]> {
    const q = new URLSearchParams();
    if (scope?.as_of) q.set("as_of", scope.as_of);
    if (scope?.market) q.set("market", scope.market);
    const qs = q.toString();
    return this.fetchJSON(
      `${this.conceptEp(workspaceSlug, conceptId)}/relations${qs ? `?${qs}` : ""}`,
    );
  }

  async addConceptRelation(
    workspaceSlug: string,
    conceptId: string,
    req: AddConceptRelationRequest,
  ): Promise<ConceptRelation> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/relations`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async deleteConceptRelation(
    workspaceSlug: string,
    conceptId: string,
    relationId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.conceptEp(workspaceSlug, conceptId)}/relations/${encodeURIComponent(relationId)}`,
      { method: "DELETE" },
    );
  }

  async getConceptBlastRadius(workspaceSlug: string, conceptId: string): Promise<ConceptUsage> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/blast-radius`);
  }

  async getConceptProjects(
    workspaceSlug: string,
    conceptId: string,
    query: ConceptProjectsQuery = {},
  ): Promise<ConceptProjects> {
    const params = new URLSearchParams();
    if (query.project) params.set("project", query.project);
    if (query.at) params.set("at", query.at);
    if (query.market) params.set("market", query.market);
    if (query.limit) params.set("limit", String(query.limit));
    const search = params.toString();
    return this.fetchJSON(
      `/api/v1/${workspaceSlug}/context/concepts/${encodeConceptSegment(conceptId)}/projects${
        search ? `?${search}` : ""
      }`,
    );
  }

  async getContextNeighbours(
    workspaceSlug: string,
    projectId: string,
    node: string,
    query: { stream?: string; relation?: string; limit?: number; offset?: number } = {},
  ): Promise<NeighboursAnswer> {
    const params = new URLSearchParams({ node });
    if (query.stream) params.set("stream", query.stream);
    if (query.relation) params.set("relation", query.relation);
    if (query.limit) params.set("limit", String(query.limit));
    if (query.offset) params.set("offset", String(query.offset));
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/context/neighbours?${params}`,
    );
  }

  async getContextSimilar(
    workspaceSlug: string,
    projectId: string,
    block: string,
    mode: SimilarMode,
    query: { stream?: string; limit?: number } = {},
  ): Promise<SimilarAnswer> {
    const params = new URLSearchParams({ block, mode });
    if (query.stream) params.set("stream", query.stream);
    if (query.limit) params.set("limit", String(query.limit));
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/similar?${params}`);
  }

  async getContextMap(
    workspaceSlug: string,
    projectId: string,
    query: {
      stream?: string;
      point?: string;
      by?: "document" | "kind";
      groupBy?: string;
      where?: AxisFilter[];
    } = {},
  ): Promise<MapSummary> {
    const params = new URLSearchParams();
    if (query.stream) params.set("stream", query.stream);
    if (query.groupBy !== undefined || (query.where?.length ?? 0) > 0) {
      // A slice: each filter is its own `where=axis=value` parameter.
      if (query.groupBy) params.set("group_by", query.groupBy);
      for (const f of query.where ?? []) params.append("where", `${f.axis}=${f.value}`);
    } else if (query.point !== undefined) {
      params.set("zoom", "true");
      params.set("point", query.point);
      if (query.by) params.set("by", query.by);
    }
    const search = params.toString();
    return this.fetchJSON(
      `${this.projectEp(workspaceSlug, projectId)}/context/map${search ? `?${search}` : ""}`,
    );
  }

  async getContextLens(
    workspaceSlug: string,
    projectId: string,
    query: LensQuery & { stream?: string },
  ): Promise<LensSummary> {
    const params = new URLSearchParams({ lens: query.lens });
    if (query.stream) params.set("stream", query.stream);
    if (query.groupBy) params.set("group_by", query.groupBy);
    if (query.period) params.set("period", query.period);
    if (query.periods) params.set("periods", String(query.periods));
    if (query.limit) params.set("limit", String(query.limit));
    // Each filter is its own `where=axis=value` parameter, as the map takes them.
    for (const f of query.where ?? []) params.append("where", `${f.axis}=${f.value}`);
    return lensFromServer(
      await this.fetchJSON<LensSummary>(
        `${this.projectEp(workspaceSlug, projectId)}/context/lens?${params}`,
      ),
      query.lens,
    );
  }

  async getContextExplain(
    workspaceSlug: string,
    projectId: string,
    subject: { block: string } | { path: string },
    query: { stream?: string } = {},
  ): Promise<ExplainAnswer> {
    const params = new URLSearchParams(
      "block" in subject ? { block: subject.block } : { path: subject.path },
    );
    if (query.stream) params.set("stream", query.stream);
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/explain?${params}`);
  }

  async getContextDecision(
    workspaceSlug: string,
    projectId: string,
    decision: string,
    query: { stream?: string; limit?: number } = {},
  ): Promise<DecisionContextAnswer> {
    const params = new URLSearchParams({ decision });
    if (query.stream) params.set("stream", query.stream);
    if (query.limit) params.set("limit", String(query.limit));
    const answer = await this.fetchJSON<DecisionContextAnswer>(
      `${this.projectEp(workspaceSlug, projectId)}/context/decision?${params}`,
    );
    // An older server sends an empty list as null; the page reads lists.
    return { ...answer, changes: answer.changes ?? [], since: answer.since ?? [] };
  }

  async getContextImpact(
    workspaceSlug: string,
    projectId: string,
    change: ImpactChange,
    query: { stream?: string } = {},
  ): Promise<ImpactAnswer> {
    const params = new URLSearchParams({ kind: change.kind });
    const fields: Record<string, string | undefined> =
      change.kind === "constraint" ? {} : (change as unknown as Record<string, string | undefined>);
    for (const key of [
      "term",
      "replacement",
      "scope",
      "locale",
      "collection",
      "to",
      "profile",
      "voice",
    ]) {
      const value = fields[key];
      if (value) params.set(key, value);
    }
    if (query.stream) params.set("stream", query.stream);
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/impact?${params}`);
  }

  async redraftBlock(
    workspaceSlug: string,
    projectId: string,
    req: RedraftRequest,
    query: { stream?: string } = {},
  ): Promise<RedraftResult> {
    const qs = query.stream ? `?stream=${encodeURIComponent(query.stream)}` : "";
    return this.fetchJSON(`${this.projectEp(workspaceSlug, projectId)}/context/redraft${qs}`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  private pinnedEp(ws: string, projectId: string, collectionId?: string): string {
    const base = `${this.projectEp(ws, projectId)}/context/pinned`;
    return collectionId ? `${base}/${encodeURIComponent(collectionId)}` : base;
  }

  async listPinned(workspaceSlug: string, projectId: string): Promise<PinnedCollection[]> {
    const answer = await this.fetchJSON<PinnedListAnswer>(this.pinnedEp(workspaceSlug, projectId));
    return answer.collections ?? [];
  }

  async createPinned(
    workspaceSlug: string,
    projectId: string,
    input: CreatePinnedInput,
  ): Promise<PinnedCollection> {
    return this.fetchJSON(this.pinnedEp(workspaceSlug, projectId), {
      method: "POST",
      body: JSON.stringify(input),
    });
  }

  async renamePinned(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    input: RenamePinnedInput,
  ): Promise<PinnedCollection> {
    return this.fetchJSON(this.pinnedEp(workspaceSlug, projectId, collectionId), {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  }

  async getPinnedReview(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<PinnedReview> {
    const answer = await this.fetchJSON<PinnedReview>(
      `${this.pinnedEp(workspaceSlug, projectId, collectionId)}/review`,
    );
    return {
      scope: { ...answer.scope, notes: answer.scope?.notes ?? [] },
      languages: answer.languages ?? [],
    };
  }

  async deletePinned(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<void> {
    await this.fetchJSON(this.pinnedEp(workspaceSlug, projectId, collectionId), {
      method: "DELETE",
    });
  }

  async pinItems(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    items: PinnedItemInput[],
  ): Promise<PinnedCollection> {
    return this.fetchJSON(`${this.pinnedEp(workspaceSlug, projectId, collectionId)}/items`, {
      method: "POST",
      body: JSON.stringify({ items }),
    });
  }

  async unpinItems(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    refs: string[],
  ): Promise<PinnedCollection> {
    return this.fetchJSON(`${this.pinnedEp(workspaceSlug, projectId, collectionId)}/items/remove`, {
      method: "POST",
      body: JSON.stringify({ refs }),
    });
  }

  async getFeedTouched(
    workspaceSlug: string,
    projectId: string,
    entryId: string,
    query: { limit?: number; offset?: number } = {},
  ): Promise<FeedTouched> {
    const params = new URLSearchParams();
    if (query.limit) params.set("limit", String(query.limit));
    if (query.offset) params.set("offset", String(query.offset));
    const qs = params.size ? `?${params}` : "";
    const answer = await this.fetchJSON<FeedTouched>(
      `${this.projectEp(workspaceSlug, projectId)}/feed/${encodeURIComponent(entryId)}/touched${qs}`,
    );
    return {
      ...answer,
      text_cap: answer.text_cap ?? 0,
      items: answer.items ?? [],
      notes: answer.notes ?? [],
    };
  }

  async listObservations(workspaceSlug: string, conceptId: string): Promise<Observation[]> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/observations`);
  }

  async addObservation(
    workspaceSlug: string,
    conceptId: string,
    req: AddObservationRequest,
  ): Promise<Observation> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/observations`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async deleteObservation(
    workspaceSlug: string,
    conceptId: string,
    observationId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.conceptEp(workspaceSlug, conceptId)}/observations/${encodeURIComponent(observationId)}`,
      { method: "DELETE" },
    );
  }

  async listConceptComments(workspaceSlug: string, conceptId: string): Promise<Comment[]> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/comments`);
  }

  async addConceptComment(
    workspaceSlug: string,
    conceptId: string,
    req: AddCommentRequest,
  ): Promise<Comment> {
    return this.fetchJSON(`${this.conceptEp(workspaceSlug, conceptId)}/comments`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async resolveConceptComment(
    workspaceSlug: string,
    conceptId: string,
    commentId: string,
    resolved?: boolean,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.conceptEp(workspaceSlug, conceptId)}/comments/${encodeURIComponent(commentId)}/resolve`,
      {
        method: "POST",
        body: JSON.stringify(resolved === undefined ? {} : { resolved }),
      },
    );
  }

  async deleteConceptComment(
    workspaceSlug: string,
    conceptId: string,
    commentId: string,
  ): Promise<void> {
    await this.fetchJSON(
      `${this.conceptEp(workspaceSlug, conceptId)}/comments/${encodeURIComponent(commentId)}`,
      { method: "DELETE" },
    );
  }

  // ── Brand knowledge graph: markets ─────────────────────────────────────

  async listMarkets(workspaceSlug: string): Promise<Market[]> {
    return this.fetchJSON(this.marketsEp(workspaceSlug));
  }

  async createMarket(workspaceSlug: string, req: MarketRequest): Promise<Market> {
    return this.fetchJSON(this.marketsEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async updateMarket(workspaceSlug: string, marketId: string, req: MarketRequest): Promise<Market> {
    return this.fetchJSON(`${this.marketsEp(workspaceSlug)}/${encodeURIComponent(marketId)}`, {
      method: "PUT",
      body: JSON.stringify(req),
    });
  }

  async deleteMarket(workspaceSlug: string, marketId: string, baseRevision: string): Promise<void> {
    await this.fetchJSON(
      `${this.marketsEp(workspaceSlug)}/${encodeURIComponent(marketId)}?base_revision=${encodeURIComponent(baseRevision)}`,
      { method: "DELETE" },
    );
  }

  // ── Brand knowledge graph: change-sets ───────────────────────────────────

  async listChangesets(workspaceSlug: string, status?: ChangeSetStatus): Promise<ChangeSet[]> {
    const qs = status ? `?status=${encodeURIComponent(status)}` : "";
    return this.fetchJSON(`${this.changesetsEp(workspaceSlug)}${qs}`);
  }

  async getChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSetDetail> {
    return this.fetchJSON(this.changesetEp(workspaceSlug, changesetId));
  }

  async createChangeset(workspaceSlug: string, req: CreateChangeSetRequest): Promise<ChangeSet> {
    return this.fetchJSON(this.changesetsEp(workspaceSlug), {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async patchChangeset(
    workspaceSlug: string,
    changesetId: string,
    req: UpdateChangeSetRequest,
  ): Promise<ChangeSet> {
    return this.fetchJSON(this.changesetEp(workspaceSlug, changesetId), {
      method: "PATCH",
      body: JSON.stringify(req),
    });
  }

  async appendChangesetOp(
    workspaceSlug: string,
    changesetId: string,
    req: AddChangeSetOpRequest,
  ): Promise<ChangeSetOp> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/ops`, {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  async removeChangesetOp(workspaceSlug: string, changesetId: string, seq: number): Promise<void> {
    await this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/ops/${seq}`, {
      method: "DELETE",
    });
  }

  async submitChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSet> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/submit`, {
      method: "POST",
    });
  }

  async approveChangeset(
    workspaceSlug: string,
    changesetId: string,
    req?: ReviewRequest,
  ): Promise<ChangeSet> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/approve`, {
      method: "POST",
      body: JSON.stringify(req ?? {}),
    });
  }

  async rejectChangeset(
    workspaceSlug: string,
    changesetId: string,
    req?: ReviewRequest,
  ): Promise<ChangeSet> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/reject`, {
      method: "POST",
      body: JSON.stringify(req ?? {}),
    });
  }

  async mergeChangeset(workspaceSlug: string, changesetId: string): Promise<MergeResult> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/merge`, {
      method: "POST",
    });
  }

  async abandonChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSet> {
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/abandon`, {
      method: "POST",
    });
  }

  async refreshChangesetBlastRadius(
    workspaceSlug: string,
    changesetId: string,
  ): Promise<ChangeSetImpact> {
    // `fresh=1` is the one value the server reads as "walk it now"; nothing is
    // persisted, so the stored summary is left as it was.
    return this.fetchJSON(`${this.changesetEp(workspaceSlug, changesetId)}/blast-radius?fresh=1`);
  }

  // ── Utility ──────────────────────────────────────────────────────────────

  async getKnownLocales(): Promise<LocaleInfo[]> {
    const info = await this.fetchJSON<{ locales: LocaleInfo[] }>("/api/v1/info");
    return info.locales;
  }

  async listFormats(): Promise<FormatInfo[]> {
    const info = await this.fetchJSON<{ formats: FormatInfo[] }>("/api/v1/info");
    return info.formats;
  }

  async listTools(): Promise<ToolInfo[]> {
    const info = await this.fetchJSON<{ tools: ToolInfo[] }>("/api/v1/info");
    return info.tools;
  }

  async getToolSchema(name: string): Promise<ComponentSchema | null> {
    try {
      return await this.fetchJSON<ComponentSchema>(
        `/api/v1/tools/${encodeURIComponent(name)}/schema`,
      );
    } catch (e) {
      // The server answers 404 for a tool without a schema.
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    }
  }
}
