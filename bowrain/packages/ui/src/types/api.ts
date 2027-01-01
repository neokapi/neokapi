// IOPort is defined once in the shared @neokapi/contract-types package (#817).
import type {
  Anchor,
  ChangeError,
  ChangeRef,
  IOPort,
  PassageAddress,
  ReviewContext as ReviewModel,
  Run,
  PassageCounts,
  PassageStanding,
  ValueChange,
} from "@neokapi/contract-types";
import type { FeedText } from "@neokapi/bowrain-client";
import type { FormOffer, QueueKind } from "@neokapi/project-screens";
import type { Validity } from "./brand-graph";
import type { CreateVoiceProfileRequest, VoiceFinding, VoiceProfile } from "../voice/types";
import {
  PREVIEW_KIND_STORYBOOK,
  type BlockStatusBucket,
  type EditorBlock,
  type EditorEntity,
  type EditorTermMatch,
  type PreviewHost,
  type TargetEntry,
  type TargetInfo,
  type TargetStatus,
} from "@neokapi/editor";
export type { IOPort };
// The block shapes the editor reads are defined once in @neokapi/editor; the
// REST payloads here are those shapes.
export type { BlockStatusBucket, TargetEntry, TargetInfo, TargetStatus };

/** User info from auth system */
export interface User {
  id: string;
  email: string;
  /** The name the person set; absent until they set one. */
  name?: string;
  /** GET /auth/me only: the name to show, the set name else the handle. */
  shown_name?: string;
  /** GET /auth/me only: the slug of the person's own personal workspace, absent
   * when they have none. They may be a member, or an owner, of somebody else's. */
  handle?: string;
  avatar_url: string;
  /** Set once the user has completed onboarding. Null/undefined = needs /welcome. */
  onboarded_at?: string | null;
  /** GET /auth/me only. Absent on a server that keeps no answer: an app then
   * sends no usage data and shows no question. */
  usage_data?: UsageData;
  /** GET /auth/me only. Absent on a server without terms of service. */
  terms?: Terms;
}

/** The terms of service that people accept for an account on this server. */
export interface Terms {
  url: string;
  privacy_url: string;
  /** Stands for the text of the terms. The server records it when somebody accepts them. */
  version: string;
  /** True for a person who accepted this version or an earlier one. */
  accepted: boolean;
}

/**
 * The person's answer to the question whether Bowrain may send data about how
 * they use it. It belongs to the account, so it counts in every browser, in the
 * desktop app and on the server.
 */
export interface UsageData {
  /** The answer, and null while there is none. */
  allowed: boolean | null;
  /** True when this sign-in may show the question. */
  ask: boolean;
  /** True when the server itself sends usage data. */
  server_sends: boolean;
}

/** Response from GET /api/v1/auth/me/onboarding. */
export interface OnboardingStatus {
  needs_onboarding: boolean;
  /** Email-derived suggestion to pre-fill the slug input. */
  suggested_slug?: string;
  email: string;
  display_name?: string;
}

/** Response from GET /api/v1/auth/check-slug. */
export interface SlugCheckResponse {
  available: boolean;
  /** "invalid" | "not_allowed" | "reserved" | "taken" when not available. */
  reason?: string;
}

/**
 * The caller's linked GitHub account. A member who manages a project and
 * linked their account turns AI drafting on in a pull request preview with
 * the `bowrain:draft` label.
 */
export interface GitHubAccount {
  /** False when this server cannot link GitHub accounts. */
  available: boolean;
  linked: boolean;
  login?: string;
  linked_at?: string;
}

/** What the account page shows beside the email address (GET /api/v1/auth/me/email). */
export interface EmailChange {
  /** False when this server cannot change the address. */
  available: boolean;
  /** A change that waits for the person to show that the new address is theirs. */
  pending?: {
    new_email: string;
    /** What the email to the new address has in it. */
    proof: "code" | "link";
    expires_at: string;
  };
}

/** The address after a change, with the code or with the mailed link. */
export interface EmailChangeConfirmResponse {
  status: string;
  /** Empty when Bowrain stores the new address only at the next sign-in. */
  new_email: string;
}

/**
 * Response from GET /api/v1/account/security — how self-service credential
 * management is surfaced for the configured identity provider.
 */
export interface AccountSecurity {
  /** True when passkeys are managed in-app (server-relayed WebAuthn ceremony). */
  in_app: boolean;
  /** External account-console URL when in_app is false (e.g. Keycloak). */
  account_url: string;
}

/** A registered WebAuthn credential (passkey). */
export interface Passkey {
  id: string;
  name: string;
  created_at?: string;
  transports?: string[];
  rp_id?: string;
}

/** Response from GET /api/v1/account/passkeys. */
export interface PasskeyListResponse {
  passkeys: Passkey[];
}

/**
 * Response from POST /api/v1/account/passkeys/register/start. `options` is the
 * opaque PublicKeyCredentialCreationOptions (JSON, base64url binary fields) to
 * hand to navigator.credentials.create(); `nonce` binds the finish call.
 */
export interface PasskeyRegisterStartResponse {
  options: unknown;
  nonce: string;
}

/** Body for POST /api/v1/account/passkeys/register/finish. */
export interface PasskeyRegisterFinishRequest {
  nonce: string;
  /** Opaque RegistrationResponseJSON from the browser's attestation. */
  attestation: unknown;
}

/** Active slug rename reservation (admin view). */
export interface SlugReservation {
  slug: string;
  workspace_id: string;
  reserved_until: string;
  created_at: string;
}

/** A project's public visibility; content delivery publishes only a public project. */
export type DashboardVisibility = "private" | "unlisted" | "public";

/** Workspace — top-level organizational unit */
export interface Workspace {
  id: string;
  name: string;
  slug: string;
  description: string;
  logo_url: string;
  type: "personal" | "team";
  languages?: string[];
  /**
   * Per-workspace platform AI model. Empty/absent means the platform default is
   * used. Honored only when the platform admin has enabled customer model choice
   * and the model is in the enabled set (see PublicPlatformConfig).
   */
  preferred_model?: string;
  role: string; // current user's role in the workspace
}

/** Membership — ties a user to a workspace */
/** The person behind a membership, as the member lists name them. */
export interface MemberUser {
  id: string;
  /** The name to show for the person, empty for an account that has none. */
  name: string;
}

export interface Membership {
  user_id: string;
  workspace_id: string;
  role: "owner" | "admin" | "member" | "viewer";
  /** When the person joined the workspace. */
  joined_at?: string;
  // Optional: a membership can reference a user record that is missing or not
  // populated (a former member, a system actor). Consumers resolve via user_id
  // when absent (see buildNameResolver).
  user?: MemberUser;
}

/** What a deletion of a workspace deletes. */
export interface WorkspaceDeletion {
  /** What the owner types to confirm. */
  name: string;
  /** The projects, with the archived ones. */
  projects: number;
  /** The members beside the reader. */
  other_members: number;
  /** Whether a subscription ends with it. */
  subscribed: boolean;
}

/** What a deletion of the reader's account deletes, and what blocks it. */
export interface AccountDeletion {
  /** What the person types to confirm. */
  email: string;
  workspaces: AccountWorkspace[];
  /** Whether the sign-in stays at the identity provider, which the server cannot change. */
  sign_in_stays: boolean;
  /** The page of the identity provider where the person can delete the sign-in. */
  account_url?: string;
}

/** What happens to a workspace when the account of a member is deleted. */
export interface AccountWorkspace {
  id: string;
  slug: string;
  name: string;
  /**
   * `left`: the others keep it. `deleted`: it goes with the account. `blocks`: the
   * person hands it over or deletes it first.
   */
  fate: "left" | "deleted" | "blocks";
  other_members: number;
  /** Whether a subscription ends with it. */
  subscribed: boolean;
  /** Whether the reader has an API token there, which stops working. */
  api_token: boolean;
}

/** The owner of a workspace after a hand-over, and the role of the former one. */
export interface HandOverResponse {
  owner: string;
  former_owner_role: Membership["role"];
}

/** API token (stored; no plaintext) */
export interface ApiToken {
  id: string;
  user_id: string;
  workspace_id: string;
  name: string;
  /**
   * The tool this token is for, when it is a tool token. The server records
   * work done under it as the tool's, issued by user_id (issued_by).
   * Absent on a personal token.
   */
  tool_name?: string;
  /** The member who issued a tool token. */
  issued_by?: string;
  /** Display name of the member the token belongs to, in a listing. */
  issuer_name?: string;
  token_prefix: string;
  scopes: string;
  last_used_at: string | null;
  expires_at: string | null;
  created_at: string;
}

/** API token creation response — includes the plaintext token (shown once) */
export interface CreateApiTokenResponse {
  id: string;
  name: string;
  tool_name?: string;
  /** The member who issued a tool token. */
  issued_by?: string;
  token_prefix: string;
  token: string;
  scopes: string;
  expires_at: string | null;
  created_at: string;
}

/** Workspace invite */
export interface Invite {
  id: string;
  workspace_id: string;
  code: string;
  email: string;
  role: "owner" | "admin" | "member" | "viewer";
  max_uses: number;
  use_count: number;
  created_by: string;
  expires_at: string;
  created_at: string;
}

/**
 * Redeemed invite details: the joined workspace and assigned role.
 * Workspace fields support confirmation and navigation. status is retained
 * for callers that only inspect the result status.
 */
export interface AcceptInviteResponse {
  status?: string;
  workspace_id: string;
  workspace_slug: string;
  workspace_name: string;
  role: string;
}

/** Claim project response */
export interface ClaimProjectResponse {
  project_id: string;
  workspace_slug: string;
}

/** Stream info */
export interface StreamInfo {
  name: string;
  parent: string;
  base_cursor: number;
  archived: boolean;
  locked?: boolean;
  locked_by?: string;
  locked_at?: string;
  description: string;
  created_at: string;
  created_by: string;
  /** Extensible metadata, e.g. the stream-level voice binding under `voice_profile_id`. */
  properties?: Record<string, string>;
  /** "overlay" on the preview of a change, which holds only the files the change alters. */
  kind?: "overlay";
}

/**
 * A text or a translation that reads differently in a stream and its parent
 * ("modified"), or that only the stream ("added") or only the parent has
 * ("removed"). Its place is in the parent for what the stream does not have, and
 * `was` is what the parent says.
 */
export interface StreamChange extends Omit<FeedText, "locale"> {
  change_type: "added" | "modified" | "removed";
  /** The language of a translation. Absent for the text itself. */
  locale?: string;
}

/** How a stream and its parent differ. The numbers count every change, and `changes` can be a part. */
export interface StreamDiffResult {
  stream_name: string;
  parent_name: string;
  added: number;
  modified: number;
  removed: number;
  changes: StreamChange[];
}

/** Stream merge result */
export interface StreamMergeResult {
  merged_blocks: number;
  added_blocks: number;
  modified_blocks: number;
  removed_blocks: number;
}

/** Create stream request */
export interface CreateStreamRequest {
  name: string;
  parent?: string;
  description?: string;
  /** Extensible metadata, e.g. `voice_profile_id` for the stream-level voice binding. */
  properties?: Record<string, string>;
}

/** Stream tag kind */
export type StreamTagKind = "merge" | "release" | "milestone" | "custom";

/** Stream tag — immutable marker pinned to a point in a stream's change log */
export interface StreamTag {
  id: string;
  project_id: string;
  stream: string;
  name: string;
  kind: StreamTagKind;
  cursor: number;
  metadata?: Record<string, string>;
  created_by: string;
  created_at: string;
}

/** Create stream tag request */
export interface CreateStreamTagRequest {
  name: string;
  kind?: StreamTagKind;
  metadata?: Record<string, string>;
}

/** Collection kind */
export type CollectionKind = "uploaded" | "connected";

/**
 * A collection's source of truth: "connected" (content synced from a connector,
 * so the source is read-only) or "managed" (UI-native — uploads/edits/deletes
 * allowed). The server folds the project-level source-connector signal into
 * this, so a collection in a connector-sourced project is "connected" even when
 * its own kind is "uploaded".
 */
export type CollectionOrigin = "connected" | "managed";

/** Collection info */
export interface CollectionInfo {
  id: string;
  project_id: string;
  name: string;
  kind: CollectionKind;
  item_label: string;
  is_default: boolean;
  stream?: string;
  connector_config?: Record<string, string>;
  /** connector_config keys whose values were redacted server-side (secrets). */
  connector_secret_keys?: string[];
  /** Source-of-truth classification (see CollectionOrigin). */
  origin?: CollectionOrigin;
  /** Whether the UI may mutate this collection's source (upload/add/delete). */
  editable?: boolean;
  /**
   * The collection's point in context space: axis → value, as the recipe
   * declares it (`product`, `channel`). Absent for a collection that sits at no
   * declared point.
   */
  coordinates?: Record<string, string>;
  /**
   * Where this collection's strings can be read in place: the component
   * explorer or running site the recipe declares. Absent when it declares none,
   * which is how the reviewer decides to offer document reading only.
   *
   * `kind` says how a view is FOUND within that host — a Storybook resolves an
   * item to a story through its published index — so a kind this client cannot
   * resolve offers no in-context reading rather than a guess.
   */
  preview?: CollectionPreview;
  item_count: number;
  created_at: string;
  updated_at: string;
}

/** Which documents of a project are asked for. */
export interface DocumentsRequest {
  /** A collection's id, "" for the documents in none, and absent for all of them. */
  collection?: string;
  /** Words of the path. */
  text?: string;
  /** The language counted first, and where a text of the document has to stand in it. */
  locale?: string;
  standing?: PassageStanding;
  limit?: number;
  offset?: number;
}

/** A page of a project's documents, by path. */
export interface DocumentsPage {
  documents: {
    name: string;
    path?: string;
    format?: string;
    collection_id?: string;
    texts: number;
    words: number;
    /** By each of `columns`. Absent for a document that is not translated. */
    languages?: Record<string, { untranslated: number; waiting: number; rejected: number }>;
  }[];
  total: number;
  /** The folder all of them are in, with its slash. */
  base?: string;
  /** The project's languages in the order they are shown, with what waits in each. */
  languages: { locale: string; waiting: number }[];
  columns: string[];
  /** How the texts of the documents stand in the language asked for. */
  counts?: PassageCounts;
}

/** The languages a person reviews in a project, and may review. */
export interface ReviewLanguagesInfo {
  followed: string[];
  /** The person has chosen them. */
  saved: boolean;
  allowed: string[];
}

/** A place a collection's strings can be seen in situ: the editor's `PreviewHost`. */
export type CollectionPreview = PreviewHost;

export { PREVIEW_KIND_STORYBOOK };

/** Create collection request */
export interface CreateCollectionRequest {
  name: string;
  kind: CollectionKind;
  item_label?: string;
  stream?: string;
  connector_config?: Record<string, string>;
}

/** Archived project info (from the bin) */
export interface ArchivedProject {
  id: string;
  name: string;
  default_source_language: string;
  target_languages: string[];
  target_language_mode?: string;
  workspace_id?: string;
  archived: boolean;
  archived_at?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Project type: which side owns the project's source content.
 *   - connected: content is connector-sourced (kapi push / GitHub App / git) —
 *     the source is read-only in Bowrain; review and configuration still apply.
 *   - managed: UI-native — Bowrain owns the source (uploads/edits/deletes ok).
 *   - hybrid: a mix of connected and managed collections.
 */
export type ProjectType = "connected" | "managed" | "hybrid";

/**
 * What new content starts, whether a push, an upload or a fetch brings it:
 * `on-push` a run that drafts it, `manual` nothing until somebody starts one.
 */
export type ConvergePolicy = "on-push" | "manual";

/** Project info */
export interface ProjectInfo {
  id: string;
  name: string;
  default_source_language: string;
  target_languages: string[];
  target_language_mode?: string;
  default_stream?: string;
  dashboard_visibility?: string;
  converge_policy?: ConvergePolicy;
  /**
   * Who holds the target languages and the converge policy (detail response
   * only): `recipe` once a push has brought the project's kapi.yaml, whose
   * next pull then writes a change made here into the file.
   */
  settings_owner?: "recipe" | "workspace";
  properties?: Record<string, string>;
  workspace_id?: string;
  path?: string;
  /**
   * Embedded per-item rows. The workspace projects LIST returns a summary
   * shape with this empty — cards and stats must read the aggregate fields
   * below. The single-project (detail) response still embeds the full array.
   */
  items?: ProjectItem[];
  collections?: CollectionInfo[];
  streams?: StreamInfo[];
  active_stream?: string;
  /**
   * Project-type rollup over the collections' origins (detail response only):
   * "connected" (all connector-sourced — read-only source), "managed"
   * (UI-native — editable), or "hybrid" (a mix). Absent on the summary list.
   */
  type?: ProjectType;
  /** Whether the UI may mutate the project's source (detail response only). */
  editable?: boolean;
  /** Server-computed aggregates (summary + detail): total files in the project. */
  item_count?: number;
  /** Server-computed aggregates: total blocks (incl. non-translatable). */
  block_count?: number;
  /** Server-computed aggregates: translatable source words. */
  word_count?: number;
  /** Server-computed aggregates: number of streams. */
  stream_count?: number;
  created_at: string;
  modified_at: string;
}

/**
 * How much of a project to read.
 *
 * `"summary"` asks for the project without its embedded item array: the name,
 * locales, properties, collections, streams and aggregates. Embedding the items
 * costs the server a block read per item, so a surface that needs none of them
 * asks for the summary and lets the dashboard endpoint serve the item list,
 * paged. `"full"` (the default) is the detail shape with `items` populated.
 */
export interface ProjectReadOptions {
  view?: "summary" | "full";
}

/** A file the server declined to import during an upload, and why. */
export interface SkippedFile {
  name: string;
  reason: string;
}

/**
 * A translation an upload carried that the project did not take: it kept the
 * approved translation it holds, for `reason`.
 */
export interface NotTakenTranslation {
  item: string;
  unit: string;
  locale: string;
  reason: string;
}

/**
 * Response of the upload endpoints: the refreshed project, the files that
 * were not imported (undetected format, unreadable, …), and the translations
 * the project kept its approved translation for. A missing/empty `skipped`
 * means every file was imported; a missing/empty `not_taken` means every
 * translation was taken.
 */
export interface UploadFilesResult extends ProjectInfo {
  skipped?: SkippedFile[];
  not_taken?: NotTakenTranslation[];
}

/** Item within a project */
export interface ProjectItem {
  id: string;
  name: string;
  format: string;
  /**
   * Source filename for a generated catalog, used for display.
   * name remains the item's identifier. Absent when the item is its own source.
   */
  source_path?: string;
  type: string;
  collection_id?: string;
  size: number;
  block_count: number;
  word_count: number;
}

/** Audit log entry */
export interface AuditEntry {
  id: number;
  chain_key: string;
  project_id: string;
  workspace_id: string;
  event_type: string;
  actor: string;
  source: string;
  resource_type?: string;
  resource_id?: string;
  effect?: string; // "allow" | "deny" for authorization decisions
  data: string; // JSON string
  before?: string; // JSON string (prior state)
  after?: string; // JSON string (new state)
  request_id?: string;
  ip?: string;
  user_agent?: string;
  causation_id?: string;
  prev_hash?: string;
  hash?: string;
  created_at: string;
  /**
   * The one text or document the entry is about, where it stands now. Absent
   * for an entry about several, and for one that is gone.
   */
  at?: AuditPlace;
  /** The people of the entry whose accounts were deleted, by id. */
  former?: string[];
}

/** Where the text of an audit entry stands. */
export interface AuditPlace {
  stream: string;
  doc: string;
  block?: string;
  edition?: string;
}

/** Audit log query parameters */
export interface AuditQuery {
  project?: string;
  type?: string;
  actor?: string;
  resource_type?: string;
  effect?: string;
  search?: string;
  limit?: number;
  offset?: number;
}

/** Block workflow status (ABAC). */
// Access control, not progress: who may edit, while the review ladder lives on
// the per-locale target. The server normalizes the retired draft/in_review.
export type BlockWorkflowStatus = "open" | "restricted" | "published";

/** Separation-of-duties mode for a workspace. */
export type SoDMode = "off" | "warn" | "block";

/** A team/group within a workspace. */
export interface Group {
  id: string;
  workspace_id: string;
  name: string;
  description: string;
  created_at: string;
  member_count?: number;
}

/** Binds a group to a project role. */
export interface GroupRoleBinding {
  id: string;
  group_id: string;
  workspace_id: string;
  project_id: string;
  role_id: string;
  languages: string[];
  created_at: string;
}

/** A negative-permission rule. */
export interface DenyRule {
  id: string;
  workspace_id: string;
  subject_type: "user" | "role" | "group";
  subject_id: string;
  project_id: string;
  denied_perms: number;
  reason: string;
  created_at: string;
}

/**
 * CallerPermissions is what the signed-in user may do on one project, as the
 * server resolved it: the permission names, and the languages the
 * language-scoped ones are bound to (empty means every language).
 */
export interface CallerPermissions {
  permissions: string[];
  languages: string[];
}

/** Why a workspace accepts no changes. Reading and exporting still work. */
export interface WorkspaceReadOnly {
  reason:
    | "trial_offered"
    | "trial_ended"
    | "subscription_ended"
    | "payment_failed"
    | "no_subscription"
    | "too_many_editors";
  /** What the owner can do, as the server writes it into a rejected change. */
  message: string;
  /** The editors and the paid seats of a workspace with too many editors. */
  editors?: number;
  seats?: number;
}

/** What the owner sees about the plan on every page (server planNotice). */
export interface WorkspacePlanNotice {
  /** The last moment of the trial. */
  trial_ends_at?: string;
  /** The last payment of the plan failed. */
  payment_failed?: boolean;
}

/** What the caller may do in a workspace (server WorkspacePermissionsResponse). */
export interface WorkspacePermissions extends CallerPermissions {
  /** Set while the workspace accepts no changes, whatever the permissions are. */
  read_only?: WorkspaceReadOnly;
  /** Set for the owner while the plan needs their attention. */
  plan_notice?: WorkspacePlanNotice;
  /** A change the caller makes to a voice profile stands as a suggestion. */
  suggests_voices: boolean;
}

/** Input for creating a deny rule. */
export interface DenyRuleInput {
  subject_type: "user" | "role" | "group";
  subject_id: string;
  project_id?: string;
  permissions: string[];
  reason?: string;
}

/** Options for restoring a stream to a past point. */
export interface RestorePointOptions {
  to_version?: string;
  to_cursor?: number;
  to_time?: string;
  stream?: string;
}

/** Result of verifying the tamper-evidence of an audit chain */
export interface AuditChainVerification {
  chain_key: string;
  rows: number;
  valid: boolean;
  broken_at?: number;
  broken_msg?: string;
}

/** Server config response */
export interface ConfigResponse {
  mode: "standalone" | "server";
  version: string;
  commit: string;
  build_date: string;
  /**
   * Deployment-level capabilities the app gates UI on. `context_scan` is true
   * only when the server runs the brand-scan job system (PostgreSQL store +
   * queue); without it the hosted-scan entry points are hidden. `email` is false
   * when the server sends no emails, and an older server does not say.
   */
  features?: { context_scan?: boolean; email?: boolean };
  /**
   * AI providers a workspace admin can configure with credentials, sourced from
   * the framework provider registry (GET /api/v1/info) so the settings UI never
   * re-declares the Go provider constants.
   */
  provider_types?: ProviderTypeInfo[];
}

/** A configurable AI provider (from the framework provider registry). */
export interface ProviderTypeInfo {
  name: string;
  label: string;
  /** false for local/keyless providers (e.g. Ollama) — hides the API-key field. */
  needs_key: boolean;
}

/** A platform AI model the admin has onboarded (public-safe subset). */
export interface PlatformModel {
  id: string;
  name: string;
  tier?: string;
  requires_marketplace?: boolean;
}

/** Any active maintenance banner. */
export interface PlatformMaintenance {
  enabled: boolean;
  message?: string;
}

/**
 * Public, unauthenticated platform configuration (GET /api/v1/config). The web
 * app reads this on bootstrap for the signup gate, maintenance banner, and — when
 * `ai_customer_choice` is enabled — the enabled model set for the per-workspace
 * model picker.
 */
export interface PublicPlatformConfig {
  signups_open: boolean;
  maintenance: PlatformMaintenance;
  /** Whether workspaces may pick their own model from the enabled set. */
  ai_customer_choice: boolean;
  /** Enabled models, present only when ai_customer_choice is true. */
  ai_enabled_models?: PlatformModel[];
  /** The platform default model id (shown as the "Platform default" choice). */
  ai_default_model?: string;
  /** Whether the server takes payments. While it does not, a trial has no end. */
  payment_open?: boolean;
}

/** Static version.json served alongside the web SPA */
export interface WebVersionInfo {
  version: string;
  commit: string;
  build_date: string;
  component: string;
}

// ---------------------------------------------------------------------------
// Editor & Block types
// ---------------------------------------------------------------------------

/**
 * The rung a clearing review call (`reviewed: false`) demotes a target to:
 * "translated" for a plain un-review (the default), "draft" for a reviewer
 * REJECTION — the unit re-enters the work queue, matching the host review
 * service's rejected → draft mapping.
 */
export type ReviewDemotion = "translated" | "draft";

/**
 * The rung an approving review call (`reviewed: true`) promotes a target to:
 * "established", the one rung a person's approval reaches.
 */
export type ReviewPromotion = "established";

/**
 * The rung a review call lands on, in either direction. The server reads the
 * two halves separately: a promotion rung alongside `reviewed: false` is a
 * 400, and so is a demotion rung alongside `reviewed: true`. A caller passes
 * one value and the adapter sends the half that applies.
 */
export type ReviewRung = ReviewPromotion | ReviewDemotion;

/**
 * Request body for the bulk "Approve all passing" review action
 * (`POST /:ws/:id/review/approve-passing`). Both fields are optional: an
 * omitted `stream` uses the project's default stream, and omitted `locales`
 * approves across every target locale (each intersected with the caller's
 * language permission server-side).
 */
export interface ApprovePassingRequest {
  stream?: string;
  locales?: string[];
  /**
   * The collection the reviewer's queue is narrowed to; `""` is the items in
   * no collection. The server approves only inside it.
   */
  collection?: string;
  /** The pinned collection the reviewer's queue is narrowed to, by id. */
  pinned?: string;
  /** The item the reviewer's queue is narrowed to, by its name. */
  item?: string;
  /**
   * The co-authorship filter the reviewer works under. The server approves
   * only what it selects, so the pass never reaches past what they saw.
   */
  coauthored?: "agent" | "mine";
  /** Answer what the pass would do, and change nothing. */
  dry_run?: boolean;
}

/**
 * Result of a bulk approve-passing call. `review_completed` is the UI's
 * "all approved · delivering…" signal: true iff the call emptied the project's
 * open review queue, so the server kicked off the completing convergence run
 * and delivery.
 */
export interface ApprovePassingResult {
  /** Blocks promoted to established. */
  approved: number;
  /** Pending blocks left untouched (failing checks / non-compliant). */
  skipped: number;
  /**
   * Which bar each skipped block missed. A block missing more than one is
   * counted against the first the server applies (checks, then terminology,
   * then voice), so these sum to `skipped`. They are the axes the queue's
   * entries carry, so a preview and its outcome are read in one vocabulary.
   * `skipped_terms_not_checked` counts the blocks in a locale terms or voice
   * profile rules govern whose terminology has no verdict, and
   * `skipped_voice_not_checked` those in a locale a voice profile governs that
   * nothing has scored: the server holds no evidence to approve them on. A bar
   * that does not govern the locale skips nothing. `skipped_original_changed`
   * counts translations that miss no bar and whose original has changed since
   * they were made: a person reads both texts and approves such a one by
   * itself. A server without that rule leaves the field out.
   * `skipped_self_authored` is
   * the only one about the caller: a translation they wrote, in a workspace
   * whose separation-of-duties policy blocks self-approval.
   */
  skipped_failing_checks: number;
  skipped_term_violations: number;
  skipped_terms_not_checked: number;
  skipped_below_voice_bar: number;
  skipped_voice_not_checked?: number;
  skipped_original_changed?: number;
  skipped_self_authored: number;
  /** Pending-review targets still awaiting review after the call. */
  remaining_pending: number;
  /** True iff this call emptied the review queue → completing run + delivery. */
  review_completed: boolean;
}

/** What a back-to-source proposal asks for (RV-F). */
/**
 * What a source proposal asks for: a change to the wording (`text-fix`,
 * `mark-dnt`), or an approval of the source as it reads (`approve`), filed by a
 * push whose approval the platform did not accept from the pusher.
 */
export type SourceProposalKind = "text-fix" | "mark-dnt" | "approve";

/** Lifecycle of a back-to-source proposal. */
export type SourceProposalStatus = "open" | "approved" | "rejected" | "lapsed" | "settled";

/**
 * Why an open proposal can't be approved: its text has changed since, already
 * has the wording, or is gone.
 */
export type OutdatedProposal = "changed" | "written" | "gone";

/** close is for a proposal whose wording the text already has. */
export type SourceProposalDecision = "approve" | "reject" | "close";

/**
 * A reviewer's proposed change to a block's SOURCE text (back-to-source review,
 * RV-F). Any reviewer may create one while reviewing a target; a source owner
 * (PermEditSource) approves it — applying the change and re-drafting every locale
 * — or rejects it.
 */
export interface SourceProposal {
  id: string;
  workspace_id: string;
  project_id: string;
  stream?: string;
  item_name?: string;
  block_id: string;
  kind: SourceProposalKind;
  original_source: string;
  proposed_source: string;
  /** The numbers and dates that a text-fix changes, empty when it changes none. */
  changed_values?: ValueChange[];
  rationale?: string;
  /** The target locale the finder was reviewing when they caught the problem. */
  found_in_locale?: string;
  finder_user?: string;
  /** For a proposed approval: the durable unit it approves. */
  unit?: string;
  /** For a proposed approval: the revision of the source it approves. */
  source_revision?: string;
  /** For a proposed approval: the push job that carried it. */
  push_job_id?: string;
  /** For a proposed approval: the push also wrote the wording. */
  wrote_source?: boolean;
  /** Set in the list, on a proposal that can't be approved any more. */
  outdated?: OutdatedProposal;
  status: SourceProposalStatus;
  decided_by?: string;
  decision_reason?: string;
  created_at: string;
  updated_at: string;
  decided_at?: string;
}

/** Request body for `POST /:ws/:id/source-proposals`. */
export interface CreateSourceProposalRequest {
  block_id: string;
  item_name?: string;
  proposed_source: string;
  kind?: SourceProposalKind;
  rationale?: string;
  found_in_locale?: string;
  stream?: string;
}

/** Result of approving/rejecting a source proposal. */
export interface DecideSourceProposalResult {
  ok: boolean;
  status: string;
  /** True when an approval applied the source change. */
  applied?: boolean;
  /** True when the approval started a convergence run to re-draft the locales. */
  run_started?: boolean;
}

/**
 * The answer to a conflict: the server's text, the file's (`pushed`, which for
 * a text the file no longer has removes it), or a text of the reader's own.
 * `shown` is the conflict's `revision`, so the answer holds for the two texts
 * that were read.
 */
export type ConflictAnswer = { shown: string } & (
  | { answer: "server" | "pushed" }
  | { answer: "text"; runs: Run[] }
);

/** Result of settling a conflict. */
export interface DecideConflictResult {
  ok: boolean;
  /** True when the answer changed the source and started a run. */
  run_started: boolean;
}

/**
 * Translation block info: the block the editor reads (`EditorBlock` in
 * @neokapi/editor, which documents each field), as the blocks payload serves it.
 */
export type BlockInfo = EditorBlock;

/** Entity annotation on a block: the editor's `EditorEntity`. */
export type EntityInfo = EditorEntity;

/** Notification info */
export interface NotificationInfo {
  id: string;
  user_id: string;
  type: string;
  title: string;
  body: string;
  project_id?: string;
  link_url?: string;
  read: boolean;
  category?: string;
  group_key?: string;
  actor_id?: string;
  actor_name?: string;
  task_id?: string;
  priority?: string;
  created_at: string;
}

/** Translation stats */
export interface TranslationStats {
  /** The document's translatable texts. */
  total_blocks: number;
  /** The texts that have a translation afterwards. */
  translated_blocks: number;
  /** The texts the action gave a translation. */
  filled_blocks: number;
  /** The texts the action left alone because they had a translation. */
  kept_blocks: number;
  word_count: number;
}

/** Word count result */
export interface WordCountResult {
  source_words: number;
  source_chars: number;
  target_words: Record<string, number>;
  target_chars: Record<string, number>;
}

// ---------------------------------------------------------------------------
// Translation Dashboard types
// ---------------------------------------------------------------------------

/**
 * Ship state for one locale scope (project-wide or one collection), derived
 * server-side (store.DeriveShipState): `established` = fully translated, checks
 * pass, terminology has a result wherever it governs, and a person established
 * every translation; `translated` = the same short of every translation
 * established, so the scope ships as AI translation; `pending` = anything less. Whether
 * terminology governs the locale at all is `compliance_basis`.
 */
export type ShipState = "established" | "translated" | "pending";

/**
 * The dimensions governing a compliance rate (store.ComplianceBasis). Rule-based
 * checks always apply; `+terms` is added where terms or voice profile rules
 * govern the locale, and `voice` where a voice profile does. A dimension left out
 * is not governed for the locale.
 */
export type ComplianceBasis = "checks" | "checks+terms" | "voice+checks" | "voice+checks+terms";

/** Per-locale translation progress */
export interface LocaleTranslationStats {
  locale: string;
  display_name?: string;
  translated_blocks: number;
  total_blocks: number;
  translated_words: number;
  total_words: number;
  percentage: number;
  /** Blocks whose translation carries a review decision (established). */
  approved_blocks?: number;
  /** Translated blocks failing the checks with error severity (computed at full coverage). */
  failing_checks?: number;
  /**
   * Translated blocks in a locale terms govern with no terminology result
   * (computed at full coverage). They withhold the ship state as failing checks do.
   */
  terms_not_checked_blocks?: number;
  /** Pairs whose decision blessed source wording the block no longer carries. */
  stale_blocks?: number;
  /** The stale pairs the loop still owes a draft against the current source. */
  stale_awaiting_draft_blocks?: number;
  /** The stale pairs waiting on a reviewer: drafted again already, or written by hand. */
  stale_awaiting_review_blocks?: number;
  /**
   * Pairs a reviewer turned down that the loop has not drafted again since.
   * Disjoint from stale_blocks: a rejection of a translation of the source the
   * block still carries moves neither hash.
   */
  rejected_awaiting_draft_blocks?: number;
  /**
   * Pairs that still have the wording a reviewer turned down and that no pass
   * drafts again, disjoint from the counts above. A person settles them.
   */
  rejected_awaiting_person_blocks?: number;
  /** Derived ship state; absent from producers that do not derive it. */
  ship_state?: ShipState;
  /**
   * Translated blocks counting as compliant: a passing result for every
   * dimension governing the locale (the checks, terminology, the voice bar).
   */
  compliant_blocks?: number;
  /**
   * Translated blocks no bar failed that lack a result for a dimension governing
   * the locale: terms govern it and the target had nothing to check, or a voice
   * profile governs it that could not score the block, or the block waits to be
   * judged (check_pending_blocks). The rate leaves them out.
   */
  not_checked_blocks?: number;
  /**
   * The not_checked_blocks that wait to be judged: the words or the rules
   * changed, and the server is checking them. Read the stats again until none
   * waits.
   */
  check_pending_blocks?: number;
  /**
   * Translated blocks no bar failed in a locale neither terms nor a voice
   * profile govern. Only the checks apply to them, and the rate leaves them out.
   */
  not_governed_blocks?: number;
  /**
   * compliant_blocks over the translated blocks with a verdict
   * (translated_blocks less not_checked_blocks and not_governed_blocks), in
   * [0,1]; absent when not derived or when no translated block has a verdict.
   */
  compliance_rate?: number;
  /**
   * The dimensions governing the locale; a dimension left out is not governed
   * there. Absent when the server did not derive the rate.
   */
  compliance_basis?: ComplianceBasis;
}

/** Per-file translation progress */
export interface ItemTranslationStats {
  item_name: string;
  item_id: string;
  format: string;
  /**
   * Source filename for a generated catalog. For example, App.kbf.json may
   * contain content extracted from App.tsx. Display this path while retaining
   * item_name as the identifier. Absent when the item is its own source.
   */
  source_path?: string;
  collection_id: string;
  /** Name of the collection collection_id refers to; absent when ungrouped. */
  collection_name?: string;
  block_count: number;
  word_count: number;
  locales: LocaleTranslationStats[];
}

/**
 * Per-collection translation progress.
 *
 * channel and coordinates project what the collection row persists, so rollups
 * can be grouped by the point in context space their content occupies. The
 * ungrouped bucket — items belonging to no collection — has an empty
 * collection_id and ungrouped: true; naming it is the consumer's call. Rollups
 * arrive ordered by collection name with the ungrouped bucket last.
 */
export interface CollectionTranslationStats {
  collection_id: string;
  collection_name: string;
  /** Delivery channel the collection is bound to; absent when unbound. */
  channel?: string;
  /** The collection's point in context space: axis → value. */
  coordinates?: Record<string, string>;
  /**
   * Where this collection's strings can be read in place, projected from the
   * collection row. Carried on the rollup because the items view opens a
   * preview from it and has no other route to the collection.
   */
  preview_kind?: string;
  preview_url?: string;
  /** True on the single bucket holding items that belong to no collection. */
  ungrouped?: boolean;
  item_count: number;
  block_count: number;
  word_count: number;
  locales: LocaleTranslationStats[];
}

/** Aggregated translation dashboard statistics for a project */
export interface TranslationDashboardStats {
  locale_stats: LocaleTranslationStats[];
  /**
   * Per-file rows. A page (server-sorted, limit/offset) when item paging
   * options were passed to getTranslationDashboard; the full list otherwise.
   */
  item_stats: ItemTranslationStats[];
  /**
   * How many items the request's scope holds, regardless of paging: the whole
   * project, or one collection when the request named one (absent from
   * pre-paging servers).
   */
  item_total?: number;
  /**
   * The directory prefix every item in the request's scope shares, with a
   * trailing slash. Computed over the whole scope, so it is stable across pages
   * and sorts; absent when the items share no prefix (or from an older server).
   * Names are shown relative to it.
   */
  item_base?: string;
  collection_stats: CollectionTranslationStats[];
  total_blocks: number;
  translatable_blocks: number;
  total_source_words: number;
}

/** Server-side sort column for the dashboard's per-file rows. */
export type DashboardItemSort = "name" | "words" | "completion";

/**
 * Item scoping/paging/sorting options for getTranslationDashboard.
 *
 * Locale totals and collection rollups are unaffected by any of these — they
 * describe the whole project on every response. Only item_stats (and, under a
 * collection scope, item_total) narrow.
 */
export interface TranslationDashboardItemOpts {
  /**
   * Scope item_stats to one collection's items, so a drill-down pages that
   * collection instead of filtering a page of the project.
   */
  itemCollection?: string;
  /**
   * Scope item_stats to the items belonging to no collection — the bucket
   * collection_stats marks with `ungrouped`. Its collection id is the empty
   * string, so no itemCollection value can name it. Mutually exclusive with
   * itemCollection.
   */
  itemUngrouped?: boolean;
  /** Max item_stats rows to return (omit for the full list). */
  itemLimit?: number;
  /** Offset into the sorted list (default 0). */
  itemOffset?: number;
  /** Server-side sort column (default "name" when paging). */
  itemSort?: DashboardItemSort;
  /** Sort direction (default "asc"). */
  itemDir?: "asc" | "desc";
}

// ---------------------------------------------------------------------------
// Provider types
// ---------------------------------------------------------------------------

/** Saved AI provider configuration */
export interface ProviderConfig {
  id: string;
  name: string;
  provider_type: string;
  model: string;
  base_url: string;
}

/** Provider config with API key for save/test operations */
export interface ProviderConfigWithKey extends ProviderConfig {
  api_key: string;
}

// ---------------------------------------------------------------------------
// Content Memory types
// ---------------------------------------------------------------------------

/** content-memory entry info */
export interface MemoryEntryInfo {
  id: string;
  source: string;
  target: string;
  source_language: string;
  target_language: string;
  project_id?: string;
  stream?: string;
  updated_at: string;
  /** Replaced on every write of the entry's text; an edit names it. */
  revision?: string;
}

/** content-memory search result */
export interface MemorySearchResult {
  entries: MemoryEntryInfo[];
  total_count: number;
}

/** Memory update request */
export interface MemoryUpdateRequest {
  project_id: string;
  entry_id: string;
  source: string;
  target: string;
  source_locale: string;
  target_locale: string;
  /** The revision the edit was made on; the server refuses an edit without one. */
  base_revision?: string;
}

/** One id's outcome in a bulk delete: `error` is empty exactly when `deleted`. */
export interface BulkDeleteEntryResult {
  id: string;
  deleted: boolean;
  error?: string;
}

/**
 * A bulk delete's per-id outcomes plus the totals. The call succeeds as a
 * whole even when individual ids fail, so one missing row does not strand the
 * selection. Duplicate ids are reported once. At most 500 ids per batch.
 */
export interface BulkDeleteResult {
  results: BulkDeleteEntryResult[];
  deleted: number;
  failed: number;
}

/**
 * 409 response for a governed batch refusal. Concept deletion requires a
 * change-set; hint identifies the route for creating one.
 */
export interface GovernedRefusal {
  error: string;
  detail: string;
  hint: string;
}

/** content-memory match for a single block */
export interface MemoryMatchInfo {
  source: string;
  target: string;
  /**
   * The match's target as runs, codes included, when it holds any: what
   * applying the match saves, so the codes the text above leaves out stay.
   */
  target_runs?: Run[];
  score: number;
  match_type: string;
  project_id?: string;
  stream?: string;
}

// ---------------------------------------------------------------------------
// Terminology types
// ---------------------------------------------------------------------------

/** Term info */
export interface TermInfo {
  text: string;
  locale: string;
  status: string;
  part_of_speech?: string;
  gender?: string;
  note?: string;
  forms?: string[];
  /** The list of forms is complete: no further form is offered. */
  exact?: boolean;
  /** The term is a competitor's name. */
  competitor_term?: boolean;
  /** Where and when the term applies. */
  validity?: Validity;
}

/** Concept info */
export interface ConceptInfo {
  id: string;
  /** The project the concept is limited to, when it is limited to one. */
  project_id?: string;
  /** The projects the concept is limited to; absent for one of the whole workspace. */
  projects?: string[];
  stream?: string;
  domain: string;
  definition: string;
  do_not_translate?: boolean;
  terms: TermInfo[];
  properties?: Record<string, string>;
  created_at: string;
  updated_at: string;
  /** The revision of a concept that holds; one that waits for approval has none. */
  revision?: string;
}

/** Term search result */
export interface TermSearchResult {
  concepts: ConceptInfo[];
  total_count: number;
}

/** Add concept request */
export interface AddConceptRequest {
  /**
   * Optional project affinity. Omit (or leave empty) for a workspace-scoped
   * concept; the server stores an empty ProjectID for those.
   */
  project_id?: string;
  domain: string;
  definition: string;
  do_not_translate?: boolean;
  terms: TermInfo[];
}

/** Term match for a block: the editor's `EditorTermMatch`, and which term it is. */
export interface BlockTermMatch extends EditorTermMatch {
  concept_id?: string;
  /** A name, which stays as it is in every language. */
  do_not_translate?: boolean;
}

/** Term enforcement result */
export interface TermEnforceResult {
  block_id: string;
  source_term: string;
  concept_id: string;
  expected: string[];
  source_text: string;
  target_text: string;
  source_locale: string;
  target_locale: string;
}

// ---------------------------------------------------------------------------
// Block note types
// ---------------------------------------------------------------------------

/** A user note attached to a block */
export interface BlockNote {
  id: string;
  blockId: string;
  author: string;
  text: string;
  createdAt: string;
  /** The signed-in member may remove the note: they wrote it, or manage the project. */
  removable?: boolean;
}

// ---------------------------------------------------------------------------
// Check types
// ---------------------------------------------------------------------------

/** A single block history entry */
export interface BlockHistoryEntry {
  seq: number;
  changeType: string;
  text: string;
  codedText: string;
  origin: string;
  /** The user id of the member who made the change, or the name of a tool. */
  author: string;
  /** The member's name, absent when no member of the workspace made the change. */
  authorName?: string;
  actorRole?: string;
  editReason?: string;
  correlationId?: string;
  /**
   * Revision of the edition the translation was made from, as the edition
   * recorded it when this entry was written. Absent when it recorded none.
   */
  basis?: string;
  /** Key of that edition in text form; absent for the edition the document is written in. */
  basisFrom?: string;
  timestamp: string;
}

/**
 * A single check finding.
 *
 * `type`, `severity` and `message` are what the Problems panel has always
 * listed. `position` is the run-anchored span the underlying
 * `core/check.Finding` carries — absent when the checker judged the whole block
 * and located nothing, which is why an unpositioned issue is recorded as a
 * block annotation rather than guessed at as a span.
 */
export interface CheckIssue {
  type: string;
  severity: "error" | "warning";
  message: string;
  position?: Anchor;
  suggestion?: string;
  original_text?: string;
}

/** Findings for a single block within a file */
export interface FileCheckResult {
  blockId: string;
  issues: CheckIssue[];
}

// ---------------------------------------------------------------------------
// Review context
// ---------------------------------------------------------------------------

/**
 * Review context returned by GET …/blocks/:ref/:bid/review-context. It combines
 * the shared ReviewContext contract with platform data: scope, neighbouring
 * content, history, findings and provenance.
 *
 * Fetched per unit to avoid adding neighbour payloads and per-block memory and
 * term lookups to every row of a paginated review queue.
 */
export interface ReviewContext extends ReviewModel {
  block_id: string;
  item_name: string;
  locale: string;
  /** The collection the block's item belongs to, "" for an item in none. The point names it. */
  collection_id: string;
  /** The terms the block's source matches, positioned over it. */
  terms: BlockTermMatch[];
  /** The block's notes, oldest first. */
  notes: BlockNote[];
  /**
   * The block's latest voice score, absent for a block nothing has scored, and
   * the bar the profile in force sets, present whenever a profile is bound.
   * The findings behind the score are the judgement's findings.
   */
  voice_score?: number;
  voice_bar?: number;
}

// ---------------------------------------------------------------------------
// Format & Tool types
// ---------------------------------------------------------------------------

/** BCP-47 locale info with display name */
export interface LocaleInfo {
  code: string;
  display_name: string;
}

/** Data format descriptor */
export interface FormatInfo {
  name: string;
  has_reader: boolean;
  has_writer: boolean;
}

/** Tool descriptor */
export interface ToolInfo {
  name: string;
  description: string;
  category: string;
  display_name?: string;
  source?: string;
  tags?: string[];
  /** External resources required at runtime (target-language, tm, credentials, …). */
  requires?: string[];
  /** How many locales the tool operates on (monolingual/bilingual/multilingual). */
  cardinality?: string;
  /** Fallback second locale for bilingual tools (e.g. "qps"). */
  default_locale?: string;
  /** External systems read/written (tm-read, api-call, …). */
  side_effects?: string[];
  /** Ports the tool reads upstream (non-optional = a requirement). */
  consumes?: IOPort[];
  /** Ports the tool writes. */
  produces?: IOPort[];
  /** Whether the tool may rewrite source (sit in a flow's source-transform stage). */
  is_source_transform?: boolean;
}

// ---------------------------------------------------------------------------
// Automation types
// ---------------------------------------------------------------------------

/** Automation rule condition */
export interface AutomationCondition {
  Field: string;
  Operator: string;
  Value: string;
}

/** Automation rule action */
export interface AutomationAction {
  Type: string;
  Config: Record<string, string>;
}

/** Automation rule */
export interface AutomationRule {
  id: string;
  project_id: string;
  name: string;
  trigger: string;
  conditions: AutomationCondition[];
  actions: AutomationAction[];
  enabled: boolean;
  builtin: boolean;
  created_at: string;
  updated_at: string;
}

/** Automation event descriptor */
export interface AutomationEvent {
  type: string;
  description: string;
}

/** Save automation rule request (create or update) */
export interface SaveAutomationRuleRequest {
  name: string;
  trigger: string;
  conditions: AutomationCondition[];
  actions: AutomationAction[];
  enabled: boolean;
}

/** Automation execution history entry */
export interface AutomationHistoryEntry {
  id: string;
  /**
   * The rule that fired: a stored rule's id, or `builtin:<name>` for a
   * platform rule, which has no stored row to look a name up in.
   */
  rule_id: string;
  project_id: string;
  event_id: string;
  status: "success" | "failed" | "skipped";
  error: string;
  started_at: string;
  ended_at: string;
}

/**
 * One page of automation execution history, newest first. The cursor is the
 * (started_at, id) tuple the server encodes — opaque to callers — and is
 * absent on the last page.
 */
export interface AutomationHistoryPage {
  entries: AutomationHistoryEntry[];
  next_cursor?: string;
}

// ---------------------------------------------------------------------------
// Automation Runs (Bowrain AD-013)
// ---------------------------------------------------------------------------

export type RunStatus = "pending" | "running" | "completed" | "failed" | "partial" | "cancelled";
export type StepStatus = "pending" | "running" | "completed" | "failed" | "skipped";

/** Automation run — groups all actions triggered by one event */
export interface AutomationRun {
  id: string;
  project_id: string;
  trigger_type: string;
  trigger_id: string;
  trigger_data: Record<string, string>;
  status: RunStatus;
  step_count: number;
  done_count: number;
  error?: string;
  started_at: string;
  ended_at?: string;
}

/** Automation step — a single action within a run */
export interface AutomationStep {
  id: string;
  run_id: string;
  /**
   * The rule the action was dispatched from: a stored rule's id, or
   * `builtin:<name>` for a platform rule. Empty on a step recorded before the
   * server carried it, where rule_name is all there is.
   */
  rule_id: string;
  rule_name: string;
  action_type: string;
  status: StepStatus;
  config?: Record<string, string>;
  job_ids?: string[];
  task_ids?: string[];
  total_jobs: number;
  done_jobs: number;
  error?: string;
  started_at: string;
  ended_at?: string;
}

/** Structured log entry for a step */
export interface AutomationLogEntry {
  id: string;
  step_id: string;
  run_id: string;
  level: "info" | "warn" | "error";
  message: string;
  data?: Record<string, string>;
  timestamp: string;
}

// ---------------------------------------------------------------------------
// Convergence runs (server-side `kapi up`) — Bowrain AD-022
// ---------------------------------------------------------------------------

/**
 * Lifecycle state of a server-side convergence run. A run parked with a hold
 * reason left its refused work held, and the work
 * starts again on its own when the hold is released.
 */
export type ConvergenceRunState = "running" | "converged" | "parked" | "canceled" | "failed";

/** One locale's rollup within a run, mirroring the run's event stream. */
export interface ConvergenceLocaleStanding {
  locale: string;
  /** shippable | parked | pending */
  state: string;
  units?: number;
  produced?: number;
  via_memory?: number;
  via_ai?: number;
  /** Drafted before the run. */
  via_drafts?: number;
  /** Translations that failed a check when the last pass was checked. */
  failing_checks?: number;
}

/**
 * A server-side convergence run — one goal-seeking reconciliation of a project
 * toward its ship gates. Matches the REST `convergenceRunView` shape from
 * bowrain/server/handlers_convergence.go.
 */
/** One item and language that needed a person. */
export interface NeedsPersonRow {
  item: string;
  locale: string;
}

/**
 * What trying needs-person work again did: the rows sent back to drafting,
 * the rows kept because a person has translated in them since, and the run
 * that drafts them when one started.
 */
export interface TryAgainResult {
  reopened: NeedsPersonRow[];
  kept: NeedsPersonRow[];
  run_id?: string;
}

/** What asking for a recheck did: the run that rechecks the stream, when one started. */
export interface RecheckResult {
  run_id?: string;
}

/**
 * The project's AI translations made with an older prompt: those a model
 * wrote that no person has decided yet, with what translating them again
 * costs and what the project does with them.
 */
export interface OlderPrompt {
  count: number;
  tokens: number;
  credits: number;
  /** The prompt contract the server translates under. */
  contract: number;
  /** The project's redraft_on_contract_change: "never", "ask" or "always". */
  policy: "never" | "ask" | "always";
  /** Runs draft them again: the policy is always, or a person asked to. */
  retranslating: boolean;
}

/** What keeping, or translating again, the AI translations made with an older prompt did. */
export interface OlderPromptDecision {
  count: number;
  run_id?: string;
}

export interface ConvergenceRun {
  id: string;
  project_id: string;
  /**
   * What started the run: cli or manual from a client; push, preview, upload,
   * fetch, recheck, try-again, review, drafting, source-change, hold_released
   * or reconcile from the server.
   */
  trigger: string;
  state: ConvergenceRunState;
  passes: number;
  locales?: ConvergenceLocaleStanding[];
  failing_checks?: number;
  /** Terminal cause of a failed/canceled run. */
  error?: string;
  /**
   * Machine-readable cause a run did not converge — needs_credits |
   * quota_exceeded | source_not_ready | needs_ai_key | rate_limited | no_progress |
   * checks_failing | ai_unavailable | drive_panicked | read_only (epic 019). Empty on a
   * converged run; drives the labeled stall/hold banner and next action.
   */
  stall_reason?: string;
  /** Live loop position: settle-source | translate | recycle | … (epic 019 theme D). */
  current_stage?: string;
  current_locale?: string;
  /** Last observable progress — a frozen value while awaiting jobs reads as "waiting…". */
  last_activity?: string;
  /** How many source blocks the settle phase held below translate_after ("settle first"). */
  blocked_on_source?: number;
  created_at?: string;
  finished_at?: string;
}

/** A stream's state: working, held, needs_person, behind or converged. */
export type ConvergenceStreamState = "working" | "held" | "needs_person" | "behind" | "converged";

/**
 * A stream's state (GET /:ws/:id/convergence/streams/:stream): its owed work
 * by state, each language's state when it last went quiet, and its views —
 * matches `convergenceStreamView` in bowrain/server/convergence_stream_state.go.
 */
export interface ConvergenceStream {
  project_id: string;
  stream: string;
  state: ConvergenceStreamState | (string & {});
  /** On a held stream: ai_unavailable, needs_credits, quota_exceeded, provider_quota, needs_ai_key, read_only, drafting_off or source_not_ready. */
  hold_reason?: string;
  work: {
    needs_work: number;
    unread: number;
    held: number;
    held_reasons?: Record<string, number>;
    needs_person: number;
  };
  /** Each language's state (passed or behind) when the stream last went quiet. */
  languages?: { locale: string; state: string }[];
  last_active_at?: string;
  latest_run?: ConvergenceRun;
  /** The stream's recent views, newest first. */
  runs?: ConvergenceRun[];
}

/**
 * AI drafting that stands still in a stream of a project, for one reason
 * (StoppedDrafting of GET /:ws/drafting).
 */
export interface StoppedDrafting {
  project: { id: string; name: string };
  stream: string;
  /**
   * A stream's hold reason, needs_person when the drafts of some documents kept failing, or
   * reading_needs_credits when `files` wait for AI credits before they are read for names and terms.
   */
  reason: string;
  /** The first documents whose drafts kept failing in a language, or whose source text is not ready. */
  documents?: { name: string; locale?: string }[];
  /** How many it is beside those. */
  more_documents?: number;
  /** The caller may send the ones that kept failing back to drafting. */
  may_try_again?: boolean;
  /** The caller may correct or approve the source text. */
  may_approve?: boolean;
  /**
   * The files of a first import that wait for their translation into `languages` languages, or the
   * ones that wait to be read.
   */
  files?: number;
  languages?: number;
  /** The caller may start the translation of a first import. */
  may_translate?: boolean;
}

/** The files of a project's first import that wait until a person starts their translation. */
export interface FirstImport {
  files: number;
  /** The files that are read for names and terms with it. */
  files_to_read: number;
}

/** What starting the translation of a first import did. `run` is the run that takes the files. */
export interface FirstImportStarted {
  run?: ConvergenceRun;
  files: number;
  files_read: number;
}

/** The source-first readiness split of a convergence estimate. */
export interface ConvergenceSourceReadiness {
  /** Resolved defaults.translate_after level: none | written | established. */
  gate: string;
  total: number;
  ready: number;
  held: number;
}

/** One locale's estimated work over the ready source. */
export interface ConvergenceEstimateLocale {
  locale: string;
  pending: number;
  via_memory: number;
  via_ai: number;
  /** About how many tokens the AI requests bill, input and output. */
  token_estimate: number;
}

/** Cross-locale rollup of the estimate. */
export interface ConvergenceEstimateTotals {
  pending: number;
  via_memory: number;
  via_ai: number;
  token_estimate: number;
  /** Texts without a translation that a run leaves to a person. They are not in `pending`. */
  needs_person?: number;
}

/** The credit/$ side of the estimate: AI cost, workspace balance, coverage. */
export interface ConvergenceEstimateCredits {
  estimated_credits: number;
  estimated_usd: number;
  /** The credits left. Below zero when the workspace used more than it had. */
  balance: number;
  /** Whether the workspace has no credit limit. The balance is then no number to show. */
  unlimited?: boolean;
  covers_all_ai: boolean;
  covers_ai_units: number;
  /** Whether the owner can buy credits. Absent on an older server. */
  purchasable?: boolean;
}

/**
 * The provider-free pre-flight estimate for a project's next convergence run
 * (epic 019, theme B): source readiness first, then per-locale content memory/AI work for
 * the ready source, then the workspace credit balance. Matches the server's
 * convergenceEstimateView.
 */
export interface ConvergenceEstimate {
  source: ConvergenceSourceReadiness;
  locales?: ConvergenceEstimateLocale[];
  totals: ConvergenceEstimateTotals;
  /** Absent when a run spends no credits, or the server has no billing. */
  credits?: ConvergenceEstimateCredits;
  /** Whether the workspace drafts with an AI provider of its own, which uses no credits. */
  own_ai?: boolean;
  note?: string;
  /** When the texts were counted. Absent before the first count of the stream has ended. */
  counted_at?: string;
  /** Whether something changed since `counted_at`. */
  stale?: boolean;
  /** Whether the server counts the texts now. */
  counting?: boolean;
}

// The convergence event protocol is the framework's (core/convergence.Event),
// shared with kapi-desktop through @neokapi/status-views — which also owns the
// one fold over it. Re-exported here so bowrain callers keep a single import
// site for their API types.
export type { ConvergenceEvent, ConvergenceEventType } from "@neokapi/status-views";

// ---------------------------------------------------------------------------
// The feed (Bowrain AD-014)
// ---------------------------------------------------------------------------

/**
 * The project feed (`GET /:ws/:id/feed`). The shapes are the shared API
 * client's, which mirror the server's FeedResponse.
 */
export type {
  FeedActor,
  FeedActorKind,
  FeedEntry,
  FeedLedShow,
  FeedLedText,
  FeedLedTo,
  FeedLedToPage,
  FeedKind,
  FeedLink,
  FeedMember,
  FeedPage,
  FeedQuery,
  FeedRecipeDiff,
  FeedScreen,
} from "@neokapi/bowrain-client";

/** One entry of the translation review queue (GET …/pending-review/:ref). */
export interface PendingReviewEntry {
  block_id: string;
  item_name: string;
  locale: string;
  block?: BlockInfo;
  /**
   * The collection this entry's item belongs to, `""` for an item in no
   * collection. It comes from the same join the server's `collection` filter
   * tests, so a queue narrowed to a collection and a queue grouped by one
   * cannot disagree about where a row belongs.
   */
  collection_id: string;
  /**
   * This target's terminology verdict (Go store.TermCompliance): `not_governed`
   * where no terms or voice profile rules govern the locale, absent or `""`
   * where they do and the target has nothing to check.
   */
  term_compliance?: TermCompliance;
  /**
   * The voice bar this block is held to, present wherever a voice profile
   * governs the locale, and the block's latest persisted score, present only
   * when something has scored it. A bar with no score is a governed block with
   * no result; neither means no voice profile governs the locale.
   */
  voice_score?: number;
  voice_bar?: number;
  /**
   * The pre-review an agent recorded on this translation (a `decide` with
   * outcome `prereview`), present while the translation stands at the revision
   * the agent judged. It decides nothing.
   */
  pre_review?: PreReviewInfo;
  /**
   * The self-review of the translation at its current wording: the member who
   * directed the work checked it, and another member's approval decides it.
   */
  self_review?: SelfReviewInfo;
}

/**
 * What the review queue is narrowed to (GET /:ws/review/queue). The document,
 * the collection, the pinned collection and who wrote it narrow the
 * translations of one project, and list nothing else.
 */
export interface ReviewQueueQuery {
  /** One project; without it, every project the caller may view. */
  project?: string;
  stream?: string;
  kind?: QueueKind;
  locale?: string;
  /** The suggestions assigned to the caller. */
  assigned?: "me";
  document?: string;
  /** A collection's id; `""` is the documents in none. */
  collection?: string;
  /** A pinned collection's id. */
  pinned?: string;
  /** What an agent or a model wrote, or the part of it the caller directed. */
  written?: "agent" | "mine";
  /** `0` answers the counts alone. */
  limit?: number;
  cursor?: string;
}

/** Where a project's source writes a wording (POST /:ws/:id/context/uses). */
export interface ContextUses {
  blocks: number;
  /** The first of them, by document. */
  places?: PassageAddress[];
  /** The walk read the whole project. Without it, `blocks` is the least there are. */
  complete: boolean;
}

/** Who self-reviewed a translation they directed, and when. */
export interface SelfReviewInfo {
  by: string;
  at: string;
}

/** An agent's pre-review of a translation: its score from 0 to 100, who gave it and why. */
export interface PreReviewInfo {
  score: number;
  reviewer: string;
  reasons?: string[];
}

/**
 * A target's terminology verdict, as the review queue carries it. Mirror of Go
 * store.TermCompliance: a locale nothing governs, a governed target with
 * nothing to check, and a checked target are different answers.
 */
export type TermCompliance = "" | "not_governed" | "compliant" | "violation";

// ---------------------------------------------------------------------------
// Editor block queries, counts and batches (server handlers_editor.go,
// handlers_editor_bulk.go)
// ---------------------------------------------------------------------------

/**
 * Server-side filters for one page of a project's blocks (GET
 * …/blocks/:ref). `status` partitions the blocks for `locale` and is rejected
 * without one; `q` is a case-insensitive substring over the source and that
 * locale's target.
 */
export interface BlockQueryOptions {
  locale?: string;
  status?: BlockStatusBucket;
  q?: string;
  translatable?: boolean;
  limit?: number;
  offset?: number;
}

/** The four progress buckets, keyed as the server keys them. */
export interface BlockStatusCounts {
  "not-started": number;
  draft: number;
  translated: number;
  established: number;
}

/**
 * A block query's totals and status histogram, answered without shipping a
 * block (GET …/blocks/:ref/counts). `status` partitions `translatable` for the
 * requested locale; with no locale every bucket is zero.
 */
export interface BlockCounts {
  total: number;
  translatable: number;
  locale?: string;
  status: BlockStatusCounts;
}

/**
 * One item's metadata and block tallies (GET …/items/:ref/one). Word count is
 * not part of it — …/word-count/:ref answers that.
 */
export interface ItemInfo {
  id: string;
  name: string;
  format: string;
  type: string;
  collection_id?: string;
  block_count: number;
  translatable: number;
}

/** An item of a stream in one language, as a file. */
export interface TranslatedFileRequest {
  item: string;
  locale: string;
  stream?: string;
}

/** What an item's file would get in a language. */
export interface FileTranslation {
  /** How many texts the item has to translate. */
  texts: number;
  /** How many have a translation that may leave the project. */
  translated: number;
  /** How many others have one that waits for a reviewer. */
  waiting: number;
  /** False for a format whose files are only read. */
  writable: boolean;
  /** The name to save the translated file under. */
  file_name: string;
}

/** A file with a translation written into it. */
export interface TranslatedFile {
  content: Blob;
  /** How many texts the file has to translate, and how many are translated in it. */
  texts: number;
  translated: number;
}

/** Where a person hears of one kind of notification in a workspace. */
export interface NotificationPreference {
  category: string;
  channels: {
    web: boolean;
    email: boolean;
    push: boolean;
    desktop: boolean;
  };
  /** Whether this server sends emails of the category. Unset by an older server. */
  sends_email?: boolean;
}

/** A change to a preference. The channels it does not name stay as they are. */
export interface NotificationPreferenceChange {
  category: string;
  channels: Partial<NotificationPreference["channels"]>;
}

/** Digest email settings for a user in a workspace. */
export interface DigestSettingsDTO {
  frequency: "daily" | "weekly" | "off";
  /** HH:MM. The server leaves both out when there are no quiet hours. */
  quiet_start?: string;
  quiet_end?: string;
  timezone: string;
}

// ---------------------------------------------------------------------------
// Flow types
// ---------------------------------------------------------------------------

/** Flow node position */
export interface FlowNodePosition {
  x: number;
  y: number;
}

/** Flow node in a flow definition */
export interface FlowNodeInfo {
  id: string;
  type: "tool" | "reader" | "writer";
  name: string;
  label?: string;
  /** Pipeline stage: "" or omitted = main stage; "source-transform" runs ahead. */
  stage?: "" | "source-transform";
  config?: Record<string, unknown>;
  position: FlowNodePosition;
}

/** Flow edge in a flow definition */
export interface FlowEdgeInfo {
  id: string;
  source: string;
  target: string;
}

/** Full flow definition for the flow builder */
export interface FlowDefinitionInfo {
  id: string;
  name: string;
  description?: string;
  nodes: FlowNodeInfo[];
  edges: FlowEdgeInfo[];
  source: string;
  created_at?: string;
  modified_at?: string;
  /**
   * The stored flow's revision, a token the server replaces on every save.
   * A save sends the revision it was based on, and the server refuses one
   * made against an older read (FlowChangedError). Built-in flows have none.
   */
  revision?: string;
}

// ---------------------------------------------------------------------------
// Billing types (Bowrain AD-018)
// ---------------------------------------------------------------------------

/** The plan of a workspace. `free` is the value of a workspace without a plan. */
export type BillingPlan = "free" | "team" | "enterprise";

/**
 * The status of a subscription. `trial_offered` is a new workspace without a plan, whose
 * trial starts when the owner enters a card.
 */
export type BillingStatus =
  | "active"
  | "past_due"
  | "unpaid"
  | "paused"
  | "canceled"
  | "trialing"
  | "trial_offered";

/**
 * Workspace subscription state.
 *
 * These billing types are the ADAPTER's output contract, not a mirror of the
 * server's JSON: the server speaks snake_case (Go), and the REST adapter maps it
 * into these camelCase shapes. Keep the mapping in the adapter — components and
 * stories are written against these types.
 */
export interface BillingSubscription {
  plan: BillingPlan;
  status: BillingStatus;
  seatCount: number;
  currentPeriodStart?: string;
  currentPeriodEnd?: string;
  cancelAt?: string;
  /**
   * The end of the trial, which needs no card. Absent once a subscription exists, and
   * while the server takes no payments, because the trial has no end then.
   */
  trialEndsAt?: string;
}

/**
 * The credits of the plan and what is used of them. They come with each payment and
 * last until the next one. The totals are zero in a trial, whose credits are the
 * one-time grant in BillingOverview.spendableCredits.
 */
export interface CreditAllocation {
  creditsTotal: number;
  creditsUsed: number;
  creditsRemaining: number;
  /** The start of the period of these credits. The usage is counted from it. */
  from: string;
  /** When the next credits come. Absent when that is not known. */
  nextAt?: string;
  /** When these credits end, after a cancellation. */
  until?: string;
}

/** Combined billing overview for a workspace */
export interface BillingOverview {
  subscription: BillingSubscription;
  credits: CreditAllocation;
  /**
   * Full spendable balance across every bucket: the credits of the plan + the
   * one-time trial grant + purchased packs. This is what the server's quota
   * guard actually enforces.
   */
  spendableCredits: number;
  /**
   * The one-time credits that a workspace in a trial got. They are 0 when the card
   * started another trial before, and for a payment method that is not a card.
   */
  trialCredits?: number;
  stripeCustomerId?: string;
  /** The subscription the workspace pays for. A plan that was given has none. */
  stripeSubscriptionId?: string;
  /** Whether the workspace can subscribe. */
  paymentOpen: boolean;
  /** Set for a workspace that pays with test cards, in the sandbox of Stripe. */
  testMode?: boolean;
  /** Set while the workspace accepts no changes. */
  readOnly?: WorkspaceReadOnly;
}

/**
 * A plan the workspace may switch to. `purchasable` is decided by the server: it
 * is false when this deployment has no Stripe price configured for the plan (a
 * self-hosted install, or production before billing is provisioned), and the UI
 * renders no upgrade button rather than one that fails.
 */
export interface BillingPlanInfo {
  id: BillingPlan;
  name: string;
  /**
   * The credits of each month, for each editor on a plan with a price per seat. -1
   * means unlimited; 0 means no recurring allowance.
   */
  monthly_credits: number;
  /** How many markets the plan covers. -1 = unlimited. */
  max_markets: number;
  /** The coarser boundary beside markets. -1 = unlimited. */
  max_brands: number;
  per_seat: boolean;
  /** The smallest number of seats to buy, on a plan with a price per seat. */
  min_seats?: number;
  purchasable: boolean;
  current: boolean;
  /**
   * The price per month, for one editor on a plan with a price per seat. The
   * server reads it from Stripe; it is null when it could not, and for a plan
   * that is not purchasable.
   */
  price?: BillingPrice | null;
}

/** An amount in the smallest unit of its currency, such as cents. */
export interface BillingPrice {
  amount: number;
  currency: string;
}

/** What this deployment can sell. */
export interface BillingPlansResponse {
  plans: BillingPlanInfo[];
  credit_pack: {
    credits: number;
    purchasable: boolean;
    price?: BillingPrice | null;
  };
  /** The key of the payment form. Without it, payments are made on Stripe's pages. */
  publishable_key?: string;
  /** What a workspace with the status `trial_offered` starts with. */
  trial?: { days: number; credits: number };
}

/** Credit ledger entry (immutable transaction record) */
export interface CreditLedgerEntry {
  id: string;
  amount: number;
  balanceAfter: number;
  operation: string;
  referenceId?: string;
  createdAt: string;
}

/** The window, page and operation filter for the credit ledger. */
export interface CreditLedgerQuery {
  /** RFC3339; defaults to the start of the current month. */
  from?: string;
  /** RFC3339; defaults to now. */
  to?: string;
  /** Page size; the server defaults to 50 and caps at 500. */
  limit?: number;
  offset?: number;
  /** Exact operation match; absent means every operation. */
  operation?: string;
}

/**
 * One page of the credit ledger plus the totals for the whole window. Both
 * breakdowns are summed in SQL over the window, not over the page, so they stay
 * correct however small the page is.
 */
export interface CreditLedgerPage {
  entries: CreditLedgerEntry[];
  total: number;
  limit: number;
  offset: number;
  /** Spend: debits only, summed positive. What a "where did the credits go" panel shows. */
  usage_by_operation: Record<string, number>;
  /**
   * Every movement, signed — debits negative, purchases and grants positive.
   * This is the window's operation vocabulary, so it is what an operation
   * filter over the ledger reads: `usage_by_operation` omits every operation
   * that only ever adds credits, and a filter derived from it could not offer
   * the operations the ledger table itself displays.
   */
  net_by_operation: Record<string, number>;
  from: string;
  to: string;
}

/** Usage breakdown by operation type */
export interface BillingUsageBreakdown {
  aiTranslation: number;
  aiQualityCheck: number;
  aiFlowRuns: number;
  automationRuns: number;
  total: number;
}

/** Token usage for a specific model and operation */
export interface ModelUsage {
  model: string;
  operation: string;
  prompt_tokens: number;
  output_tokens: number;
  total_tokens: number;
  call_count: number;
}

/** Runner/container time usage for a specific operation */
export interface RunnerUsage {
  operation: string;
  total_seconds: number;
  count: number;
}

/** Response from the /billing/model-usage endpoint */
export interface ModelUsageResponse {
  model_usage: ModelUsage[];
  runner_usage?: RunnerUsage[];
  from: string;
  to: string;
}

// ---------------------------------------------------------------------------
// Role Templates & Project Membership
// ---------------------------------------------------------------------------

/** Permission name (matches Go bitmask names) */
export type PermissionName =
  | "view_content"
  | "edit_source"
  | "translate"
  | "review"
  | "manage_terms"
  | "manage_memory"
  | "run_flows"
  | "manage_files"
  | "manage_streams"
  | "manage_connectors"
  | "manage_automation"
  | "manage_members"
  | "manage_project"
  | "manage_voice"
  | "manage_assets"
  | "audit_read"
  | "rollback_changes";

/** All available permissions in display order */
export const ALL_PERMISSIONS: readonly PermissionName[] = [
  "view_content",
  "edit_source",
  "translate",
  "review",
  "manage_terms",
  "manage_memory",
  "run_flows",
  "manage_files",
  "manage_streams",
  "manage_connectors",
  "manage_automation",
  "manage_members",
  "manage_project",
  "manage_voice",
  "manage_assets",
  "audit_read",
  "rollback_changes",
] as const;

/** Human-readable labels for permission names */
export const PERMISSION_LABELS: Record<PermissionName, string> = {
  view_content: "View content",
  edit_source: "Edit source",
  translate: "Translate",
  review: "Review",
  manage_terms: "Manage terminology",
  manage_memory: "Manage content memory",
  run_flows: "Run flows",
  manage_files: "Manage files",
  manage_streams: "Manage streams",
  manage_connectors: "Manage connectors",
  manage_automation: "Manage automation",
  manage_members: "Manage members",
  manage_project: "Manage project",
  manage_voice: "Manage voice",
  manage_assets: "Manage assets",
  audit_read: "Read the audit log",
  rollback_changes: "Roll back changes",
};

/** Workspace-scoped role template */
export interface RoleTemplate {
  id: string;
  workspace_id: string;
  name: string;
  display_name: string;
  description: string;
  permissions: number;
  permission_names: PermissionName[];
  is_builtin: boolean;
  position: number;
  created_at: string;
  updated_at: string;
}

/**
 * Project membership — links a user to a project with a role, a language scope,
 * and a region of the project's context space.
 */
export interface ProjectMembership {
  project_id: string;
  user_id: string;
  role_id: string;
  workspace_id: string;
  languages: string[];
  /**
   * The part of the content this membership is limited to — a partial point,
   * absent meaning everything. With a role that may change the voice or the
   * terms, it makes this member an editor of that part.
   */
  coordinates?: Record<string, string>;
  created_at: string;
  user?: MemberUser;
  role_template?: RoleTemplate;
}

// ── Integration connectors ──────────────────────────────────────────────────
// Workspace-scoped CMS / design / marketing integrations (WordPress, Figma,
// HubSpot) and repositories. A connector is added once per workspace; a fetch
// then binds it to a specific project.

/** An active connector as listed by the server (`GET /:ws/connectors`). */
export interface ConnectorInfo {
  id: string;
  /** User-supplied display name; may be empty, in which case fall back to type. */
  name: string;
  /** Connector category: "cms", "design", "marketing", … */
  category: string;
  /** Connector type, such as "forge" for a repository connection. */
  type?: string;
  /** Stored config with secrets left blank. */
  config?: Record<string, string>;
  /**
   * Config fields whose stored secret the server cannot open any more. The
   * connector does nothing until they are entered again.
   */
  needs_secrets?: string[];
}

/**
 * When a repository connection's pull request report adds a comment: on every
 * pull request, only while the check has something to report (the default),
 * or never.
 */
export type PullRequestCommentMode = "always" | "not_green" | "never";

/**
 * A connector's sync state. Counts are best-effort — a connector reports what it
 * can compute cheaply, so some may be zero — and `errors` carries any problems
 * surfaced by the connector's last status probe. Normalised into camelCase by
 * the adapter from the server's snake_case `SyncStatus` wire shape, which the
 * desktop binding answers with too.
 */
export interface ConnectorSyncStatus {
  connectorId: string;
  /** RFC 3339 timestamp of the last sync, or "" if the connector never synced. */
  lastSync: string;
  itemCount: number;
  fileCount: number;
  wordCount: number;
  pendingPull: number;
  pendingPush: number;
  errors: string[];
  /** How the last delivery of translations went; absent before the first. */
  lastDelivery?: ConnectorLastDelivery;
  /**
   * Files its syncs stored that are not read for names and terms until a person
   * starts it; absent when there are none.
   */
  filesNotRead?: number;
  /**
   * Files of its first import that are not translated until a person starts it;
   * absent when there are none.
   */
  filesNotTranslated?: number;
}

/**
 * How a delivery of the project's translations to a repository went. Mirrors
 * store.ConnectorLastDelivery, whose paths are the project's own and which
 * holds no text of a document.
 */
export interface ConnectorLastDelivery {
  /** RFC 3339 time of the delivery. */
  at: string;
  outcome: ConnectorDeliveryOutcome;
  /** Files the delivery added or changed. */
  files: number;
  /** Files it did not write, or not with every translation. */
  leftOut: number;
  /** The first few of those, by path. */
  leftOutPaths: string[];
}

/** What a delivery did: the publish outcomes of core/connector, or a failure. */
export type ConnectorDeliveryOutcome = "opened" | "updated" | "unchanged" | "failed";

/**
 * A whole panel's connector states in one read (`GET /:ws/connectors/status`).
 * `statuses` is keyed by the connector id asked for; `unknown` names the ids
 * neither the live service nor the config store could answer — a probe that
 * failed with no stored state to degrade to.
 */
export interface ConnectorStatusBatch {
  statuses: Record<string, ConnectorSyncStatus>;
  unknown: string[];
}

/**
 * One item a connector can see, for the read-only content browser. This is a
 * verbatim mirror of the Go `bowrain/core/connector.ContentItem` struct, which the
 * server marshals with NO json tags — so keys are PascalCase, not camelCase.
 * On a listing `Blocks` is null (List does not fetch content) and `LastChanged`
 * is an RFC3339 string. The desktop maps its ContentItemInfo binding into the
 * same shape.
 */
export interface ConnectorContentItem {
  ID: string;
  Name: string;
  Path: string;
  /** Detected format/type id (e.g. "html", "json"); "" when the source reports none. */
  Format: string;
  Locale: string;
  /** Full block payload; null on listings (List does not fetch content into the store). */
  Blocks: unknown[] | null;
  Metadata: Record<string, string> | null;
  /** RFC3339 timestamp of the item's last change. */
  LastChanged: string;
}

// ---------------------------------------------------------------------------
// Context scan (AI brand onboarding — epic 016)
// ---------------------------------------------------------------------------

/**
 * Request body for POST /api/v1/{ws}/context-scans. At least one source
 * (paste_text, urls, repo_url, or upload_keys) is required.
 */
export interface ContextScanRequest {
  /** Freeform pasted text, used as-is. */
  paste_text?: string;
  /** Public https pages to fetch (max 5). */
  urls?: string[];
  /** Git repository whose docs/README are read for brand signal. */
  repo_url?: string;
  /** Blob keys returned by the brand-scan upload endpoint. */
  upload_keys?: string[];
  /** Name for the drafted profile. */
  profile_name?: string;
  /** Subject domain hint passed to the inference tool. */
  domain?: string;
}

/** One stored upload from POST /api/v1/{ws}/context-scans/uploads. */
export interface ContextScanUpload {
  key: string;
  filename: string;
  size: number;
}

/** Response of the brand-scan upload endpoint. */
export interface ContextScanUploadResult {
  uploads: ContextScanUpload[];
  /** Files that were not stored (disallowed type, oversize, deferred pdf/pptx). */
  skipped?: SkippedFile[];
}

/** Model confidence and source rationale for one inferred profile field. */
export interface ContextScanFieldEvidence {
  /** 0–1 confidence in the inference for the field. */
  confidence: number;
  /** Short note describing the corpus evidence the inference rests on. */
  source: string;
}

/** Evidence sidecar keyed by field name (tone, style, vocabulary, examples). */
export interface ContextScanEvidence {
  fields: Record<string, ContextScanFieldEvidence>;
}

/** One candidate glossary term extracted from the corpus. */
export interface ContextScanTerm {
  term: string;
  definition: string;
  domain: string;
}

/** One corpus source that contributed to the scan. */
export interface ContextScanSource {
  kind: string;
  label: string;
  runes: number;
}

/**
 * Supported scan proposal kinds. Add kinds with their corresponding inference
 * and approval implementations.
 */
export type ContextScanArtefactKind = "voice" | "terms";

/**
 * A scan proposal and its scope, matching jobs.ArtefactProposal.
 * at is an axis map. An absent or empty map selects the project defaults.
 * Only fields matching kind are populated.
 */
export interface ContextScanArtefact {
  at?: Record<string, string>;
  kind: ContextScanArtefactKind;
  /** kind === "voice" */
  voice?: VoiceProfile;
  /** kind === "voice" */
  evidence?: ContextScanEvidence;
  /** kind === "terms" */
  terms?: ContextScanTerm[];
}

/**
 * A proposed axis and its values, matching tools.AxisProposal. Names are derived
 * from the corpus, such as product lines, markets or audiences.
 */
export interface ContextScanAxis {
  axis: string;
  values: string[];
  evidence?: string[];
  confidence: number;
}

/** The reviewable output of a completed context scan. Mirrors jobs.ContextScanResult. */
export interface ContextScanDraft {
  /**
   * Absent or empty is the ordinary answer for a project whose content is
   * uniform, and for a first scan of one small site. Not a failure, and not a
   * reason to withhold the artefacts.
   */
  axes?: ContextScanAxis[];
  artefacts: ContextScanArtefact[];
  sources: ContextScanSource[];
  truncated: boolean;
}

/**
 * An approved axis and its scope, matching server.ApproveAxisRequest.
 * collection is required for structural product/channel axes and rejected for
 * other axes. Structural axes derive from the selected collection's channel.
 */
export interface ApproveAxisRequest {
  axis: string;
  value: string;
  collection?: string;
}

/**
 * One recipe field an approval is waiting to write. Mirrors
 * store.PendingRecipeChange.
 *
 * Approving an axis does not declare it. The row waits for a pull to put the
 * line in `kapi.yaml`, where it is reviewed in git like any other change; the
 * recipe stays the only thing that mints a coordinate.
 */
export interface PendingRecipeChange {
  id: string;
  workspace_id: string;
  project_id: string;
  /** Dotted recipe path, e.g. `collections.docs.channel`. */
  path: string;
  value: unknown;
  status: "pending" | "applied";
  created_by?: string;
  created_at: string;
  applied_at?: string;
}

export type ContextScanStatus = "queued" | "processing" | "completed" | "failed";

/** State of a brand-scan job from GET /api/v1/{ws}/context-scans/{id}. */
export interface ContextScanJob {
  id: string;
  status: ContextScanStatus;
  progress: number;
  message: string;
  tokens_used: number;
  error?: string;
  /** Present only when status is "completed". */
  draft?: ContextScanDraft;
}

/** One candidate term a reviewer kept, on approval. */
export interface ContextScanApprovedTerm {
  term: string;
  definition?: string;
  domain?: string;
  /** Falls back to the request's `locale`, then to "en". */
  locale?: string;
}

/**
 * The reviewed outcome of a context scan: the edited draft profile and the
 * candidate terms that survived review, applied in one transaction.
 */
export interface ContextScanApproveRequest {
  /**
   * The point the approved artefacts would govern, as an axis map. Absent or
   * empty is the project's default point. The server refuses a point whose
   * axes the workspace declares no content on, with a 409.
   */
  at?: Record<string, string>;
  profile: CreateVoiceProfileRequest;
  terms?: ContextScanApprovedTerm[];
  /** Locale approved terms are created in when a term does not name its own. */
  locale?: string;
}

/**
 * What an approval applied: the stored profile and which action produced it,
 * plus the concepts created and the ones already there. Terms are created at
 * status "proposed", and only where no concept already carries them in that
 * locale — so a retry after a partial application is safe.
 */
export interface ContextScanApproveResult {
  /** Null for a profile that stands as a suggestion. */
  profile: VoiceProfile | null;
  profile_action: "created" | "updated" | "unchanged" | "suggested";
  concepts_created: number;
  /** The terms that stand as suggestions. */
  concepts_suggested?: number;
  concepts_existing: number;
  concept_ids: string[];
  /** The project the approval created, when the workspace held none. */
  project_created?: { id: string; name: string };
}

/** Result of the stateless draft check (live tester). */
export interface ContextScanCheckResult {
  /** core/profile.VoiceComplianceScore — the roll-up plus per-dimension detail. */
  score: { overall: number; dimensions?: unknown[]; word_count?: number };
  /** core/check.Finding, the same shape the profile check and stored scores emit. */
  findings: VoiceFinding[];
}

/** Result of connecting GitHub App installations through a GitHub sign-in. */
export interface GitHubSignInResult {
  /** The GitHub user who signed in. */
  github_login: string;
  /** Installations the user administers, now connected to this workspace. */
  connected: { installation_id: number; account: string }[];
  /** Accounts whose installation another workspace already holds. */
  held_elsewhere: string[];
  /**
   * Installations the user can see but does not administer, with the reason:
   * `not_owner`, or `membership_unreadable` when GitHub refused to say whether
   * the user owns the organization (the app lacks Members read permission).
   */
  not_connected: {
    installation_id: number;
    account: string;
    reason: "not_owner" | "membership_unreadable";
  }[];
}

/** One repository a GitHub App installation covers, with its binding if a
 * forge connector already tracks it. */
export interface InstallationRepo {
  full_name: string;
  default_branch: string;
  private: boolean;
  connector_id?: string;
  project_id?: string;
}

/** Request to bind an installed repository to a project. */
export interface BindInstallationRepoRequest {
  repository: string;
  project_id: string;
  branch?: string;
  patterns?: string;
  name?: string;
  /** What a push starts: a convergence run ("on-push") or an import only ("manual"). */
  converge?: "on-push" | "manual";
}

/** Result of binding an installed repository. */
export interface BindInstallationRepoResult {
  connector_id: string;
  repository: string;
  project_id: string;
  branch: string;
  /** "started" when the server kicked off the initial background ingest. */
  initial_fetch?: string;
}

/** One detected i18n/content signal in a repository's tree. */
export interface RepoContentSignal {
  /** Signal id — an i18n framework registry id (react-i18next, flutter, …) or a generic kind. */
  id: string;
  /** Human fragment for the conclusion line, e.g. "i18next catalogs". */
  label: string;
  /** Catalog root seen in the tree (absent when repo-wide). */
  dir?: string;
  /** How many tree files back this signal. */
  files: number;
}

/**
 * What the detect endpoint reports for a repository before binding: monorepo
 * shape, content signals, a proposed connector `patterns` value, and the
 * files that proposal (or a caller-supplied override) matches.
 */
export interface RepoDetection {
  monorepo_markers: string[] | null;
  workspaces?: string[] | null;
  signals: RepoContentSignal[];
  proposed_patterns: string;
  match_count: number;
  match_preview: string[];
  truncated: boolean;
}

/** Optional query knobs for the detect endpoint. */
export interface RepoDetectOptions {
  /** Confine detection to a subdirectory (monorepo workspace). */
  scope?: string;
  /** Comma-separated globs to match instead of the proposal (live feedback while editing). */
  patterns?: string;
}

// ---------------------------------------------------------------------------
// Measured steerability (model recommendation sweeps)
// ---------------------------------------------------------------------------

/**
 * One persisted sweep measurement: how a candidate model scored on the
 * project's own trap fixtures for a locale, with the project's full brand
 * context (adherence) and bare (adherence_bare); lift is the difference.
 */
export interface ModelSweepMeasurement {
  model: string;
  /** 0..1 — fixture adherence with the project's full brand context. */
  adherence: number;
  /** 0..1 — fixture adherence with no context at all. */
  adherence_bare: number;
  /** adherence − adherence_bare. */
  lift: number;
  fixture_count: number;
  tokens_used: number;
  measured_at: string;
  /** True on the row the recommendation policy picked for this locale. */
  recommended: boolean;
}

/** A locale's measurements plus the recommended model (absent when none qualifies). */
export interface ModelSweepLocaleGroup {
  locale: string;
  recommended_model?: string;
  models: ModelSweepMeasurement[];
}

/**
 * GET /:ws/:id/model-recommendations — `enabled` mirrors the instance-wide
 * model_sweeps.enabled gate so the settings panel can disable Refresh with a
 * reason.
 */
export interface ModelRecommendationsResponse {
  enabled: boolean;
  locales: ModelSweepLocaleGroup[];
}

// --- The project screens: the Overview, the Reader and Decide on the server ---

/** The body POST /:ws/:id/map/:ref/check answers with: the job to follow. */
export interface ProjectCheckStarted {
  job_id: string;
}

/** A job as GET /:ws/jobs/:id answers it, with the fields a page follows. */
export interface JobState {
  id: string;
  status: "queued" | "processing" | "completed" | "failed";
  /** 0 to 100. */
  progress: number;
  error?: string;
}

/**
 * What became of a change set that was proposed: one source proposal for each
 * block it rewords, and the blocks nothing was proposed for, each with why.
 */
export interface ProposedChanges {
  proposals: { id: string; at: ChangeRef }[];
  refused: { at: ChangeRef; error: ChangeError }[];
}

/** An answer to a Decide question, as POST /:ws/:id/rules/:ref/decide takes it. */
export interface DecideRuleRequest {
  /** The suggestion, or for a disagreement the side a keep chooses. */
  id: string;
  answer: "keep" | "drop" | "later";
  /** The form a kept name writes. Empty keeps the suggestion's own. */
  form?: string;
  /**
   * The revision of a change to a voice that a keep accepts, as the question
   * carried it. The server refuses another one with 409.
   */
  revision?: string;
  /** The other forms of the rule's words that the person was shown and accepted. */
  word_forms?: FormOffer[];
  /** The person took out a form that was shown, so none is offered again. */
  exact?: boolean;
}

/** What an assignment holds now (POST /:ws/:id/rules/:ref/assign). */
export interface SuggestionAssignment {
  id: string;
  assignee: { kind: string; name?: string } | null;
}
