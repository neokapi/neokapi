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
  ServerReviewPlan,
  WithdrawalStatus,
} from "@neokapi/bowrain-client";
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
import type {
  FieldSave,
  Passage,
  PassageRequest,
  ReadPage,
  ReadRequest,
} from "@neokapi/contract-types";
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
  ProjectReadOptions,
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
  BillingPlansResponse,
  BillingUsageBreakdown,
  CreditLedgerEntry,
  ModelUsageResponse,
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
  UploadFilesResult,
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
import type { ChangeResult, ContentChangeSet } from "@neokapi/editor";
import type {
  ChannelAliasJudgement,
  ChannelAliasProposal,
  ChannelAliasProposalsResponse,
  ChannelProposalStatus,
} from "../types/channel-proposals";
import type { ConceptProjects, ConceptProjectsQuery } from "../types/context-graph";
import type {
  CreatePinnedInput,
  AxisFilter,
  DecisionContextAnswer,
  ExplainAnswer,
  FeedTouched,
  ImpactAnswer,
  ImpactChange,
  LensQuery,
  LensSummary,
  MapSummary,
  NeighboursAnswer,
  PinnedCollection,
  PinnedItemInput,
  PinnedReview,
  RedraftRequest,
  RedraftResult,
  RenamePinnedInput,
  SimilarAnswer,
  SimilarMode,
} from "@neokapi/context-explorer";

/**
 * ApiAdapter abstracts the communication layer so that the same
 * UI components work in both the Wails desktop app and the REST web app.
 */
export interface ApiAdapter {
  // Server config
  getConfig(): Promise<ConfigResponse>;
  /** Public platform config (signups gate, maintenance, model-choice set). */
  getPublicPlatformConfig(): Promise<PublicPlatformConfig>;

  // Auth
  getCurrentUser(): Promise<User | null>;
  /**
   * Attempt a session refresh through the normal auth-refresh path, without
   * carrying a request. Resolves true when the session is (again) valid and
   * false when it is over, and rejects when the server did not answer. An event
   * stream calls it after a 401. Optional: only cookie/token adapters (web
   * REST) implement it; the desktop's keychain-Bearer transport has no cookie
   * session to refresh, and callers must treat an absent member as "nothing to
   * refresh".
   */
  refreshSession?(): Promise<boolean>;

  // Account management: onboarding (handle pick), email change, slug check.
  getOnboardingStatus(): Promise<OnboardingStatus>;
  /** `termsVersion` is the version of the terms of service that the page showed, which the
   * person accepts with the form. */
  completeOnboarding(slug: string, displayName?: string, termsVersion?: string): Promise<Workspace>;
  /** Records that the caller accepts the terms of service. */
  acceptTerms(version: string): Promise<Terms>;
  checkSlug(slug: string): Promise<SlugCheckResponse>;
  getEmailChange(): Promise<EmailChange>;
  /**
   * Starts the change of the caller's address and returns the address of the fresh
   * sign-in, which comes back to `returnPath`. The email goes out after it.
   */
  requestEmailChange(newEmail: string, returnPath: string): Promise<{ sign_in_url: string }>;
  /** Changes the address with the code from the email. */
  confirmEmailCode(code: string): Promise<EmailChangeConfirmResponse>;
  cancelEmailChange(): Promise<void>;
  /** Changes the address with the token of the mailed link. */
  confirmEmailChange(token: string): Promise<EmailChangeConfirmResponse>;
  /** Stores the caller's answer about usage data. It counts at once for what the
   * server sends. */
  answerUsageData(allowed: boolean): Promise<UsageData>;
  /** Records that this sign-in shows the question about usage data. `ask` is
   * false when it may not: the question comes back in one later sign-in only. */
  askUsageData(): Promise<{ ask: boolean }>;
  /** The caller's linked GitHub account. */
  getGitHubAccount(): Promise<GitHubAccount>;
  /**
   * The GitHub page where the caller signs in to link their account. GitHub
   * returns them to the GitHub setup page with a code and state for
   * {@link linkGitHubAccount}.
   */
  githubAccountLinkUrl(): Promise<{ url: string }>;
  linkGitHubAccount(code: string, state: string): Promise<GitHubAccount>;
  unlinkGitHubAccount(): Promise<GitHubAccount>;

  // Account security: self-service passkey (WebAuthn) management. The server
  // relays the ceremony (Cognito) or steers to an account console (Keycloak);
  // no identity-provider token ever reaches the browser.
  getAccountSecurity(): Promise<AccountSecurity>;
  listPasskeys(): Promise<PasskeyListResponse>;
  passkeyRegisterStart(): Promise<PasskeyRegisterStartResponse>;
  passkeyRegisterFinish(req: PasskeyRegisterFinishRequest): Promise<void>;
  deletePasskey(id: string): Promise<void>;
  /** What a deletion of the reader's account deletes, and what blocks it. */
  getAccountDeletion(): Promise<AccountDeletion>;
  /**
   * Confirms the deletion of the account and returns the address of the fresh sign-in
   * that deletes it. workspaceIds are the workspaces that the person saw as deleted
   * with it.
   */
  deleteAccount(email: string, workspaceIds: string[]): Promise<{ sign_in_url: string }>;

  // Admin: workspace slug-rename reservations.
  adminListSlugReservations(): Promise<SlugReservation[]>;
  adminReleaseSlugReservation(slug: string): Promise<void>;

  // Workspaces
  listWorkspaces(): Promise<Workspace[]>;
  createWorkspace(name: string, slug: string): Promise<Workspace>;
  getWorkspace(slug: string): Promise<Workspace>;
  updateWorkspace(slug: string, data: Partial<Workspace>): Promise<Workspace>;
  /** What a deletion of the workspace deletes. Only an owner can read it. */
  getWorkspaceDeletion(slug: string): Promise<WorkspaceDeletion>;
  /** Deletes the workspace with everything in it. name is its name, as the owner typed it. */
  deleteWorkspace(slug: string, name: string): Promise<void>;

  // Members
  listMembers(workspaceSlug: string): Promise<Membership[]>;
  addMember(workspaceSlug: string, userId: string, role: string): Promise<void>;
  updateMemberRole(workspaceSlug: string, userId: string, role: string): Promise<void>;
  removeMember(workspaceSlug: string, userId: string): Promise<void>;
  /** Makes a member the owner in place of the reader, who becomes a member. */
  handOverWorkspace(workspaceSlug: string, userId: string): Promise<HandOverResponse>;

  // Invites
  listInvites(workspaceSlug: string): Promise<Invite[]>;
  createInvite(
    workspaceSlug: string,
    email: string,
    role: string,
    maxUses: number,
  ): Promise<Invite>;
  deleteInvite(workspaceSlug: string, inviteId: string): Promise<void>;
  acceptInvite(code: string): Promise<AcceptInviteResponse>;

  // Role Templates
  listRoleTemplates(workspaceSlug: string): Promise<RoleTemplate[]>;
  createRoleTemplate(
    workspaceSlug: string,
    data: {
      name: string;
      display_name: string;
      description: string;
      permissions: string[];
      position?: number;
    },
  ): Promise<RoleTemplate>;
  updateRoleTemplate(
    workspaceSlug: string,
    roleId: string,
    data: {
      name?: string;
      display_name?: string;
      description?: string;
      permissions?: string[];
      position?: number;
    },
  ): Promise<RoleTemplate>;
  deleteRoleTemplate(workspaceSlug: string, roleId: string): Promise<void>;

  // Project Members
  listProjectMembers(workspaceSlug: string, projectId: string): Promise<ProjectMembership[]>;
  addProjectMember(
    workspaceSlug: string,
    projectId: string,
    data: {
      user_id: string;
      role_id: string;
      languages?: string[];
      /** The region of the context space this member governs. Absent = all of it. */
      coordinates?: Record<string, string>;
    },
  ): Promise<ProjectMembership>;
  updateProjectMember(
    workspaceSlug: string,
    projectId: string,
    userId: string,
    data: {
      role_id: string;
      languages?: string[];
      coordinates?: Record<string, string>;
    },
  ): Promise<ProjectMembership>;
  removeProjectMember(workspaceSlug: string, projectId: string, userId: string): Promise<void>;

  // API Tokens
  listApiTokens(workspaceSlug: string): Promise<ApiToken[]>;
  createApiToken(
    workspaceSlug: string,
    name: string,
    expireDays: number,
    scopes?: string[],
    /**
     * Names the tool the token is for, such as a CI workflow. The server
     * records work done under it as the tool's, issued by the member who
     * mints it, and that member can review it.
     */
    toolName?: string,
  ): Promise<CreateApiTokenResponse>;
  deleteApiToken(workspaceSlug: string, tokenId: string): Promise<void>;

  // Claim
  claimProject(claimToken: string): Promise<ClaimProjectResponse>;

  // Streams
  listStreams(workspaceSlug: string, projectId: string): Promise<StreamInfo[]>;
  createStream(
    workspaceSlug: string,
    projectId: string,
    req: CreateStreamRequest,
  ): Promise<StreamInfo>;
  getStream(workspaceSlug: string, projectId: string, streamName: string): Promise<StreamInfo>;
  updateStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    data: { description?: string; properties?: Record<string, string> },
  ): Promise<StreamInfo>;
  deleteStream(workspaceSlug: string, projectId: string, streamName: string): Promise<void>;
  /** Compares a stream with its parent, from the change `offset` on. */
  diffStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    offset?: number,
  ): Promise<StreamDiffResult>;
  mergeStream(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    dryRun?: boolean,
  ): Promise<StreamMergeResult>;
  lockStream(workspaceSlug: string, projectId: string, streamName: string): Promise<StreamInfo>;
  unlockStream(workspaceSlug: string, projectId: string, streamName: string): Promise<StreamInfo>;

  // Stream tags
  listStreamTags(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
  ): Promise<StreamTag[]>;
  createStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    req: CreateStreamTagRequest,
  ): Promise<StreamTag>;
  getStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    tagName: string,
  ): Promise<StreamTag>;
  deleteStreamTag(
    workspaceSlug: string,
    projectId: string,
    streamName: string,
    tagName: string,
  ): Promise<void>;
  listProjectTags(
    workspaceSlug: string,
    projectId: string,
    kind?: StreamTagKind,
  ): Promise<StreamTag[]>;

  // Projects (workspace-scoped)
  listProjects(workspaceSlug: string): Promise<ProjectInfo[]>;
  createProject(
    workspaceSlug: string,
    name: string,
    defaultSourceLanguage: string,
    targetLanguages: string[],
  ): Promise<ProjectInfo>;
  getProject(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
    opts?: ProjectReadOptions,
  ): Promise<ProjectInfo>;
  /**
   * What the caller may do on this project, as the server resolved it. A
   * surface offers only the actions the server will accept, so a translator
   * sees no Approve button rather than a 403 after clicking it.
   */
  getCallerPermissions(workspaceSlug: string, projectId: string): Promise<CallerPermissions>;
  /** What the caller may do in the workspace, beside the projects it holds. */
  getWorkspacePermissions(workspaceSlug: string): Promise<WorkspacePermissions>;
  updateProject(
    workspaceSlug: string,
    projectId: string,
    data: {
      name?: string;
      target_languages?: string[];
      dashboard_visibility?: string;
      converge_policy?: ConvergePolicy;
      properties?: Record<string, string>;
    },
  ): Promise<ProjectInfo>;
  deleteProject(workspaceSlug: string, projectId: string): Promise<void>;
  restoreProject(workspaceSlug: string, projectId: string): Promise<void>;
  permanentlyDeleteProject(workspaceSlug: string, projectId: string): Promise<void>;
  listArchivedProjects(workspaceSlug: string): Promise<ArchivedProject[]>;
  restoreStream(workspaceSlug: string, projectId: string, streamName: string): Promise<void>;
  uploadFiles(
    workspaceSlug: string,
    projectId: string,
    files: File[],
    stream?: string,
  ): Promise<UploadFilesResult>;
  removeFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<ProjectInfo>;

  // Measured steerability (model recommendation sweeps, project-scoped).
  // The GET carries the instance-wide model_sweeps.enabled gate so the
  // settings panel can disable Refresh with a reason; the refresh POST
  // enqueues one sweep per target locale (manage-brand permission, flag on).
  getModelRecommendations(
    workspaceSlug: string,
    projectId: string,
  ): Promise<ModelRecommendationsResponse>;
  refreshModelRecommendations(
    workspaceSlug: string,
    projectId: string,
  ): Promise<{ enqueued: number; locales: string[] }>;

  // Collections (project-scoped)
  listCollections(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<CollectionInfo[]>;
  createCollection(
    workspaceSlug: string,
    projectId: string,
    req: CreateCollectionRequest,
  ): Promise<CollectionInfo>;
  getCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<CollectionInfo>;
  updateCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    req: Partial<CreateCollectionRequest>,
  ): Promise<CollectionInfo>;
  deleteCollection(workspaceSlug: string, projectId: string, collectionId: string): Promise<void>;
  uploadToCollection(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    files: File[],
    stream?: string,
  ): Promise<UploadFilesResult>;

  // Integration connectors (Bowrain AD-011). Workspace-scoped CMS/design/
  // marketing integrations (WordPress, Figma, HubSpot); a connector is added
  // once per workspace, and fetch/publish bind it to a specific project.
  // Config secrets are write-only: the list never echoes them back.
  listConnectors(workspaceSlug: string): Promise<ConnectorInfo[]>;
  addConnector(
    workspaceSlug: string,
    type: string,
    config: Record<string, string>,
  ): Promise<ConnectorInfo>;
  /**
   * Replaces a connector's config. A secret left blank keeps the stored one, and
   * an address sent back as the list shows it stays as it is.
   */
  updateConnector(
    workspaceSlug: string,
    connectorId: string,
    config: Record<string, string>,
  ): Promise<ConnectorInfo>;
  removeConnector(workspaceSlug: string, connectorId: string): Promise<void>;
  /** Sets when a repository connection's pull request report comments. */
  setPullRequestComment(
    workspaceSlug: string,
    connectorId: string,
    mode: PullRequestCommentMode,
  ): Promise<void>;
  // GitHub App post-install setup: the repositories an installation covers
  // (annotated with existing bindings), and binding one to a project, which
  // creates an app-auth forge connector server-side.
  /**
   * The GitHub page where the user authorizes the app. GitHub returns them to
   * the setup page with a code and state for {@link githubSignIn}.
   */
  githubSignInUrl(workspaceSlug: string): Promise<{ url: string }>;
  /**
   * Connect to this workspace every installation of the app that the signed-in
   * GitHub user administers. It is the only way an installation becomes a
   * workspace's; every other installation endpoint requires it.
   */
  githubSignIn(workspaceSlug: string, code: string, state: string): Promise<GitHubSignInResult>;
  listInstallationRepos(workspaceSlug: string, installationId: string): Promise<InstallationRepo[]>;
  /**
   * Inspect one repository of an installation before binding: reads the repo
   * tree server-side (no clone) and reports monorepo markers, i18n/content
   * signals, a proposed `patterns` value, and the files it matches.
   */
  detectInstallationRepo(
    workspaceSlug: string,
    installationId: string,
    repository: string,
    opts?: RepoDetectOptions,
  ): Promise<RepoDetection>;
  bindInstallationRepo(
    workspaceSlug: string,
    installationId: string,
    req: BindInstallationRepoRequest,
  ): Promise<BindInstallationRepoResult>;
  /**
   * Read a connector's sync state. The default is the cheap stored read
   * (last sync + last recorded ingest error): safe to poll. Pass
   * `{ probe: true }` for the deep live probe (item counts, pending
   * pull/push, remote reachability); for git/forge connectors that re-runs a
   * clone, so reserve it for explicit "Test"/manual surfaces, never polls.
   */
  getConnectorStatus(
    workspaceSlug: string,
    connectorId: string,
    opts?: { probe?: boolean },
  ): Promise<ConnectorSyncStatus>;
  /**
   * Read a whole panel's connector states in one call. `probe` applies to the
   * batch, with the same cost as the single read: reserve it for explicit
   * "Test" surfaces. At most 100 ids; a connector the server cannot answer for
   * lands in `unknown` rather than failing the call.
   */
  getConnectorStatuses(
    workspaceSlug: string,
    connectorIds: string[],
    opts?: { probe?: boolean },
  ): Promise<ConnectorStatusBatch>;
  /**
   * Start reading, for names and terms, at most `files` of the files the
   * connector's syncs stored and left unread (ConnectorSyncStatus.filesNotRead).
   * It uses the workspace's AI.
   */
  readConnectorFiles(
    workspaceSlug: string,
    projectId: string,
    connectorId: string,
    files: number,
  ): Promise<{ files: number; files_not_read: number }>;
  /** How many files of the project's first import wait for their translation. */
  getFirstImport(workspaceSlug: string, projectId: string): Promise<FirstImport>;
  /**
   * Start the translation of the project's first import, and the reading of its
   * files for names and terms. It uses the workspace's AI.
   */
  translateFirstImport(workspaceSlug: string, projectId: string): Promise<FirstImportStarted>;
  /** Pull content from the connector into the given project (synchronous). */
  fetchConnector(
    workspaceSlug: string,
    connectorId: string,
    projectId: string,
    paths?: string[],
  ): Promise<{ items_fetched: number }>;
  /**
   * List the content a connector can see, for the read-only content browser.
   * `projectId` scopes the listing when a connector can serve multiple projects.
   */
  listConnectorContent(
    workspaceSlug: string,
    connectorId: string,
    projectId?: string,
  ): Promise<ConnectorContentItem[]>;

  // Editor
  /**
   * One page of an item's blocks. `opts` narrows the page server-side: a
   * locale's status bucket, a case-insensitive substring over source and
   * target, translatability, and the page bounds.
   */
  getFileBlocks(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
    opts?: BlockQueryOptions,
  ): Promise<BlockInfo[]>;
  /**
   * The totals and status histogram for a block query, answered in SQL
   * without shipping a block. The histogram is what the call reports, so it
   * takes every block filter except `status`.
   */
  getBlockCounts(
    workspaceSlug: string,
    projectId: string,
    item?: string,
    locale?: string,
    stream?: string,
    opts?: { q?: string; translatable?: boolean },
  ): Promise<BlockCounts>;
  /**
   * One block, in the same shape `getFileBlocks` returns its elements.
   *
   * A surface that has just written a target reads back what the server now
   * holds rather than reconstructing it: the demotion an edit triggers, and
   * anything else the write recomputed, are the server's to decide.
   */
  getBlock(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    stream?: string,
  ): Promise<BlockInfo>;
  /** One item's metadata and block tallies, without the project's item list. */
  getItem(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    stream?: string,
  ): Promise<ItemInfo>;
  /**
   * Apply a change set (kapi.change/v1) to a stream of a project: how a person
   * saves a translation, decides on one, writes or removes a note and marks an
   * entity (see `contentChanges`). Every operation names its item by path as
   * `doc`, and an operation on a translation names the revision the surface
   * rendered as `if_match`.
   *
   * Resolves with the result (kapi.change-result/v1) whether the change set
   * landed or was refused; a stale refusal carries the edition as it now
   * stands. Rejects only when the request got no result.
   *
   * `requestId` is the id the server relays the change's events with.
   */
  applyChanges(
    workspaceSlug: string,
    projectId: string,
    set: ContentChangeSet,
    stream?: string,
    requestId?: string,
  ): Promise<ChangeResult>;
  /**
   * Propose a change set of the source to somebody who may edit it (POST
   * /:ws/projects/:id/streams/:stream/changes/propose). Nothing is written: the
   * new wording of each block waits as a source proposal.
   */
  proposeChanges(
    workspaceSlug: string,
    projectId: string,
    set: ContentChangeSet,
    stream?: string,
    requestId?: string,
  ): Promise<ProposedChanges>;
  /**
   * Ask for a draft of one block in one language (POST
   * /:ws/:id/context/redraft). A job writes it, and it waits for review.
   */
  redraft(
    workspaceSlug: string,
    projectId: string,
    text: { block: string; document: string; locale: string },
    stream?: string,
  ): Promise<{ job_id: string }>;
  pseudoTranslateFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    targetLocale: string,
    stream?: string,
  ): Promise<TranslationStats>;
  memoryTranslateFile(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    targetLocale: string,
    stream?: string,
  ): Promise<TranslationStats>;
  getWordCount(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<WordCountResult>;
  /** What an item's file would get in a language, before anybody looks for the file. */
  getFileTranslation(
    workspaceSlug: string,
    projectId: string,
    request: TranslatedFileRequest,
  ): Promise<FileTranslation>;
  /**
   * The file an item was uploaded from, given again, with the item's translation
   * written into it. A file with other texts is refused with `file_differs` and
   * the counts; `partial` writes the texts that are the same.
   */
  translateFile(
    workspaceSlug: string,
    projectId: string,
    request: TranslatedFileRequest,
    original: File,
    partial?: boolean,
  ): Promise<TranslatedFile>;
  getTranslationDashboard(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
    opts?: TranslationDashboardItemOpts,
  ): Promise<TranslationDashboardStats>;
  lookupMemoryForBlock(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<MemoryMatchInfo[]>;
  lookupTermsForBlock(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<BlockTermMatch[]>;
  /**
   * The five layers of context one unit is decided in, gathered server-side.
   * Both review surfaces call it for the unit under decision.
   */
  getReviewContext(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<ReviewContext>;

  // Block notes. A note is written and removed by a change set (applyChanges).
  listBlockNotes(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    stream?: string,
  ): Promise<BlockNote[]>;

  // Block history
  getBlockHistory(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    limit?: number,
    stream?: string,
  ): Promise<BlockHistoryEntry[]>;

  // Rollback / restore (#778)
  rollbackBlock(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    toSeq: number,
    locale: string,
    stream?: string,
  ): Promise<void>;
  revertBatch(
    workspaceSlug: string,
    projectId: string,
    correlationId: string,
    stream?: string,
  ): Promise<{ reverted: number }>;
  restoreToPoint(
    workspaceSlug: string,
    projectId: string,
    opts: RestorePointOptions,
  ): Promise<{ restored: number }>;
  setBlockStatus(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    status: BlockWorkflowStatus,
    reason?: string,
  ): Promise<void>;

  /**
   * One page of everything that waits for the caller's decision in the
   * workspace (GET /:ws/review/queue). The counts come with the first page.
   */
  getReviewQueue(workspaceSlug: string, query?: ReviewQueueQuery): Promise<QueuePage>;
  /**
   * One translation of the queue, with the bars the server holds it to (GET
   * /:ws/:id/pending-review/:ref?block=), or null when it no longer waits.
   */
  getPendingTranslation(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    stream?: string,
  ): Promise<PendingReviewEntry | null>;
  /**
   * One item of the project's context that waits for review (GET
   * /:ws/:id/context/deck/card). A 404 says that it no longer does.
   */
  getContextCard(
    workspaceSlug: string,
    projectId: string,
    item: ContextItemRef,
  ): Promise<ContextCard>;
  /** Record a decision about a context item (POST /:ws/:id/context/deck/decide). */
  decideContextCard(
    workspaceSlug: string,
    projectId: string,
    decision: ContextDecision,
  ): Promise<ContextDecisionResult>;
  /**
   * Where the project's source writes one of the wordings (POST
   * /:ws/:id/context/uses). They are content, so they go in the body and
   * never in the URL, which is logged.
   */
  getContextUses(
    workspaceSlug: string,
    projectId: string,
    forms: string[],
    stream?: string,
  ): Promise<ContextUses>;
  /**
   * Bulk "Approve all passing": promote to reviewed every pending block that
   * passes checks + the compliance bar, leaving flagged ones. When this empties
   * the project's review queue the server starts the completing convergence
   * run + delivery (`review_completed: true`). The solo-founder fast path.
   */
  approvePassingReview(
    workspaceSlug: string,
    projectId: string,
    req?: ApprovePassingRequest,
  ): Promise<ApprovePassingResult>;

  /**
   * The project's review plan for the caller (GET /:ws/:id/review/plan): the
   * coordinates, the context, the exceptions, the pages and what the
   * involvement leaves to the checks, in the order a reviewer works them.
   */
  getReviewPlan?(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ServerReviewPlan>;
  /** Confirms the project's coordinates as the plan lists them. */
  confirmReviewCoordinates?(workspaceSlug: string, projectId: string): Promise<void>;
  /** Sets how much the project's reviewers can be involved. */
  setReviewInvolvement?(
    workspaceSlug: string,
    projectId: string,
    involvement: ReviewInvolvement,
  ): Promise<void>;
  /**
   * The plan's last step: establishes every waiting translation that clears
   * every bar, recorded with the reason "review_policy".
   */
  settleReviewPlan?(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<{ approved: number; first_pass: boolean }>;
  /** Starts a scan of the project for candidate terms. */
  startReviewPlanScan?(workspaceSlug: string, projectId: string): Promise<void>;

  // Back-to-source review (RV-F): a reviewer proposes a source-text fix; a source
  // owner (PermEditSource) approves it (applying it and re-drafting every locale)
  // or rejects it.
  createSourceProposal(
    workspaceSlug: string,
    projectId: string,
    req: CreateSourceProposalRequest,
  ): Promise<SourceProposal>;
  listSourceProposals(workspaceSlug: string, projectId: string): Promise<SourceProposal[]>;
  decideSourceProposal(
    workspaceSlug: string,
    projectId: string,
    proposalId: string,
    decision: SourceProposalDecision,
    reason?: string,
    /** For a proposed approval: the revision of the source the reviewer read. */
    sourceRevision?: string,
  ): Promise<DecideSourceProposalResult>;

  /**
   * Settles a source text that a push and the server disagree about
   * (POST /:ws/:id/conflicts/:conflict/decide). When a text changed since the
   * reader read it, the refusal carries the entry as it reads now, which
   * `conflictRefusal` takes out of the error.
   */
  decideConflict(
    workspaceSlug: string,
    projectId: string,
    conflictId: string,
    answer: ConflictAnswer,
  ): Promise<DecideConflictResult>;

  /**
   * Promote a marked source entity to a real terms concept (RV-F piece 3).
   * Distinct from the term-candidate `/promote`: this creates a concept, which
   * fires concept.created and flows into the governed terminology re-check.
   */
  promoteEntityToConcept(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    entityKey: string,
    stream?: string,
  ): Promise<{ ok: boolean; concept: ConceptInfo }>;

  // Governance (#778): groups, deny rules, separation-of-duties, role overrides
  listGroups(workspaceSlug: string): Promise<Group[]>;
  createGroup(workspaceSlug: string, name: string, description?: string): Promise<Group>;
  deleteGroup(workspaceSlug: string, groupId: string): Promise<void>;
  listGroupMembers(workspaceSlug: string, groupId: string): Promise<string[]>;
  addGroupMember(workspaceSlug: string, groupId: string, userId: string): Promise<void>;
  removeGroupMember(workspaceSlug: string, groupId: string, userId: string): Promise<void>;
  listGroupBindings(workspaceSlug: string, groupId: string): Promise<GroupRoleBinding[]>;
  addGroupBinding(
    workspaceSlug: string,
    groupId: string,
    projectId: string,
    roleId: string,
    languages?: string[],
  ): Promise<GroupRoleBinding>;
  removeGroupBinding(workspaceSlug: string, groupId: string, bindingId: string): Promise<void>;
  listDenyRules(workspaceSlug: string): Promise<DenyRule[]>;
  createDenyRule(workspaceSlug: string, rule: DenyRuleInput): Promise<DenyRule>;
  deleteDenyRule(workspaceSlug: string, ruleId: string): Promise<void>;
  getSoDMode(workspaceSlug: string): Promise<{ mode: SoDMode }>;
  setSoDMode(workspaceSlug: string, mode: SoDMode): Promise<void>;
  listRoleOverrides(workspaceSlug: string): Promise<Record<string, string[]>>;
  setRoleOverride(workspaceSlug: string, role: string, permissions: string[]): Promise<void>;
  demoteVoiceRule(workspaceSlug: string, profileId: string, term: string): Promise<void>;

  // Checks
  runCheck(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    locale: string,
    stream?: string,
  ): Promise<CheckIssue[]>;
  runFileCheck(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    locale: string,
    stream?: string,
  ): Promise<FileCheckResult[]>;

  // Preview

  /** The document as its format renders it, in its own language. */
  renderDocumentPreview(
    workspaceSlug: string,
    projectId: string,
    fileName: string,
    stream?: string,
  ): Promise<string>;
  renderBlockHTML(
    workspaceSlug: string,
    projectId: string,
    blockId: string,
    targetLocale: string,
    stream?: string,
  ): Promise<string>;

  // Content Memory
  getMemoryEntries(
    workspaceSlug: string,
    query: string,
    sourceLocale: string,
    targetLocale: string,
    offset: number,
    limit: number,
  ): Promise<MemorySearchResult>;
  getMemoryCount(workspaceSlug: string): Promise<number>;
  addMemoryEntry(
    workspaceSlug: string,
    source: string,
    target: string,
    sourceLocale: string,
    targetLocale: string,
  ): Promise<MemoryEntryInfo>;
  updateMemoryEntry(workspaceSlug: string, req: MemoryUpdateRequest): Promise<void>;
  /** Deletes an entry at the revision the caller read; the server refuses a stale one. */
  deleteMemoryEntry(workspaceSlug: string, entryId: string, baseRevision: string): Promise<void>;
  /**
   * Delete a selection of content-memory entries in one request. Each id gets
   * its own result, so a missing entry does not strand the rest of the
   * selection. At most 500 ids.
   */
  /** Deletes entries, each at the revision the caller read (revisions, by id). */
  bulkDeleteMemoryEntries(
    workspaceSlug: string,
    entryIds: string[],
    revisions: Record<string, string>,
  ): Promise<BulkDeleteResult>;

  // Terminology
  getTerms(
    workspaceSlug: string,
    query: string,
    sourceLocale: string,
    targetLocale: string,
    offset: number,
    limit: number,
  ): Promise<TermSearchResult>;
  getTermCount(workspaceSlug: string): Promise<number>;
  addConcept(workspaceSlug: string, req: AddConceptRequest): Promise<ConceptInfo>;
  /**
   * Saves the fields that changed. It is refused with `both_changed` when one of
   * them no longer holds what the change started from. The answer is the concept
   * as it stands after the save, or null when the save waits for approval.
   */
  updateConcept(
    workspaceSlug: string,
    conceptId: string,
    save: FieldSave,
  ): Promise<ConceptInfo | null>;
  /** Make a concept limited to some projects apply in every project of the workspace. */
  widenConcept?(workspaceSlug: string, conceptId: string): Promise<void>;
  deleteConcept(workspaceSlug: string, conceptId: string): Promise<void>;
  /**
   * Reject concept deletion with status 409 and a GovernedRefusal envelope.
   * Use governedRefusal to offer a change-set workflow for the entire batch.
   */
  bulkDeleteConcepts(workspaceSlug: string, conceptIds: string[]): Promise<never>;
  importTermsCSV(
    workspaceSlug: string,
    csvContent: string,
    sourceLocale: string,
    targetLocale: string,
    domain: string,
    hasHeader: boolean,
  ): Promise<number>;
  importTermsJSON(workspaceSlug: string, jsonContent: string): Promise<number>;
  exportTermsJSON(workspaceSlug: string, name: string): Promise<string>;

  // Providers
  listProviderConfigs(workspaceSlug: string): Promise<ProviderConfig[]>;
  saveProviderConfig(workspaceSlug: string, cfg: ProviderConfigWithKey): Promise<ProviderConfig>;
  deleteProviderConfig(workspaceSlug: string, id: string): Promise<void>;
  testProviderConfig(workspaceSlug: string, cfg: ProviderConfigWithKey): Promise<void>;

  // Automations
  listAutomationRules(workspaceSlug: string, projectId: string): Promise<AutomationRule[]>;
  createAutomationRule(
    workspaceSlug: string,
    projectId: string,
    data: SaveAutomationRuleRequest,
  ): Promise<AutomationRule>;
  updateAutomationRule(
    workspaceSlug: string,
    projectId: string,
    ruleId: string,
    data: SaveAutomationRuleRequest,
  ): Promise<AutomationRule>;
  deleteAutomationRule(workspaceSlug: string, projectId: string, ruleId: string): Promise<void>;
  /** Sets whether a rule is enabled and returns the rule. */
  toggleAutomationRule(
    workspaceSlug: string,
    projectId: string,
    ruleId: string,
    enabled: boolean,
  ): Promise<AutomationRule>;
  listAutomationEvents(workspaceSlug: string, projectId: string): Promise<AutomationEvent[]>;
  /**
   * One page of a project's automation execution history, newest first. Page
   * on with the returned `next_cursor`; its absence means the last page.
   */
  listAutomationHistory(
    workspaceSlug: string,
    projectId: string,
    opts?: { limit?: number; cursor?: string },
  ): Promise<AutomationHistoryPage>;

  // Automation Runs (Bowrain AD-013)
  listAutomationRuns(
    workspaceSlug: string,
    projectId: string,
    status?: string,
    limit?: number,
  ): Promise<AutomationRun[]>;
  getAutomationRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<{ run: AutomationRun; steps: AutomationStep[] }>;
  listStepLogs(
    workspaceSlug: string,
    projectId: string,
    runId: string,
    stepId: string,
    limit?: number,
  ): Promise<AutomationLogEntry[]>;
  cancelAutomationRun(workspaceSlug: string, projectId: string, runId: string): Promise<void>;

  // Flow definitions (Bowrain AD-013): server-side, project-scoped pipeline
  // graphs that automation run_flow actions reference. Built-in flows are
  // merged into the listing; project flows are persisted server-side.
  listFlowDefinitions(workspaceSlug: string, projectId: string): Promise<FlowDefinitionInfo[]>;
  getFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    flowId: string,
  ): Promise<FlowDefinitionInfo>;
  createFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    def: FlowDefinitionInfo,
  ): Promise<FlowDefinitionInfo>;
  updateFlowDefinition(
    workspaceSlug: string,
    projectId: string,
    flowId: string,
    def: FlowDefinitionInfo,
  ): Promise<FlowDefinitionInfo>;
  deleteFlowDefinition(workspaceSlug: string, projectId: string, flowId: string): Promise<void>;

  // Notifications
  listNotifications(
    workspaceSlug: string,
    limit?: number,
    unreadOnly?: boolean,
  ): Promise<{ notifications: NotificationInfo[]; unread_count: number }>;
  markNotificationRead(workspaceSlug: string, id: string): Promise<void>;
  markAllNotificationsRead(workspaceSlug: string): Promise<void>;
  deleteNotification(workspaceSlug: string, id: string): Promise<void>;

  // Digest settings
  getDigestSettings(workspaceSlug: string): Promise<DigestSettingsDTO>;
  updateDigestSettings(
    workspaceSlug: string,
    settings: DigestSettingsDTO,
  ): Promise<DigestSettingsDTO>;

  // Entity annotations. An entity is marked, changed and removed by a change
  // set (applyChanges); promoting one to a term candidate is its own action.
  promoteEntity(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    blockId: string,
    entityKey: string,
  ): Promise<void>;

  // Voice
  listVoiceProfiles(workspaceSlug: string): Promise<VoiceProfile[]>;
  getVoiceProfile(workspaceSlug: string, profileId: string): Promise<VoiceProfile>;
  /** Answers null for a profile that stands as a suggestion. */
  createVoiceProfile(
    workspaceSlug: string,
    data: CreateVoiceProfileRequest,
  ): Promise<VoiceProfile | null>;
  /** updateConcept for a voice profile. A renamed one answers with its new id. */
  updateVoiceProfile(
    workspaceSlug: string,
    profileId: string,
    save: FieldSave,
  ): Promise<VoiceProfile | null>;
  /**
   * Deletes a profile at the revision the caller read; the server refuses a stale
   * one. Answers false where the deletion stands as a suggestion.
   */
  deleteVoiceProfile(
    workspaceSlug: string,
    profileId: string,
    baseRevision: string,
  ): Promise<boolean>;
  getVoiceSummary(workspaceSlug: string, projectId: string, stream?: string): Promise<VoiceSummary>;
  getVoiceTrends(workspaceSlug: string, projectId: string, stream?: string): Promise<ScoreTrend[]>;
  /**
   * Workspace-wide voice compliance rollup: one row per project (effective
   * profile, latest score, per-dimension breakdown, trend, drift, last
   * activity), as last recorded. Paginated for large workspaces.
   */
  getVoiceRollup(workspaceSlug: string, opts?: VoiceRollupOptions): Promise<VoiceRollup>;
  // Correction-learning loop (AD-019)
  /**
   * Record a reviewer's in-place correction (original → corrected) against the
   * bound voice profile. Feeds the correction-learning loop: repeated
   * corrections surface as candidate rules and, past the profile's threshold,
   * are proposed for review. `ref` is the stream (defaults server-side).
   */
  recordVoiceCorrection(
    workspaceSlug: string,
    projectId: string,
    req: VoiceCorrectionRequest,
    stream?: string,
  ): Promise<VoiceCorrectionResult>;
  promoteVoiceRule(
    workspaceSlug: string,
    profileId: string,
    rule: { term: string; replacement?: string; correction_count?: number },
  ): Promise<{ promoted: boolean }>;
  rejectVoiceRule(
    workspaceSlug: string,
    profileId: string,
    rule: { term: string; replacement?: string },
  ): Promise<void>;
  getVoiceDrift(
    workspaceSlug: string,
    projectId: string,
    opts?: { stream?: string; recentDays?: number; minScore?: number; dropPoints?: number },
  ): Promise<DriftResult>;
  /**
   * The workspace's governance profiles: every point its content occupies in
   * the context space, with the voice and collections at each. Derived
   * server-side from what pushes declared; nothing here is separately stored.
   */
  listContextProfiles(workspaceSlug: string): Promise<ContextProfilesResponse>;

  /**
   * The workspace's channel-slug equivalence proposals: the pairs two projects
   * spell differently that look like one channel. An omitted status returns
   * every one, judged and unjudged alike.
   */
  listChannelProposals(
    workspaceSlug: string,
    status?: ChannelProposalStatus,
  ): Promise<ChannelAliasProposalsResponse>;
  /**
   * Settles one proposal. Accepting records that the two spellings name one
   * channel; dismissing records that they do not, and stops the next push's
   * re-sighting from raising the pair again. Neither rewrites a project's slug:
   * a recipe resolves its own coordinates, offline.
   */
  judgeChannelProposal(
    workspaceSlug: string,
    judgement: ChannelAliasJudgement,
  ): Promise<ChannelAliasProposal>;

  /** createVoiceProfile from a starter pack. */
  createProfileFromStarter(
    workspaceSlug: string,
    pack: string,
    name?: string,
  ): Promise<VoiceProfile | null>;

  // Context scan (AI brand onboarding, epic 016). A scan drafts a voice
  // profile + candidate terms from pasted text, fetched pages, uploaded files,
  // and repo docs; the draft is reviewed and approved by a human via the
  // ordinary createVoiceProfile/createConcept surface.
  uploadContextScanSources(workspaceSlug: string, files: File[]): Promise<ContextScanUploadResult>;
  startContextScan(workspaceSlug: string, req: ContextScanRequest): Promise<{ job_id: string }>;
  getContextScan(workspaceSlug: string, jobId: string): Promise<ContextScanJob>;
  /**
   * Apply a reviewed scan: store the edited profile and create the approved
   * terms, in one transaction. Terms land at status "proposed" and only where
   * no concept already carries them in that locale, so a retry after a
   * partially applied approval is safe.
   */
  approveContextScan(
    workspaceSlug: string,
    scanId: string,
    req: ContextScanApproveRequest,
  ): Promise<ContextScanApproveResult>;
  /** Stateless deterministic check of sample text against an in-progress draft. */
  checkVoiceDraft(
    workspaceSlug: string,
    profile: VoiceProfile,
    text: string,
  ): Promise<ContextScanCheckResult>;

  /**
   * Record an approved axis as a pending recipe change for kapi pull.
   * The coordinate takes effect after the recipe is updated and content is pushed.
   *
   * Returns 409 when a structural axis lacks a collection or a required companion
   * coordinate. Display the server's reviewer-facing error message.
   */
  approveAxis(
    workspaceSlug: string,
    projectId: string,
    req: ApproveAxisRequest,
  ): Promise<PendingRecipeChange>;

  // Audit log
  listWorkspaceAuditLog(workspaceSlug: string, query?: AuditQuery): Promise<AuditEntry[]>;
  verifyWorkspaceAuditChain(workspaceSlug: string): Promise<AuditChainVerification>;

  // Activities (Bowrain AD-014)
  /**
   * One page of what changed in the projects the caller may view, or in the one
   * `query.project` names, newest first (GET /:ws/feed).
   */
  listFeed(workspaceSlug: string, query?: FeedQuery): Promise<FeedPage>;
  /**
   * A page of the translations behind a number of a feed entry about a decision,
   * in the projects the caller may view or in the named one
   * (GET /:ws/feed/:entry/led-to).
   */
  getFeedLedTo(
    workspaceSlug: string,
    entryId: string,
    query: { show: FeedLedShow; project?: string; limit?: number; offset?: number },
  ): Promise<FeedLedToPage>;
  /**
   * Where AI drafting stands still and why, in the projects the caller may view
   * or in the named one (GET /:ws/drafting).
   */
  listStoppedDrafting(
    workspaceSlug: string,
    scope?: { project?: string; stream?: string },
  ): Promise<StoppedDrafting[]>;

  // Convergence runs (server-side `kapi up`): Bowrain AD-022
  /**
   * A stream's state (its owed work, languages and recent views); null from a
   * server that predates stream state.
   */
  getConvergenceStream(
    workspaceSlug: string,
    projectId: string,
    stream: string,
  ): Promise<ConvergenceStream | null>;
  getConvergenceRun(
    workspaceSlug: string,
    projectId: string,
    runId: string,
  ): Promise<ConvergenceRun>;
  startConvergenceRun(
    workspaceSlug: string,
    projectId: string,
    opts?: {
      trigger?: string;
      locales?: string[];
      /** The stream to converge; the server converges main when it is omitted. */
      stream?: string;
      confirmed?: boolean;
    },
  ): Promise<ConvergenceRun>;
  cancelConvergenceRun(workspaceSlug: string, projectId: string, runId: string): Promise<void>;
  /**
   * Send the stream's work that needs a person back to drafting: every item
   * and language, or those named. A row a person has translated in since is
   * kept. Needs manage-project permission.
   */
  tryNeedsPersonAgain(
    workspaceSlug: string,
    projectId: string,
    stream: string,
    opts?: { locale?: string; items?: string[] },
  ): Promise<TryAgainResult>;
  /**
   * Check the stream's translations again in one language, or every
   * language, and draft again the ones a model wrote that fail the checks.
   * A translation a person wrote is kept. Needs manage-project permission.
   */
  recheckStream(
    workspaceSlug: string,
    projectId: string,
    stream: string,
    opts?: { locale?: string },
  ): Promise<RecheckResult>;
  /**
   * The project's AI translations made with an older prompt, with what
   * translating them again costs.
   */
  getOlderPrompt(workspaceSlug: string, projectId: string): Promise<OlderPrompt>;
  /**
   * Keep the project's AI translations made with an older prompt: each is
   * marked as made with the current one. Needs manage-project permission.
   */
  keepOlderPrompt(workspaceSlug: string, projectId: string): Promise<OlderPromptDecision>;
  /**
   * Translate again the project's AI translations made with an older prompt.
   * A translation a person wrote is kept. The stream given starts a run.
   * Needs manage-project permission.
   */
  retranslateOlderPrompt(
    workspaceSlug: string,
    projectId: string,
    stream: string,
  ): Promise<OlderPromptDecision>;
  /**
   * The provider-free pre-flight estimate for the next run of one stream of a
   * project (main when `stream` is omitted, as for a started run): source
   * readiness first, then per-locale content memory/AI work and credit cost
   * for the ready source, then the workspace balance. Starts no run. It returns
   * the counts the server has stored, which can be `stale`, and none before the
   * first count (no `counted_at`).
   */
  estimateConvergence(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ConvergenceEstimate>;
  /**
   * Starts a count for the estimate of a stream, unless its counts are current,
   * and returns what `estimateConvergence` returns. The new counts are there
   * when the estimate is no longer `counting`.
   */
  countConvergenceEstimate(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ConvergenceEstimate>;

  // Notification preferences (Bowrain AD-014)
  getNotificationPreferences(
    workspaceSlug: string,
  ): Promise<{ preferences: NotificationPreference[] }>;
  updateNotificationPreferences(
    workspaceSlug: string,
    preferences: NotificationPreferenceChange[],
  ): Promise<{ preferences: NotificationPreference[] }>;

  // Billing
  billingGetOverview(workspaceSlug: string): Promise<BillingOverview>;
  billingGetUsage(workspaceSlug: string): Promise<BillingUsageBreakdown>;
  billingGetModelUsage(
    workspaceSlug: string,
    from?: string,
    to?: string,
  ): Promise<ModelUsageResponse>;
  /** The plans this deployment can actually sell, and whether the credit pack is buyable. */
  billingGetPlans(workspaceSlug: string): Promise<BillingPlansResponse>;
  /**
   * Start a subscription checkout. The client names a PLAN, never a price: the
   * server resolves the price, so a client can neither invent one nor pick a
   * cheaper one. `seats` applies to per-seat plans and defaults to the
   * number of editors in the workspace. `startNow` is the person's request for a start
   * before the days for a withdrawal are over, which the server needs for each purchase.
   */
  billingCreateCheckout(
    workspaceSlug: string,
    plan: BillingPlan,
    successUrl: string,
    cancelUrl: string,
    seats: number | undefined,
    startNow: boolean,
  ): Promise<{ url: string }>;
  /** Buy one credit pack (a one-time payment; the size and price live server-side). */
  billingBuyCredits(
    workspaceSlug: string,
    successUrl: string,
    cancelUrl: string,
    startNow: boolean,
  ): Promise<{ url: string }>;
  billingCreatePortal(workspaceSlug: string, returnUrl: string): Promise<{ url: string }>;
  /** The paid plan, the next payment and the card. The owner only, like the calls below. */
  billingGetAccount(workspaceSlug: string): Promise<BillingAccount>;
  /** The newest invoices. */
  billingGetInvoices(workspaceSlug: string): Promise<BillingInvoice[]>;
  /** The purchases from which the owner can withdraw, from the newest. */
  billingGetPurchases(workspaceSlug: string): Promise<Purchase[]>;
  /** Withdraws from a purchase: it ends, and the customer gets its `amount` back. */
  billingWithdraw(workspaceSlug: string, purchaseId: string): Promise<WithdrawalStatus>;
  /** The workspace's editors and its seats. Each member may read it. */
  billingGetEditors(workspaceSlug: string): Promise<EditorSeats>;
  /** What a plan with its seats costs, and when it starts. Nothing changes. */
  billingPreviewChange(workspaceSlug: string, choice: PlanChoice): Promise<PlanChangePreview>;
  /** Makes the change that a preview showed. */
  billingChangePlan(
    workspaceSlug: string,
    confirmed: PlanChangePreview,
    startNow: boolean,
  ): Promise<PaymentOutcome>;
  /** Ends the plan at the end of the paid period. */
  billingCancelPlan(workspaceSlug: string): Promise<PaymentOutcome>;
  /** Undoes a cancellation and a change that has not started. */
  billingKeepPlan(workspaceSlug: string): Promise<PaymentOutcome>;
  /** Pays the open invoice with the workspace's card. */
  billingPayInvoice(workspaceSlug: string): Promise<PaymentOutcome>;
  /** Opens a payment form of Stripe for the page. */
  billingOpenPayment(
    workspaceSlug: string,
    request: PaymentFormRequest,
    returnUrl: string,
    startNow: boolean,
    look?: FormLook,
  ): Promise<PaymentForm>;
  /** Applies a payment form that the person completed. */
  billingFinishPayment(workspaceSlug: string, id: string): Promise<PaymentOutcome>;
  billingGetLedger(
    workspaceSlug: string,
    from?: string,
    to?: string,
    opts?: { limit?: number; offset?: number; operation?: string },
  ): Promise<CreditLedgerEntry[]>;
  /**
   * One page of the credit ledger with the window's totals beside it:
   * `usage_by_operation` is summed over the whole window, so the breakdown
   * stays correct however small the page is.
   */
  billingGetLedgerPage(workspaceSlug: string, query?: CreditLedgerQuery): Promise<CreditLedgerPage>;

  // Brand knowledge graph: Concepts (AD-021)
  // The concept routes share /api/v1/{ws}/concepts with the Terminology block
  // above; these add the graph/governance surface that hangs off a concept.
  // listConcepts/getConcept/createConcept return the same ConceptInfo /
  // TermSearchResult shapes as the Terminology methods; ordinary concept edits
  // reuse updateConcept/deleteConcept above.
  listConcepts(workspaceSlug: string, params?: ListConceptsParams): Promise<TermSearchResult>;
  /**
   * The workspace vocabulary counted by term lifecycle status. A concept
   * counts under every status one of its terms carries, so the buckets overlap
   * and do not sum to the total.
   */
  getConceptStatusCounts(workspaceSlug: string): Promise<ConceptStatusCounts>;
  /** Per-locale concept coverage over the workspace, most complete first. */
  getConceptLocaleCoverage(workspaceSlug: string): Promise<LocaleCoverageReport>;
  getConcept(workspaceSlug: string, conceptId: string): Promise<ConceptInfo>;
  createConcept(workspaceSlug: string, req: AddConceptRequest): Promise<ConceptInfo>;
  getConceptStory(workspaceSlug: string, conceptId: string): Promise<ConceptStory>;
  listConceptRelations(
    workspaceSlug: string,
    conceptId: string,
    scope?: RelationScope,
  ): Promise<ConceptRelation[]>;
  addConceptRelation(
    workspaceSlug: string,
    conceptId: string,
    req: AddConceptRelationRequest,
  ): Promise<ConceptRelation>;
  deleteConceptRelation(
    workspaceSlug: string,
    conceptId: string,
    relationId: string,
  ): Promise<void>;
  getConceptBlastRadius(workspaceSlug: string, conceptId: string): Promise<ConceptUsage>;
  /**
   * Find projects associated with a concept through the workspace context graph.
   * Use getConceptBlastRadius to evaluate a proposal against stored block text.
   */
  getConceptProjects(
    workspaceSlug: string,
    conceptId: string,
    query?: ConceptProjectsQuery,
  ): Promise<ConceptProjects>;
  /**
   * What one node of a project's context graph links to, one shelf per
   * relation (GET /:ws/:id/context/neighbours). `node` is written `kind:id`.
   */
  getContextNeighbours?(
    workspaceSlug: string,
    projectId: string,
    node: string,
    query?: { stream?: string; relation?: string; limit?: number; offset?: number },
  ): Promise<NeighboursAnswer>;
  /** The blocks like one block, strongest first (GET /:ws/:id/context/similar). */
  getContextSimilar?(
    workspaceSlug: string,
    projectId: string,
    block: string,
    mode: SimilarMode,
    query?: { stream?: string; limit?: number },
  ): Promise<SimilarAnswer>;
  /**
   * The project's content on its points, one point laid out by document or
   * kind, or a slice of its files grouped by an axis within filters
   * (GET /:ws/:id/context/map). `groupBy` or `where` asks for a slice.
   */
  getContextMap?(
    workspaceSlug: string,
    projectId: string,
    query?: {
      stream?: string;
      point?: string;
      by?: "document" | "kind";
      groupBy?: string;
      where?: AxisFilter[];
    },
  ): Promise<MapSummary>;
  /**
   * The project laid out by one kind of node, within the map's filters: terms,
   * voice profiles, people or a time strip (GET /:ws/:id/context/lens).
   */
  getContextLens?(
    workspaceSlug: string,
    projectId: string,
    query: LensQuery & { stream?: string },
  ): Promise<LensSummary>;
  /** How governance resolved for a block or a file (GET /:ws/:id/context/explain). */
  getContextExplain?(
    workspaceSlug: string,
    projectId: string,
    subject: { block: string } | { path: string },
    query?: { stream?: string },
  ): Promise<ExplainAnswer>;
  /**
   * The context a decision was made in, beside the context now
   * (GET /:ws/:id/context/decision). `decision` is `document|unit|variant`.
   */
  getContextDecision?(
    workspaceSlug: string,
    projectId: string,
    decision: string,
    query?: { stream?: string; limit?: number },
  ): Promise<DecisionContextAnswer>;
  /** What a proposed governance change would do (GET /:ws/:id/context/impact). */
  getContextImpact?(
    workspaceSlug: string,
    projectId: string,
    change: ImpactChange,
    query?: { stream?: string },
  ): Promise<ImpactAnswer>;
  /**
   * Draft one block again into one language, under the governance in force
   * now (POST /:ws/:id/context/redraft). Answers with the queued job.
   */
  redraftBlock?(
    workspaceSlug: string,
    projectId: string,
    req: RedraftRequest,
    query?: { stream?: string },
  ): Promise<RedraftResult>;
  /** The project's pinned collections, every one shared with the team (GET /:ws/:id/context/pinned). */
  listPinned?(workspaceSlug: string, projectId: string): Promise<PinnedCollection[]>;
  createPinned?(
    workspaceSlug: string,
    projectId: string,
    input: CreatePinnedInput,
  ): Promise<PinnedCollection>;
  renamePinned?(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    input: RenamePinnedInput,
  ): Promise<PinnedCollection>;
  deletePinned?(workspaceSlug: string, projectId: string, collectionId: string): Promise<void>;
  pinItems?(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    items: PinnedItemInput[],
  ): Promise<PinnedCollection>;
  /**
   * A pinned collection as a review batch: its block set and what waits in
   * each language the caller may review (GET /:ws/:id/context/pinned/:cid/review).
   */
  getPinnedReview?(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
  ): Promise<PinnedReview>;
  /** Unpins nodes named `kind:id`. */
  unpinItems?(
    workspaceSlug: string,
    projectId: string,
    collectionId: string,
    refs: string[],
  ): Promise<PinnedCollection>;
  /** A page of the nodes one feed entry affected (GET /:ws/:id/feed/:entry/touched). */
  getFeedTouched?(
    workspaceSlug: string,
    projectId: string,
    entryId: string,
    query?: { limit?: number; offset?: number },
  ): Promise<FeedTouched>;
  listObservations(workspaceSlug: string, conceptId: string): Promise<Observation[]>;
  addObservation(
    workspaceSlug: string,
    conceptId: string,
    req: AddObservationRequest,
  ): Promise<Observation>;
  deleteObservation(workspaceSlug: string, conceptId: string, observationId: string): Promise<void>;
  listConceptComments(workspaceSlug: string, conceptId: string): Promise<Comment[]>;
  addConceptComment(
    workspaceSlug: string,
    conceptId: string,
    req: AddCommentRequest,
  ): Promise<Comment>;
  resolveConceptComment(
    workspaceSlug: string,
    conceptId: string,
    commentId: string,
    resolved?: boolean,
  ): Promise<void>;
  deleteConceptComment(workspaceSlug: string, conceptId: string, commentId: string): Promise<void>;

  // Brand knowledge graph: Markets (AD-021)
  listMarkets(workspaceSlug: string): Promise<Market[]>;
  createMarket(workspaceSlug: string, req: MarketRequest): Promise<Market>;
  updateMarket(workspaceSlug: string, marketId: string, req: MarketRequest): Promise<Market>;
  /** Deletes a market at the revision the caller read; the server refuses a stale one. */
  deleteMarket(workspaceSlug: string, marketId: string, baseRevision: string): Promise<void>;

  // Brand knowledge graph: Change-sets (AD-021)
  /** Change-set headers, each carrying `ops_count`. */
  listChangesets(workspaceSlug: string, status?: ChangeSetStatus): Promise<ChangeSet[]>;
  getChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSetDetail>;
  createChangeset(workspaceSlug: string, req: CreateChangeSetRequest): Promise<ChangeSet>;
  patchChangeset(
    workspaceSlug: string,
    changesetId: string,
    req: UpdateChangeSetRequest,
  ): Promise<ChangeSet>;
  appendChangesetOp(
    workspaceSlug: string,
    changesetId: string,
    req: AddChangeSetOpRequest,
  ): Promise<ChangeSetOp>;
  removeChangesetOp(workspaceSlug: string, changesetId: string, seq: number): Promise<void>;
  submitChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSet>;
  approveChangeset(
    workspaceSlug: string,
    changesetId: string,
    req?: ReviewRequest,
  ): Promise<ChangeSet>;
  rejectChangeset(
    workspaceSlug: string,
    changesetId: string,
    req?: ReviewRequest,
  ): Promise<ChangeSet>;
  mergeChangeset(workspaceSlug: string, changesetId: string): Promise<MergeResult>;
  abandonChangeset(workspaceSlug: string, changesetId: string): Promise<ChangeSet>;
  /**
   * Walk the blast radius now, ignoring any stored summary. Nothing is
   * persisted; the walk has a server-side time budget and reports `partial`
   * when it runs out.
   */
  refreshChangesetBlastRadius(workspaceSlug: string, changesetId: string): Promise<ChangeSetImpact>;

  // The project screens: the Reader and Decide over one stream.
  /**
   * One item as the Reader draws it (GET /:ws/:id/reader/:ref?item=), with the
   * rules for text in `language`, the source language when absent.
   */
  getReaderFile(
    workspaceSlug: string,
    projectId: string,
    itemName: string,
    stream?: string,
    language?: string,
  ): Promise<ReaderFile>;
  /**
   * Every question waiting for a decision (GET /:ws/:id/rules/:ref/decide). The
   * counts read every text of the stream; without them the answer is there at
   * once, its questions marked uncounted.
   */
  getDecideView(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
    options?: { counts?: boolean; signal?: AbortSignal },
  ): Promise<RulesDecideView>;
  /**
   * What a keep does that its question does not state (POST
   * /:ws/:id/rules/:ref/decide/consequence). The forms are content, so they go
   * in the body and never in the URL, which is logged.
   */
  getDecideConsequence(
    workspaceSlug: string,
    projectId: string,
    asked: KeepAsked,
    stream?: string,
  ): Promise<RuleConsequence>;
  /**
   * One place in its document (POST
   * /:ws/projects/:id/streams/:stream/passages/read). A place that is not
   * there is an ApiError whose body holds the refusal; useStreamPassages in
   * the app reads it.
   */
  readPassage(
    workspaceSlug: string,
    projectId: string,
    request: PassageRequest,
    stream?: string,
  ): Promise<Passage>;
  /**
   * Read texts of a document in every language they are written in
   * (POST /:ws/projects/:id/streams/:stream/changes/read).
   */
  readTexts(
    workspaceSlug: string,
    projectId: string,
    request: ReadRequest,
    stream?: string,
  ): Promise<ReadPage>;
  /**
   * A page of a project's documents, with where each one's translations stand
   * (POST /:ws/projects/:id/streams/:stream/documents/read).
   */
  readDocuments(
    workspaceSlug: string,
    projectId: string,
    request: DocumentsRequest,
    stream?: string,
  ): Promise<DocumentsPage>;
  /** The languages the signed-in person reviews (GET /:ws/:id/review/languages). */
  getReviewLanguages(workspaceSlug: string, projectId: string): Promise<ReviewLanguagesInfo>;
  /** Chooses them (PUT /:ws/:id/review/languages). An empty list is none. */
  setReviewLanguages(
    workspaceSlug: string,
    projectId: string,
    followed: string[],
  ): Promise<ReviewLanguagesInfo>;
  /** Record one answer as the signed-in member (POST /:ws/:id/rules/:ref/decide). */
  decideRule(
    workspaceSlug: string,
    projectId: string,
    req: DecideRuleRequest,
    stream?: string,
  ): Promise<RuleDecideResult>;
  /** Assign a question to a member, or to no one (POST /:ws/:id/rules/:ref/assign). */
  assignSuggestion(
    workspaceSlug: string,
    projectId: string,
    id: string,
    userId: string | null,
    stream?: string,
  ): Promise<SuggestionAssignment>;
  /** The rules in force, newest first, with who kept each (GET /:ws/:id/rules/:ref/kept). */
  getKeptRules(workspaceSlug: string, projectId: string, stream?: string): Promise<KeptRule[]>;
  /** The members a question can be assigned to: those who decide here (GET /:ws/:id/rules/:ref/assignees). */
  getRuleAssignees(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ScreenMember[]>;
  /** Start the checks over every item of the stream as a job (POST /:ws/:id/map/:ref/check). */
  runProjectChecks(
    workspaceSlug: string,
    projectId: string,
    stream?: string,
  ): Promise<ProjectCheckStarted>;
  /** A job's state (GET /:ws/jobs/:id). */
  getJob(workspaceSlug: string, jobId: string): Promise<JobState>;

  // Utility
  getKnownLocales(): Promise<LocaleInfo[]>;
  listFormats(): Promise<FormatInfo[]>;
  listTools(): Promise<ToolInfo[]>;
  /**
   * A tool's option schema as the server's registry holds it, or null for a
   * tool without one. The flow editor renders a step's options through it.
   */
  getToolSchema(name: string): Promise<ComponentSchema | null>;
}
