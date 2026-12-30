/**
 * The Bowrain server API as typed calls. The client attaches the access token,
 * refreshes it once on a 401, and returns the server's answers as they are:
 * which cards make a deck, in which order, which fixes apply and who may decide
 * are all computed by the server.
 */

import type {
  ChangeError,
  ChangeResult,
  ChangeSet,
  DescribeRequest,
  EditionHistory,
  FormatDescription,
  HistoryRequest,
  OverlayView,
  Passage,
  PassageRequest,
  ReadPage,
  ReadRequest,
} from "@neokapi/contract-types";
import type { Run } from "@neokapi/kapi-format";

import {
  coordinatesFromServer,
  planFromServer,
  planScanFromServer,
  reviewInvolvementFromServer,
  type PlanScan,
  type ReviewCoordinates,
  type ReviewInvolvement,
  type ReviewInvolvementSettings,
  type ReviewPlan,
  type ServerReviewCoordinates,
  type ServerReviewInvolvement,
  type ServerReviewPlan,
} from "./plan.ts";
import {
  inboxProjectFromServer,
  reviewLanguagesFromServer,
  type ReviewLanguages,
  type ServerReviewInboxProject,
  type ServerReviewLanguages,
} from "./languages.ts";
import {
  billingAccountFromServer,
  billingInvoiceFromServer,
  editorSeatsFromServer,
  paymentFormFromServer,
  paymentFormToServer,
  paymentOutcomeFromServer,
  planChangePreviewFromServer,
  planChangeToServer,
  type BillingAccount,
  type BillingInvoice,
  type EditorSeats,
  type PaymentForm,
  type PaymentFormRequest,
  type PaymentOutcome,
  type PlanChangePreview,
  type PlanChoice,
  type ServerBillingAccount,
  type ServerBillingInvoice,
  type ServerEditorSeats,
  type ServerPaymentForm,
  type ServerPaymentOutcome,
  type ServerPlanChangePreview,
} from "./billing.ts";
import { followEvents, type EventStreamOptions } from "./eventStream.ts";
import {
  conceptUsesFromServer,
  decisionFromServer,
  explainFromServer,
  lensFromServer,
  mapFromServer,
  neighboursFromServer,
  shelfFromServer,
  similarFromServer,
  type ConceptUses,
  pinnedFromServer,
  pinnedReviewFromServer,
  touchedFromServer,
  impactFromServer,
  type DecisionContextAnswer,
  type FeedTouched,
  type ImpactAnswer,
  type PinnedCollection,
  type PinnedReview,
  type PinnedItemInput,
  type RedraftResult,
  type ExplainAnswer,
  type LensQuery,
  type LensSummary,
  type MapQuery,
  type MapSummary,
  type NeighboursAnswer,
  type ServerConceptProjects,
  type Shelf,
  type ShelfQuery,
  type SimilarAnswer,
  type SimilarMode,
} from "./explore.ts";
import type {
  Concept,
  AuthTokens,
  BlockInfo,
  CallerPermissions,
  ContextCard,
  CoAuthored,
  ContextCardKind,
  ContextDeck,
  ContextOriginPage,
  ContextRuleExamples,
  ContextUses,
  RuleConsequence,
  ContextDecision,
  ContextDecisionResult,
  ContextUndo,
  ContextUndoResult,
  ContextSession,
  ContextSessionCard,
  ContextSessionEnd,
  TermProposalsResult,
  TextPlace,
  Deck,
  DeckCard,
  DeckCollections,
  DeckCounts,
  DeckGroup,
  DeckNote,
  FeedDecisions,
  FeedEntry,
  FeedPage,
  FeedQuery,
  FixCandidate,
  FixCandidates,
  FixReason,
  PendingReviewEntry,
  PendingReviewPage,
  PreReview,
  Project,
  ReviewContext,
  ReadOnlyWorkspace,
  ReviewHome,
  ReviewInboxLanguage,
  User,
  Workspace,
  ReviewContainer,
  DocumentList,
  DeckPage,
  DeckPages,
  StoryIndex,
  ContainerUnit,
} from "./types.ts";

/** A response the server answered with an error status. */
export class ApiError extends Error {
  readonly status: number;
  readonly body: unknown;

  constructor(status: number, message: string, body: unknown) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.body = body;
  }
}

/** Whether a request failed because the account of the session was deleted. */
export function isAccountDeleted(error: unknown): boolean {
  if (!(error instanceof ApiError) || error.status !== 401) return false;
  return (error.body as { code?: string } | undefined)?.code === "account_deleted";
}

/**
 * Why the server refused a read of the change contract or of a passage, or
 * nothing for any other error.
 */
export function refusalOf(error: unknown): ChangeError | undefined {
  if (!(error instanceof ApiError)) return undefined;
  const { refusal } = (error.body ?? {}) as { refusal?: ChangeError };
  return refusal?.code ? refusal : undefined;
}

/**
 * The request did not get an answer: the connection failed or was lost on
 * the way. fetch rejects only for this, and implementations reject with
 * different classes (Expo's raises a plain `Error` named "fetch failed: …"),
 * so the client raises this one for every rejected fetch.
 */
export class NetworkError extends TypeError {
  constructor(message: string, options?: { cause?: unknown }) {
    super(message);
    this.name = "NetworkError";
    // Set here rather than through the constructor's options, which not every
    // consumer's target library declares.
    if (options && "cause" in options) (this as { cause?: unknown }).cause = options.cause;
  }
}

/**
 * A read that had no answer within its bound. It is not a network error: it
 * is not tried again with the same bound, because a request that has not
 * answered in that time is taken as one that will not answer.
 */
export class RequestTimeoutError extends Error {
  readonly timeoutMs: number;
  constructor(path: string, timeoutMs: number) {
    super(`no answer to ${path} within ${timeoutMs} ms`);
    this.name = "RequestTimeoutError";
    this.timeoutMs = timeoutMs;
  }
}

/**
 * The bound on a whole read, from the request to the last byte of its answer.
 * It exists to end a request that will never answer, not to fail a slow one,
 * so it sits well above anything a person waits for: production's slowest
 * healthy read over seven days (Sentry, November 2026) was a review deck at
 * 9.2 s, and on a phone a person rarely waits half a minute for a screen. An
 * answer later than this is taken as none. Writes have no bound of their
 * own: a decision that seems lost may have landed, so a write waits for the
 * system's own request timeout.
 */
export const READ_TIMEOUT_MS = 30_000;

/**
 * The bound on a read that waits for a model call: an AI fix suggestion
 * (`fixCandidates` with `ai`). The server sets no write timeout, so the
 * limit in front of it is the load balancer's idle timeout, 60 s (the AWS
 * default; bowrain-infra's `modules/alb` does not change it), which ends a
 * request that has sent no byte for that long. This bound sits 5 s above it,
 * so a model call that outlasts the balancer ends with the balancer's answer
 * and a slower one is never cut short by the client first.
 */
export const MODEL_READ_TIMEOUT_MS = 65_000;

/** Whether an error means the server or the network could not be reached. */
export function isNetworkError(err: unknown): boolean {
  return err instanceof TypeError || (err instanceof ApiError && err.status >= 500);
}

export interface BowrainClientOptions {
  /** The server's origin, such as `https://bowrain.cloud` or `http://localhost:8080`. */
  baseUrl: string;
  /** The current access token, or null when signed out. */
  getAccessToken: () => string | null | Promise<string | null>;
  /**
   * Obtain a fresh access token after a 401, or null when the session is over.
   * Rejects when the server did not answer, and the request fails with that
   * error. Called at most once per request.
   */
  onUnauthorized?: () => Promise<string | null>;
  fetch?: typeof fetch;
  /** The bound on a whole read, in milliseconds; `READ_TIMEOUT_MS` when omitted. */
  readTimeoutMs?: number;
  /** Cancels every request this client makes, such as when the screen that asked is gone. */
  signal?: AbortSignal;
}

/** Where a project's review content lives: a workspace, a project and a stream. */
export interface ProjectScope {
  workspace: string;
  project: string;
  /** The stream (ref); `main` when omitted. */
  stream?: string;
}

export interface BowrainClient {
  readonly baseUrl: string;
  /**
   * Follows one of the server's event streams with this client's session
   * (followEvents), until the returned function is called. `path` is what
   * comes after `/api/v1`.
   */
  follow(
    path: string,
    options: Omit<EventStreamOptions, "url" | "headers" | "refresh">,
  ): () => void;
  /**
   * This client with a signal that cancels its requests, such as the one a
   * query passes when the screen that asked is gone.
   */
  with(options: { signal?: AbortSignal }): BowrainClient;
  /**
   * The URL that starts sign-in in a browser. The server brokers the OIDC flow
   * with the workspace's identity provider and redirects back with a one-time
   * code and the client's `state`, never with a token.
   */
  loginUrl(redirectUri: string, codeChallenge: string, state: string): string;
  /** Redeem the one-time code with the PKCE verifier; the tokens arrive in the response body. */
  exchangeCode(code: string, codeVerifier: string, redirectUri: string): Promise<AuthTokens>;
  refresh(refreshToken: string): Promise<AuthTokens>;
  /**
   * End the session on the server. The answer carries the identity provider's
   * sign-out URL when it has one; opening it ends the provider's own session,
   * so the next sign-in asks for an account again. A native app passes the
   * redirect its browser session waits for.
   */
  logout(opts?: { postLogoutRedirectUri?: string }): Promise<{ endSessionUrl?: string }>;
  me(): Promise<User>;
  /** Changes the signed-in person's own account; an empty name clears it. */
  updateMe(change: { name?: string }): Promise<User>;
  workspaces(): Promise<Workspace[]>;
  projects(workspace: string): Promise<Project[]>;
  permissions(workspace: string, project: string): Promise<CallerPermissions>;
  /**
   * Every language the caller may review, across workspaces, where anything
   * is waiting, most waiting first. Null from a server without the route.
   */
  reviewInbox(): Promise<ReviewInboxLanguage[] | null>;
  /**
   * The review inbox whole: the projects whose context waits for the caller,
   * then the languages. Null from a server without the route.
   */
  reviewHome(): Promise<ReviewHome | null>;
  /** One page of a project's context deck: the items nobody reviewed at their current revision. */
  contextDeck(
    workspace: string,
    project: string,
    opts?: { limit?: number; cursor?: string; kind?: ContextCardKind; coauthored?: CoAuthored },
  ): Promise<ContextDeck>;
  /** One page of the items the bulk operation `op` brought into a project, reviewed or not. */
  contextOrigin(
    workspace: string,
    project: string,
    op: string,
    opts?: { limit?: number; cursor?: string },
  ): Promise<ContextOriginPage>;
  /**
   * Up to three places a voice rule matches the project's source text, found by a
   * bounded walk. `profile` and `id` are the card's `item.profile` and `item.id`.
   */
  contextRuleExamples(
    workspace: string,
    project: string,
    rule: { profile: string; id: string },
  ): Promise<ContextRuleExamples>;
  /** Where the project's source has one of the words: how many blocks, and the first of them. */
  contextUses(workspace: string, project: string, forms: readonly string[]): Promise<ContextUses>;
  /**
   * What keeping a suggested rule does, counted over the project's main stream,
   * with the other forms of its words to ask about. `id` names the suggestion.
   */
  ruleConsequence(workspace: string, project: string, id: string): Promise<RuleConsequence>;
  /** Keep, reject or put off one context card. A refusal throws an ApiError whose body carries `code`. */
  decideContext(
    workspace: string,
    project: string,
    decision: ContextDecision,
  ): Promise<ContextDecisionResult>;
  /**
   * Put back a voice rule that the caller dropped, at its place. An undo sent
   * twice does it once. A rule that somebody wrote again since throws an
   * ApiError whose body has the code `stale`.
   */
  undoContext(workspace: string, project: string, undo: ContextUndo): Promise<ContextUndoResult>;
  /**
   * Start proposing, with AI, the term each concept of the project takes in
   * each target language that has none. The proposals arrive in the context deck.
   */
  proposeTermTranslations(workspace: string, project: string): Promise<TermProposalsResult>;
  /**
   * Start a context session: up to ten cards from the project's one queue,
   * widest reach first, held for the caller until the session ends or sits
   * idle for half an hour. A session the caller had running ends first.
   * `coauthored` deals only the cards it names, as on the deck.
   */
  startContextSession(
    workspace: string,
    project: string,
    opts?: { coauthored?: CoAuthored },
  ): Promise<ContextSession>;
  /** End a context session, release the cards it still holds, and read what it did. */
  endContextSession(
    workspace: string,
    project: string,
    session: string,
  ): Promise<ContextSessionEnd>;
  pendingReview(
    scope: ProjectScope,
    opts?: { locales?: string[]; limit?: number; offset?: number },
  ): Promise<PendingReviewPage>;
  /** The number of translations waiting for review in one language. */
  pendingCount(scope: ProjectScope, locale: string): Promise<number>;
  /**
   * One page of the review deck for a language, in the server's group order.
   * `collection` narrows it to one collection; an empty string selects the
   * blocks in no collection. `rule` narrows it to the translations with a
   * finding of one rule (a review plan rule's `key`). `pinned` narrows it to
   * a pinned collection's blocks (`pinnedReview`).
   */
  deck(
    scope: ProjectScope,
    locale: string,
    opts?: {
      limit?: number;
      cursor?: string;
      group?: DeckGroup;
      collection?: string;
      rule?: string;
      pinned?: string;
      coauthored?: CoAuthored;
    },
  ): Promise<Deck>;
  /**
   * A language's review deck split by collection, in the server's order. Null
   * from a server without the route.
   */
  deckCollections(scope: ProjectScope, locale: string): Promise<DeckCollections | null>;
  /**
   * A language's review deck by page: each component and each document with
   * its waiting count. `collection` narrows it to one collection; `sample`
   * keeps the pages a reviewer reads under the involvement Context (one page
   * in ten per collection, and every page with a failing finding). Null from
   * a server without the route.
   */
  deckPages(
    scope: ProjectScope,
    locale: string,
    opts?: { collection?: string; sample?: boolean },
  ): Promise<DeckPages | null>;
  reviewContext(scope: ProjectScope, blockId: string, locale: string): Promise<ReviewContext>;
  /** The block's container: its component, its section, or the blocks around it. */
  reviewContainer(scope: ProjectScope, blockId: string, locale: string): Promise<ReviewContainer>;
  /**
   * One page of the project's files, by name. `collection` narrows the list to
   * one collection by its id; the empty string is the files in none.
   */
  documents(
    scope: ProjectScope,
    opts?: { collection?: string; offset?: number; limit?: number },
  ): Promise<DocumentList>;
  /**
   * Read a place in its document (`kapi.passage/v1`): the text around it, or a
   * stretch of the document. For a place that is not there the server refuses,
   * and `refusalOf` says why.
   */
  readPassage(scope: ProjectScope, request: PassageRequest): Promise<Passage>;
  /** The story index of a collection's preview host, read through the server. */
  storyIndex(scope: ProjectScope, collectionId: string): Promise<StoryIndex>;
  /** One concept of the workspace terms store, with its terms in every language. */
  concept(workspace: string, conceptId: string): Promise<Concept>;
  /** The project's review plan for the caller. */
  reviewPlan(scope: ProjectScope): Promise<ReviewPlan>;
  /**
   * The project's coordinates map: products by channels, with blocks, voices
   * and coverage per target language, and what changed since the last
   * confirmation.
   */
  reviewCoordinates(scope: ProjectScope): Promise<ReviewCoordinates>;
  /**
   * Confirms the project's coordinates as the plan lists them, and records
   * them as the team's baseline for later changes.
   */
  confirmCoordinates(scope: ProjectScope): Promise<void>;
  /** Sets how much the project's reviewers can be involved. */
  setInvolvement(scope: ProjectScope, involvement: ReviewInvolvement): Promise<void>;
  /** The project's involvement, its overrides at points, and the axes they may name. */
  reviewInvolvement(scope: ProjectScope): Promise<ReviewInvolvementSettings>;
  /**
   * Replaces the project's involvement overrides. The server checks each
   * point against the project's collections and answers the saved settings.
   */
  setInvolvementOverrides(
    scope: ProjectScope,
    overrides: { coordinates: Record<string, string>; involvement: ReviewInvolvement }[],
  ): Promise<ReviewInvolvementSettings>;
  /**
   * The plan's last step: establishes every waiting translation that clears
   * every bar, recorded with the reason "review_policy". The server refuses
   * (409) once the first pass is taken and the context is still open.
   */
  settlePlan(
    scope: ProjectScope,
    locales: string[],
  ): Promise<{ approved: number; skipped: number; firstPass: boolean }>;
  /** Starts a scan of the project for candidate terms. */
  startTermScan(scope: ProjectScope): Promise<PlanScan>;
  /** The languages the person follows in a project, the ones they may follow, and the project's own. */
  reviewLanguages(workspace: string, project: string): Promise<ReviewLanguages>;
  /**
   * Saves the languages the person follows in a project. The server refuses
   * (400) a language the person may not review; an empty list follows none.
   */
  setFollowedLanguages(
    workspace: string,
    project: string,
    followed: string[],
  ): Promise<ReviewLanguages>;
  /**
   * Turns one of the project's target languages on or off. The server files
   * it as a recipe change the next sync applies, and needs manage_project.
   */
  setProjectLanguage(
    workspace: string,
    project: string,
    locale: string,
    enabled: boolean,
  ): Promise<ReviewLanguages>;
  /** Establishes every waiting translation that clears every bar, in the languages given. */
  approvePassing(
    scope: ProjectScope,
    locales: string[],
  ): Promise<{ approved: number; skipped: number }>;
  /** Ready-made fixes for one card, or null when the server has no such route. */
  fixCandidates(
    scope: ProjectScope,
    card: Pick<DeckCard, "blockId" | "locale">,
    opts?: { reason?: FixReason; ai?: boolean },
  ): Promise<FixCandidates | null>;
  /** Send a change set. A refusal answers with its result, not an exception. */
  applyChanges(scope: ProjectScope, set: ChangeSet): Promise<ChangeResult>;
  /**
   * One page of an item's blocks as a change set addresses them: each block's
   * reference, the revision to send as `if_match`, its text and its
   * translations. `doc` names the item by its path. A page holds `limit`
   * blocks, 100 when none is given and at most 1000; `next` continues the
   * read. A refusal throws an ApiError whose body carries `code` and the
   * `refusal` (409 `stale` for a cursor from an item that has changed since).
   */
  readChanges(scope: ProjectScope, request: ReadRequest): Promise<ReadPage>;
  /** What the stream accepts for a format, named or as an item's format. */
  describeChanges(scope: ProjectScope, request: DescribeRequest): Promise<FormatDescription>;
  /**
   * The recorded changes to one translation, most recent first. `limit` is 50
   * when none is given and at most 500.
   */
  changeHistory(scope: ProjectScope, request: HistoryRequest): Promise<EditionHistory>;
  /** One page of a project's feed, newest first. */
  feed(workspace: string, project: string, query?: FeedQuery): Promise<FeedPage>;
  /** The decisions a review entry of the feed counts, newest first. */
  feedDecisions(workspace: string, project: string, entry: string): Promise<FeedDecisions>;
  /** Concepts whose terms match a search, in the project's terms (`GET /:ws/concepts?q=`). */
  searchConcepts(workspace: string, project: string, q: string, limit?: number): Promise<Concept[]>;
  /** A concept's recorded uses in one project (`GET /:ws/context/concepts/:cid/projects`). */
  conceptUses(workspace: string, project: string, conceptId: string): Promise<ConceptUses>;
  /**
   * The project's points, one point by file or kind, or a slice of its files
   * grouped by an axis within filters (`GET /:ws/:id/context/map`).
   */
  contextMap(scope: ProjectScope, q?: MapQuery): Promise<MapSummary>;
  /** The project laid out by one kind of node, within the map's filters (`kapi context map --lens`). */
  contextLens(scope: ProjectScope, q: LensQuery): Promise<LensSummary>;
  /** What one node links to, one shelf per relation; `node` is written `kind:id`. */
  contextNeighbours(scope: ProjectScope, node: string, q?: ShelfQuery): Promise<NeighboursAnswer>;
  /** One page of one shelf of a node. */
  contextShelf(scope: ProjectScope, node: string, relation: string, offset: number): Promise<Shelf>;
  /** The blocks like a block, strongest first; a wording match is approximate. */
  contextSimilar(
    scope: ProjectScope,
    block: string,
    mode: SimilarMode,
    limit?: number,
  ): Promise<SimilarAnswer>;
  /** How governance resolved for a block, by its content key, or a file. */
  contextExplain(
    scope: ProjectScope,
    subject: { block: string } | { path: string },
  ): Promise<ExplainAnswer>;
  /** The context a decision was made in, beside the context now; `decision` is document|unit|variant. */
  contextDecision(scope: ProjectScope, decision: string): Promise<DecisionContextAnswer>;
  /**
   * What a feed entry touched (`GET /:ws/:id/feed/:entry/touched`): a page of
   * node references, each block with its source and its translations.
   */
  feedTouched(
    workspace: string,
    project: string,
    entry: string,
    q?: { limit?: number; offset?: number },
  ): Promise<FeedTouched>;
  /** Draft one block again into one language (`POST /:ws/:id/context/redraft`). */
  redraft(
    scope: ProjectScope,
    req: { decision: string } | { block: string; locale: string; document?: string },
  ): Promise<RedraftResult>;
  /** What a term rule change would do (`GET /:ws/:id/context/impact?kind=term_rule`). */
  impactOfTermRule(
    scope: ProjectScope,
    change: { term: string; replacement: string; locale?: string },
  ): Promise<ImpactAnswer>;
  /** The project's pinned collections, every one shared with the team. */
  pinnedCollections(scope: ProjectScope): Promise<PinnedCollection[]>;
  createPinned(
    scope: ProjectScope,
    input: { name: string; description?: string; items?: PinnedItemInput[] },
  ): Promise<PinnedCollection>;
  renamePinned(
    scope: ProjectScope,
    id: string,
    input: { name: string; description?: string },
  ): Promise<PinnedCollection>;
  deletePinned(scope: ProjectScope, id: string): Promise<void>;
  pin(scope: ProjectScope, id: string, items: PinnedItemInput[]): Promise<PinnedCollection>;
  /** Unpins nodes named `kind:id`. */
  unpin(scope: ProjectScope, id: string, refs: string[]): Promise<PinnedCollection>;
  /**
   * A pinned collection as a review batch: its block set and what waits in
   * each language the caller may review. Open it with `deck(…, { pinned })`.
   */
  pinnedReview(scope: ProjectScope, id: string): Promise<PinnedReview>;
  /** The workspace's paid plan, next payment and card. The owner only, like each call about payments. */
  billingAccount(workspace: string): Promise<BillingAccount>;
  /** The newest invoices of the workspace. */
  billingInvoices(workspace: string): Promise<BillingInvoice[]>;
  /** The workspace's editors and its seats. Each member may read it. */
  editorSeats(workspace: string): Promise<EditorSeats>;
  /** What a plan with its seats costs, and when it starts. Nothing changes. */
  previewPlanChange(workspace: string, choice: PlanChoice): Promise<PlanChangePreview>;
  /**
   * Makes the change that a preview showed. `startNow` is the person's request for a start
   * before the days for a withdrawal are over, which the server needs for more seats.
   */
  changePlan(
    workspace: string,
    confirmed: PlanChangePreview,
    startNow: boolean,
  ): Promise<PaymentOutcome>;
  /** Ends the plan at the end of the paid period. */
  cancelPlan(workspace: string): Promise<PaymentOutcome>;
  /** Undoes a cancellation and a change that has not started. */
  keepPlan(workspace: string): Promise<PaymentOutcome>;
  /** Pays the open invoice with the workspace's card. */
  payInvoice(workspace: string): Promise<PaymentOutcome>;
  /**
   * Opens a payment form. A bank that asks for a confirmation on a page of its
   * own sends the person back to `returnUrl`, in which Stripe replaces
   * `{CHECKOUT_SESSION_ID}` with the id of the form. Every form but the one for a card
   * needs `startNow`, as for changePlan.
   */
  openPayment(
    workspace: string,
    request: PaymentFormRequest,
    returnUrl: string,
    startNow: boolean,
  ): Promise<PaymentForm>;
  /** Applies a payment form that the person completed. */
  finishPayment(workspace: string, id: string): Promise<PaymentOutcome>;
}

const DEFAULT_STREAM = "main";

/** Paths of the review endpoints (the "API for the first version" section of the design note). */
export const ROUTES = {
  deck: (s: ProjectScope) => `/${enc(s.workspace)}/${enc(s.project)}/review-deck/${stream(s)}`,
  deckCollections: (s: ProjectScope) =>
    `/${enc(s.workspace)}/${enc(s.project)}/review-deck/${stream(s)}/collections`,
  fixCandidates: (s: ProjectScope, blockId: string) =>
    `/${enc(s.workspace)}/${enc(s.project)}/blocks/${stream(s)}/${enc(blockId)}/fix-candidates`,
  changes: (s: ProjectScope) =>
    `/${enc(s.workspace)}/projects/${enc(s.project)}/streams/${stream(s)}/changes`,
  changesRead: (s: ProjectScope, verb: "read" | "describe" | "history") =>
    `/${enc(s.workspace)}/projects/${enc(s.project)}/streams/${stream(s)}/changes/${verb}`,
  feed: (workspace: string, project: string) => `/${enc(workspace)}/${enc(project)}/feed`,
  workspaceFeed: (workspace: string) => `/${enc(workspace)}/feed`,
  contextDeck: (workspace: string, project: string) =>
    `/${enc(workspace)}/${enc(project)}/context/deck`,
  ruleConsequence: (workspace: string, project: string) =>
    `/${enc(workspace)}/${enc(project)}/rules/main/decide/consequence`,
  contextSessions: (workspace: string, project: string) =>
    `/${enc(workspace)}/${enc(project)}/context/sessions`,
  contextNav: (s: ProjectScope, verb: string) =>
    `/${enc(s.workspace)}/${enc(s.project)}/context/${verb}`,
  pinned: (s: ProjectScope) => `/${enc(s.workspace)}/${enc(s.project)}/context/pinned`,
  billing: (workspace: string, path: string) => `/${enc(workspace)}/billing/${path}`,
};

/**
 * A feed entry in the kinds this client renders: a server that predates
 * stream activity sends it as convergence_run.
 */
export function normalizeFeedEntry(e: FeedEntry): FeedEntry {
  return e.kind === "convergence_run" ? { ...e, kind: "convergence_activity" } : e;
}

/** The query string of a feed request; `coordinate` repeats once per axis. */
export function feedQueryString(q: FeedQuery = {}): string {
  const parts: string[] = [];
  const add = (k: string, v: string | number | undefined) => {
    if (v !== undefined && v !== "") parts.push(`${enc(k)}=${enc(String(v))}`);
  };
  // A stream's convergence activity is filtered under the kind every server
  // knows, convergence_run; a server that knows both lists them as one.
  add(
    "kind",
    q.kinds?.map((k) => (k === "convergence_activity" ? "convergence_run" : k)).join(","),
  );
  add("project_id", q.project);
  add("locale", q.locale);
  for (const [axis, value] of Object.entries(q.coordinates ?? {}))
    add("coordinate", `${axis}:${value}`);
  add("actor", q.actor);
  add("actor_kind", q.actorKind);
  add("since", q.since);
  add("until", q.until);
  add("cursor", q.cursor);
  add("limit", q.limit);
  // The kinds this client knows beyond the ones every client knows.
  add("known", "convergence_activity");
  return parts.length ? `?${parts.join("&")}` : "";
}

function enc(s: string): string {
  return encodeURIComponent(s);
}

function stream(s: ProjectScope): string {
  return enc(s.stream || DEFAULT_STREAM);
}

/**
 * A query string of the parameters that have a value. A caller that keeps its
 * parameters as JSON reads an undefined one in a list back as null, such as the
 * cursor of a first page, so null counts as no value here too.
 */
function query(params: Record<string, string | number | null | undefined>): string {
  const q = Object.entries(params)
    .filter(([, v]) => v !== undefined && v !== null && v !== "")
    .map(([k, v]) => `${enc(k)}=${enc(String(v))}`)
    .join("&");
  return q ? `?${q}` : "";
}

export function createBowrainClient(opts: BowrainClientOptions): BowrainClient {
  const baseUrl = opts.baseUrl.replace(/\/+$/, "");
  const api = `${baseUrl}/api/v1`;
  const rawFetch = opts.fetch ?? fetch;

  /** fetch, with a rejection raised as a NetworkError; an abort the caller asked for stays as it is. */
  async function doFetch(url: string, init: RequestInit): Promise<Response> {
    try {
      return await rawFetch(url, init);
    } catch (err) {
      if (init.signal?.aborted) throw err;
      throw new NetworkError(err instanceof Error ? err.message : String(err), { cause: err });
    }
  }

  const readTimeout = opts.readTimeoutMs ?? READ_TIMEOUT_MS;
  /**
   * The body of an answer, read as text. A connection lost while the body
   * arrives is the same failure as one lost before the answer: the server may
   * have acted, and the caller learns nothing. So it raises a NetworkError,
   * as doFetch does; an abort the caller asked for stays as it is.
   */
  async function readText(res: Response, init: RequestInit): Promise<string> {
    try {
      return await res.text();
    } catch (err) {
      if (init.signal?.aborted) throw err;
      throw new NetworkError(err instanceof Error ? err.message : String(err), { cause: err });
    }
  }

  async function send(
    path: string,
    init: RequestInit = {},
    accept: (status: number) => boolean = (s) => s >= 200 && s < 300,
    timeoutMs?: number,
  ): Promise<{ status: number; body: unknown }> {
    // One controller ends the request when the caller's signal aborts or the
    // bound passes. The bound covers the whole request, the body included, so
    // an answer that stalls halfway ends too.
    const abort = new AbortController();
    const caller = opts.signal;
    const onCallerAbort = () => abort.abort(caller?.reason);
    if (caller?.aborted) onCallerAbort();
    else caller?.addEventListener("abort", onCallerAbort);
    let timedOut = false;
    const timer =
      timeoutMs === undefined
        ? undefined
        : setTimeout(() => {
            timedOut = true;
            abort.abort();
          }, timeoutMs);
    try {
      const attempt = async (token: string | null) => {
        const headers: Record<string, string> = { Accept: "application/json" };
        if (init.body) headers["Content-Type"] = "application/json";
        if (token) headers.Authorization = `Bearer ${token}`;
        return doFetch(`${api}${path}`, { ...init, headers, signal: abort.signal });
      };
      let res = await attempt(await opts.getAccessToken());
      if (res.status === 401 && opts.onUnauthorized) {
        const fresh = await opts.onUnauthorized();
        if (fresh) res = await attempt(fresh);
      }
      const text = await readText(res, { signal: abort.signal });
      let body: unknown = undefined;
      if (text) {
        try {
          body = JSON.parse(text);
        } catch {
          body = text;
        }
      }
      if (!accept(res.status)) {
        const message =
          (body as { error?: string } | undefined)?.error ??
          `request failed with status ${res.status}`;
        throw new ApiError(res.status, message, body);
      }
      return { status: res.status, body };
    } catch (err) {
      if (timedOut && timeoutMs !== undefined) throw new RequestTimeoutError(path, timeoutMs);
      throw err;
    } finally {
      if (timer !== undefined) clearTimeout(timer);
      caller?.removeEventListener("abort", onCallerAbort);
    }
  }

  async function postTokens(path: string, payload: object, failure: string): Promise<AuthTokens> {
    const init: RequestInit = {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify(payload),
    };
    const res = await doFetch(`${api}${path}`, init);
    const text = await readText(res, init);
    let body: AuthTokens | undefined;
    try {
      body = text ? (JSON.parse(text) as AuthTokens) : undefined;
    } catch {
      body = undefined;
    }
    if (!res.ok || !body?.access_token) throw new ApiError(res.status, failure, body);
    return body;
  }

  /**
   * A read, bounded by `timeoutMs`: the read timeout unless the request
   * declares a bound of its own, as a read that waits for a model does.
   */
  async function get<T>(path: string, timeoutMs: number = readTimeout): Promise<T> {
    return (await send(path, {}, undefined, timeoutMs)).body as T;
  }

  // A read whose request is a body: bounded like a GET, answered or thrown
  // the same way.
  async function post(path: string, request: unknown): Promise<unknown> {
    return (
      await send(path, { method: "POST", body: JSON.stringify(request) }, undefined, readTimeout)
    ).body;
  }

  // A change of the paid plan. It has no time limit, because the payment may be
  // made after the client has stopped waiting.
  async function billing(workspace: string, path: string, request: unknown = {}) {
    const { body } = await send(ROUTES.billing(workspace, path), {
      method: "POST",
      body: JSON.stringify(request),
    });
    return paymentOutcomeFromServer(body as ServerPaymentOutcome);
  }

  const client: BowrainClient = {
    baseUrl,

    async billingAccount(ws) {
      return billingAccountFromServer(
        await get<ServerBillingAccount>(ROUTES.billing(ws, "account")),
      );
    },

    async billingInvoices(ws) {
      const body = await get<{ invoices?: ServerBillingInvoice[] }>(ROUTES.billing(ws, "invoices"));
      return (body.invoices ?? []).map(billingInvoiceFromServer);
    },

    async editorSeats(ws) {
      return editorSeatsFromServer(await get<ServerEditorSeats>(ROUTES.billing(ws, "editors")));
    },

    async previewPlanChange(ws, { plan, seats }) {
      return planChangePreviewFromServer(
        (await post(ROUTES.billing(ws, "preview"), { plan, seats })) as ServerPlanChangePreview,
      );
    },

    changePlan: (ws, confirmed, startNow) =>
      billing(ws, "change", planChangeToServer(confirmed, startNow)),
    cancelPlan: (ws) => billing(ws, "cancel"),
    keepPlan: (ws) => billing(ws, "keep"),
    payInvoice: (ws) => billing(ws, "pay"),
    finishPayment: (ws, id) => billing(ws, "payments/finish", { id }),

    async openPayment(ws, request, returnUrl, startNow) {
      const { body } = await send(ROUTES.billing(ws, "payments"), {
        method: "POST",
        body: JSON.stringify(paymentFormToServer(request, returnUrl, startNow)),
      });
      return paymentFormFromServer(body as ServerPaymentForm);
    },

    with: (o) => createBowrainClient({ ...opts, ...o }),

    follow: (path, options) =>
      followEvents({
        ...options,
        url: `${api}${path}`,
        headers: async (): Promise<Record<string, string>> => {
          const token = await opts.getAccessToken();
          return token ? { Authorization: `Bearer ${token}` } : {};
        },
        refresh: async () => Boolean(await opts.onUnauthorized?.()),
      }),

    loginUrl(redirectUri, codeChallenge, state) {
      return `${api}/auth/desktop/login${query({
        redirect_uri: redirectUri,
        code_challenge: codeChallenge,
        code_challenge_method: "S256",
        state,
        response_mode: "code",
      })}`;
    },

    exchangeCode(code, codeVerifier, redirectUri) {
      return postTokens(
        "/auth/desktop/token",
        { code, code_verifier: codeVerifier, redirect_uri: redirectUri },
        "the sign-in code was not accepted",
      );
    },

    refresh(refreshToken) {
      return postTokens(
        "/auth/refresh",
        { refresh_token: refreshToken },
        "the session could not be refreshed",
      );
    },

    async logout(o = {}) {
      const init: RequestInit = { method: "POST" };
      if (o.postLogoutRedirectUri) {
        init.body = JSON.stringify({ post_logout_redirect_uri: o.postLogoutRedirectUri });
      }
      const { status, body } = await send("/auth/logout", init, () => true);
      const url = (body as { end_session_url?: unknown } | undefined)?.end_session_url;
      return status === 200 && typeof url === "string" && url !== "" ? { endSessionUrl: url } : {};
    },

    me: () => get<User>("/auth/me"),
    async updateMe(change) {
      const { body } = await send("/auth/me", { method: "PATCH", body: JSON.stringify(change) });
      return body as User;
    },
    workspaces: () => get<Workspace[]>("/workspaces"),
    projects: (ws) => get<Project[]>(`/${enc(ws)}/projects`),
    permissions: (ws, pid) => get<CallerPermissions>(`/${enc(ws)}/${enc(pid)}/permissions`),

    async reviewInbox() {
      const home = await client.reviewHome();
      return home ? home.languages : null;
    },

    async reviewHome() {
      try {
        const body = await get<
          Partial<Omit<ReviewHome, "projects" | "readOnly">> & {
            projects?: ServerReviewInboxProject[] | null;
            read_only?: ReadOnlyWorkspace[] | null;
          }
        >("/auth/me/review");
        return {
          context: body.context ?? [],
          languages: body.languages ?? [],
          sources: body.sources ?? [],
          projects: (body.projects ?? []).map(inboxProjectFromServer),
          readOnly: body.read_only ?? [],
        };
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return null;
        throw err;
      }
    },

    async contextDeck(ws, pid, o = {}) {
      const deck = await get<ContextDeck>(
        `${ROUTES.contextDeck(ws, pid)}${query({ mode: "pending", limit: o.limit, cursor: o.cursor, kind: o.kind, coauthored: o.coauthored })}`,
      );
      return {
        ...deck,
        counts: {
          ...deck.counts,
          proposed: deck.counts?.proposed ?? 0,
          mine: deck.counts?.mine ?? 0,
        },
        cards: (deck.cards ?? []).map(contextCard),
        next_cursor: deck.next_cursor || undefined,
      };
    },

    async contextOrigin(ws, pid, op, o = {}) {
      const page = await get<ContextOriginPage>(
        `${ROUTES.contextDeck(ws, pid)}/origins/${enc(op)}${query({ limit: o.limit, cursor: o.cursor })}`,
      );
      return {
        ...page,
        cards: (page.cards ?? []).map(contextCard),
        next_cursor: page.next_cursor || undefined,
      };
    },

    async contextRuleExamples(ws, pid, rule) {
      const out = await get<ContextRuleExamples>(
        `${ROUTES.contextDeck(ws, pid)}/examples${query({ profile: rule.profile, id: rule.id })}`,
      );
      return { ...out, examples: out.examples ?? [] };
    },

    async contextUses(ws, pid, forms) {
      const r = await send(`/${enc(ws)}/${enc(pid)}/context/uses`, {
        method: "POST",
        body: JSON.stringify({ forms }),
      });
      const out = r.body as ContextUses;
      return { ...out, places: out.places ?? [] };
    },

    ruleConsequence(ws, pid, id) {
      return send(ROUTES.ruleConsequence(ws, pid), {
        method: "POST",
        body: JSON.stringify({ id }),
      }).then((r) => r.body as RuleConsequence);
    },

    decideContext(ws, pid, decision) {
      return send(`${ROUTES.contextDeck(ws, pid)}/decide`, {
        method: "POST",
        body: JSON.stringify(decision),
      }).then((r) => r.body as ContextDecisionResult);
    },

    undoContext(ws, pid, undo) {
      return send(`${ROUTES.contextDeck(ws, pid)}/undo`, {
        method: "POST",
        body: JSON.stringify(undo),
      }).then((r) => r.body as ContextUndoResult);
    },

    proposeTermTranslations(ws, pid) {
      return send(`/${enc(ws)}/${enc(pid)}/context/term-proposals`, { method: "POST" }).then(
        (r) => r.body as TermProposalsResult,
      );
    },

    async startContextSession(ws, pid, o = {}) {
      const r = await send(
        `${ROUTES.contextSessions(ws, pid)}${query({ coauthored: o.coauthored })}`,
        {
          method: "POST",
        },
      );
      const body = r.body as ContextSession;
      return {
        ...body,
        cards: (body.cards ?? []).map(sessionCard),
        since: body.since
          ? { ...body.since, added: body.since.added ?? [], grew: body.since.grew ?? [] }
          : undefined,
        waiting: body.waiting ?? 0,
        held_by_others: body.held_by_others ?? 0,
      };
    },

    async endContextSession(ws, pid, sid) {
      const r = await send(`${ROUTES.contextSessions(ws, pid)}/${enc(sid)}/end`, {
        method: "POST",
      });
      return r.body as ContextSessionEnd;
    },

    pendingReview(scope, o = {}) {
      return get<PendingReviewPage>(
        `/${enc(scope.workspace)}/${enc(scope.project)}/pending-review/${stream(scope)}${query({
          locales: o.locales?.join(","),
          limit: o.limit,
          offset: o.offset,
        })}`,
      );
    },

    async pendingCount(scope, locale) {
      const page = await client.pendingReview(scope, { locales: [locale], limit: 1 });
      return page.total;
    },

    async deck(scope, locale, o = {}) {
      try {
        const body = await get<ServerDeck>(
          `${ROUTES.deck(scope)}${query({ locale, limit: o.limit, cursor: o.cursor, group: o.group, rule: o.rule, pinned: o.pinned, coauthored: o.coauthored })}${
            o.collection === undefined ? "" : `&collection=${enc(o.collection)}`
          }`,
        );
        return deckFromServer(body, locale);
      } catch (err) {
        if (!(err instanceof ApiError) || (err.status !== 404 && err.status !== 405)) throw err;
      }
      // A server without the deck route: the pending-review queue, in the
      // server's order, ungrouped and on one page. That queue has no
      // collection filter, so a collection's deck reads as empty.
      if (o.cursor || o.collection !== undefined || o.rule || o.pinned || o.coauthored)
        return { locale, cards: [], total: 0, ordered: false };
      const page = await client.pendingReview(scope, { locales: [locale], limit: o.limit ?? 200 });
      return {
        locale,
        cards: page.entries.flatMap((e) => {
          const card = cardFromEntry(e);
          return card ? [card] : [];
        }),
        total: page.total,
        ordered: false,
      };
    },

    async deckCollections(scope, locale) {
      try {
        return await get<DeckCollections>(`${ROUTES.deckCollections(scope)}${query({ locale })}`);
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return null;
        throw err;
      }
    },

    async deckPages(scope, locale, o = {}) {
      try {
        const body = await get<ServerDeckPages>(
          `/${enc(scope.workspace)}/${enc(scope.project)}/review-deck/${stream(scope)}/pages${query({ locale })}${
            o.collection === undefined ? "" : `&collection=${enc(o.collection)}`
          }${o.sample ? "&sample=true" : ""}`,
        );
        return deckPagesFromServer(body, locale);
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return null;
        throw err;
      }
    },

    reviewContext(scope, blockId, locale) {
      return get<ReviewContext>(
        `/${enc(scope.workspace)}/${enc(scope.project)}/blocks/${stream(scope)}/${enc(blockId)}/review-context${query(
          { target_locale: locale },
        )}`,
      );
    },

    async reviewContainer(scope, blockId, locale) {
      const body = await get<ServerContainer>(
        `/${enc(scope.workspace)}/${enc(scope.project)}/blocks/${stream(scope)}/${enc(blockId)}/container${query(
          { target_locale: locale },
        )}`,
      );
      return containerFromServer(body);
    },

    async documents(scope, o = {}) {
      const limit = o.limit ?? DOCUMENTS_PAGE_SIZE;
      const offset = o.offset ?? 0;
      const body = await get<ServerDocumentList>(
        `/${enc(scope.workspace)}/${enc(scope.project)}/dashboard/${stream(scope)}${query({
          collection: o.collection,
          ungrouped: o.collection === "" ? 1 : undefined,
          sort: "name",
          limit,
          offset,
        })}`,
      );
      return documentListOf(body, offset);
    },

    async readPassage(scope, request) {
      return (await post(
        `/${enc(scope.workspace)}/projects/${enc(scope.project)}/streams/${stream(scope)}/passages/read`,
        request,
      )) as Passage;
    },

    storyIndex(scope, collectionId) {
      return get<StoryIndex>(
        `/${enc(scope.workspace)}/${enc(scope.project)}/collections/${stream(scope)}/${enc(collectionId)}/preview/index`,
      );
    },

    async reviewPlan(scope) {
      return planFromServer(
        await get<ServerReviewPlan>(
          `/${enc(scope.workspace)}/${enc(scope.project)}/review/plan${query({ stream: scope.stream })}`,
        ),
      );
    },

    async reviewCoordinates(scope) {
      return coordinatesFromServer(
        await get<ServerReviewCoordinates>(
          `/${enc(scope.workspace)}/${enc(scope.project)}/review/coordinates${query({ stream: scope.stream })}`,
        ),
      );
    },

    async confirmCoordinates(scope) {
      await send(`/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/coordinates`, {
        method: "POST",
      });
    },

    async setInvolvement(scope, involvement) {
      await send(`/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/involvement`, {
        method: "PUT",
        body: JSON.stringify({ involvement }),
      });
    },

    async reviewInvolvement(scope) {
      return reviewInvolvementFromServer(
        await get<ServerReviewInvolvement>(
          `/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/involvement`,
        ),
      );
    },

    async setInvolvementOverrides(scope, overrides) {
      const { body } = await send(
        `/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/involvement/overrides`,
        { method: "PUT", body: JSON.stringify({ overrides }) },
      );
      return reviewInvolvementFromServer(body as ServerReviewInvolvement);
    },

    async settlePlan(scope, locales) {
      const { body } = await send(
        `/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/settle`,
        { method: "POST", body: JSON.stringify({ stream: scope.stream, locales }) },
      );
      const r = body as { approved?: number; skipped?: number; first_pass?: boolean } | undefined;
      return {
        approved: r?.approved ?? 0,
        skipped: r?.skipped ?? 0,
        firstPass: r?.first_pass ?? false,
      };
    },

    async startTermScan(scope) {
      const { body } = await send(
        `/${enc(scope.workspace)}/${enc(scope.project)}/review/plan/scan`,
        { method: "POST" },
      );
      return planScanFromServer((body as { scan: Parameters<typeof planScanFromServer>[0] }).scan);
    },

    async reviewLanguages(ws, pid) {
      return reviewLanguagesFromServer(
        await get<ServerReviewLanguages>(`/${enc(ws)}/${enc(pid)}/review/languages`),
      );
    },

    async setFollowedLanguages(ws, pid, followed) {
      const { body } = await send(`/${enc(ws)}/${enc(pid)}/review/languages`, {
        method: "PUT",
        body: JSON.stringify({ followed }),
      });
      return reviewLanguagesFromServer(body as ServerReviewLanguages);
    },

    async setProjectLanguage(ws, pid, locale, enabled) {
      const { body } = await send(`/${enc(ws)}/${enc(pid)}/review/languages/project`, {
        method: "POST",
        body: JSON.stringify({ locale, enabled }),
      });
      return reviewLanguagesFromServer(body as ServerReviewLanguages);
    },

    async approvePassing(scope, locales) {
      const { body } = await send(
        `/${enc(scope.workspace)}/${enc(scope.project)}/review/approve-passing`,
        { method: "POST", body: JSON.stringify({ stream: scope.stream, locales }) },
      );
      const r = body as { approved?: number; skipped?: number } | undefined;
      return { approved: r?.approved ?? 0, skipped: r?.skipped ?? 0 };
    },

    async concept(workspace, conceptId) {
      return conceptFromServer(
        await get<ServerConcept>(`/${enc(workspace)}/concepts/${enc(conceptId)}`),
      );
    },

    async fixCandidates(scope, card, o = {}) {
      try {
        const body = await get<ServerFixCandidates>(
          `${ROUTES.fixCandidates(scope, card.blockId)}${query({
            locale: card.locale,
            reason: o.reason,
            ai: o.ai ? "true" : undefined,
          })}`,
          o.ai ? MODEL_READ_TIMEOUT_MS : readTimeout,
        );
        return fixesFromServer(body);
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return null;
        throw err;
      }
    },

    async applyChanges(scope, set) {
      // The change route answers a refusal with its result and the refusal's
      // status (409 stale, 422 guard, 403 not permitted), so every status with
      // a result body is an answer.
      const { status, body } = await send(
        ROUTES.changes(scope),
        { method: "POST", body: JSON.stringify(set) },
        (s) => s < 500 && s !== 401,
      );
      if (!isChangeResult(body)) {
        const message =
          (body as { error?: string } | undefined)?.error ?? "the change was not accepted";
        throw new ApiError(status, message, body);
      }
      return body;
    },

    async readChanges(scope, request) {
      return (await post(ROUTES.changesRead(scope, "read"), request)) as ReadPage;
    },

    async describeChanges(scope, request) {
      return (await post(ROUTES.changesRead(scope, "describe"), request)) as FormatDescription;
    },

    async changeHistory(scope, request) {
      return (await post(ROUTES.changesRead(scope, "history"), request)) as EditionHistory;
    },

    async feed(ws, pid, q) {
      const page = await get<FeedPage>(`${ROUTES.feed(ws, pid)}${feedQueryString(q)}`);
      return {
        entries: (page.entries ?? []).map(normalizeFeedEntry),
        next_cursor: page.next_cursor || undefined,
      };
    },

    async feedDecisions(ws, pid, entry) {
      const body = await get<ServerFeedDecisions>(
        `${ROUTES.feed(ws, pid)}/${enc(entry)}/decisions`,
      );
      return {
        locale: body.locale,
        bulkApproved: body.bulk_approved ?? 0,
        decisions: (body.decisions ?? []).map((d) => ({
          card: cardFromServer(d.card),
          decision: d.decision,
          at: d.at,
          note: d.note || undefined,
          reasons: d.reasons ?? [],
          agentHost: d.agent_host || undefined,
          current: d.current,
          canUndo: d.can_undo,
        })),
      };
    },

    async searchConcepts(ws, pid, q, limit = 20) {
      const body = await get<{ concepts?: ServerConcept[] | null }>(
        `/${enc(ws)}/concepts${query({ q, project: pid, limit })}`,
      );
      return (body?.concepts ?? []).map(conceptFromServer);
    },

    async conceptUses(ws, pid, conceptId) {
      return conceptUsesFromServer(
        await get<ServerConceptProjects>(
          `/${enc(ws)}/context/concepts/${enc(conceptId)}/projects${query({ project: pid, limit: 50 })}`,
        ),
      );
    },

    async contextMap(scope, q = {}) {
      const slice = q.groupBy !== undefined || (q.where?.length ?? 0) > 0;
      const zoom = !slice && q.point !== undefined;
      // Each filter is its own `where=axis=value` parameter.
      const where = slice
        ? (q.where ?? []).map((f) => `&where=${enc(`${f.axis}=${f.value}`)}`).join("")
        : "";
      const base = query({
        stream: scope.stream,
        zoom: zoom ? "true" : undefined,
        point: zoom ? q.point : undefined,
        by: zoom ? q.by : undefined,
        group_by: slice ? q.groupBy : undefined,
      });
      const qs = where ? (base ? base + where : `?${where.slice(1)}`) : base;
      return mapFromServer(await get<MapSummary>(`${ROUTES.contextNav(scope, "map")}${qs}`));
    },

    async contextLens(scope, q) {
      const base = query({
        lens: q.lens,
        stream: scope.stream,
        group_by: q.groupBy,
        period: q.period,
        periods: q.periods,
        limit: q.limit,
      });
      // Each filter is its own `where=axis=value` parameter, as the map takes them.
      const where = (q.where ?? []).map((f) => `&where=${enc(`${f.axis}=${f.value}`)}`).join("");
      return lensFromServer(
        await get<LensSummary>(`${ROUTES.contextNav(scope, "lens")}${base}${where}`),
        q.lens,
      );
    },

    async contextNeighbours(scope, node, q = {}) {
      return neighboursFromServer(
        await get<NeighboursAnswer>(
          `${ROUTES.contextNav(scope, "neighbours")}${query({
            node,
            stream: scope.stream,
            relation: q.relation,
            limit: q.limit,
            offset: q.offset || undefined,
          })}`,
        ),
      );
    },

    async contextShelf(scope, node, relation, offset) {
      const ans = await client.contextNeighbours(scope, node, { relation, offset });
      return shelfFromServer(ans.shelves.find((sh) => sh.relation === relation));
    },

    async contextSimilar(scope, block, mode, limit) {
      return similarFromServer(
        await get<SimilarAnswer>(
          `${ROUTES.contextNav(scope, "similar")}${query({ block, mode, stream: scope.stream, limit })}`,
        ),
        mode,
      );
    },

    async contextExplain(scope, subject) {
      return explainFromServer(
        await get<ExplainAnswer>(
          `${ROUTES.contextNav(scope, "explain")}${query({
            ...("block" in subject ? { block: subject.block } : { path: subject.path }),
            stream: scope.stream,
          })}`,
        ),
      );
    },

    async feedTouched(ws, pid, entry, q = {}) {
      return touchedFromServer(
        await get<FeedTouched>(
          `${ROUTES.feed(ws, pid)}/${enc(entry)}/touched${query({
            limit: q.limit,
            offset: q.offset || undefined,
          })}`,
        ),
        entry,
      );
    },

    async redraft(scope, req) {
      const { body } = await send(ROUTES.contextNav(scope, "redraft"), {
        method: "POST",
        body: JSON.stringify(req),
      });
      return body as RedraftResult;
    },

    async impactOfTermRule(scope, change) {
      return impactFromServer(
        await get<ImpactAnswer>(
          `${ROUTES.contextNav(scope, "impact")}${query({
            kind: "term_rule",
            term: change.term,
            replacement: change.replacement,
            locale: change.locale,
            stream: scope.stream,
          })}`,
        ),
      );
    },

    async pinnedCollections(scope) {
      const body = await get<{ collections?: PinnedCollection[] | null }>(ROUTES.pinned(scope));
      return (body?.collections ?? []).map(pinnedFromServer);
    },

    async createPinned(scope, input) {
      const { body } = await send(ROUTES.pinned(scope), {
        method: "POST",
        body: JSON.stringify(input),
      });
      return pinnedFromServer(body as PinnedCollection);
    },

    async renamePinned(scope, id, input) {
      const { body } = await send(`${ROUTES.pinned(scope)}/${enc(id)}`, {
        method: "PATCH",
        body: JSON.stringify(input),
      });
      return pinnedFromServer(body as PinnedCollection);
    },

    async deletePinned(scope, id) {
      await send(`${ROUTES.pinned(scope)}/${enc(id)}`, { method: "DELETE" });
    },

    async pin(scope, id, items) {
      const { body } = await send(`${ROUTES.pinned(scope)}/${enc(id)}/items`, {
        method: "POST",
        body: JSON.stringify({ items }),
      });
      return pinnedFromServer(body as PinnedCollection);
    },

    async pinnedReview(scope, id) {
      return pinnedReviewFromServer(
        await get<PinnedReview>(
          `${ROUTES.pinned(scope)}/${enc(id)}/review${query({ stream: scope.stream })}`,
        ),
      );
    },

    async unpin(scope, id, refs) {
      const { body } = await send(`${ROUTES.pinned(scope)}/${enc(id)}/items/remove`, {
        method: "POST",
        body: JSON.stringify({ refs }),
      });
      return pinnedFromServer(body as PinnedCollection);
    },

    async contextDecision(scope, decision) {
      return decisionFromServer(
        await get<DecisionContextAnswer>(
          `${ROUTES.contextNav(scope, "decision")}${query({ decision, stream: scope.stream })}`,
        ),
      );
    },
  };
  return client;
}

function isChangeResult(body: unknown): body is ChangeResult {
  return typeof body === "object" && body !== null && "status" in body && "ops" in body;
}

/** A block's source as runs: its typed runs, or its text as one run. */
export function sourceRunsOf(block: BlockInfo): Run[] {
  if (block.source_runs && block.source_runs.length > 0) return block.source_runs;
  return [{ text: block.source }];
}

/** A block's translation in one locale as runs: its typed runs, or its text as one run. */
export function targetRunsOf(block: BlockInfo, locale: string): Run[] {
  const runs = block.targets_runs?.[locale];
  if (runs && runs.length > 0) return runs;
  const t = block.targets?.[locale];
  return t?.text ? [{ text: t.text }] : [];
}

/** A card from a pending-review entry, or null when the entry has no block or revision. */
export function cardFromEntry(e: PendingReviewEntry): DeckCard | null {
  const block = e.block;
  if (!block) return null;
  const rev = block.target_revisions?.[e.locale];
  if (!rev) return null;
  return {
    key: `${e.block_id}:${e.locale}`,
    blockId: e.block_id,
    item: e.item_name,
    locale: e.locale,
    collectionId: e.collection_id,
    source: sourceRunsOf(block),
    target: targetRunsOf(block, e.locale),
    targetRevision: rev,
    sourceRevision: block.source_revision,
    group: "unsorted",
    preReview: e.pre_review,
    notes: [],
    findingsCount: 0,
    failingFindingsCount: 0,
    ownWork: false,
  };
}

/** One card of the server's deck (GET /:ws/:id/review-deck/:ref). */
export interface ServerDeckCard {
  block_id: string;
  item_name: string;
  place?: TextPlace;
  /** The content key navigation names the block by (`block:<content_key>`). */
  content_key?: string;
  collection_id?: string;
  locale: string;
  source_runs?: Run[];
  target_runs?: Run[];
  source_text?: string;
  target_text?: string;
  source_revision?: string;
  target_revision: string;
  target_status?: string;
  pre_review?: PreReview;
  findings_count?: number;
  failing_findings_count?: number;
  term_compliance?: string;
  voice_score?: number;
  voice_bar?: number;
  notes?: DeckNote[];
  own_work?: boolean;
  written_by?: string;
  co_authored?: boolean;
  co_author?: string;
  mine?: boolean;
  self_review?: { by: string; at: string };
  group?: DeckGroup;
  reason?: string;
  reason_code?: string;
  copies?: {
    block_id: string;
    item_name: string;
    place?: TextPlace;
    collection_id?: string;
    source_revision?: string;
    target_revision: string;
  }[];
}

/** A page of the server's deck. */
export interface ServerDeck {
  locale?: string;
  cards?: ServerDeckCard[];
  counts?: DeckCounts;
  next_cursor?: string;
  held?: { count: number; reason?: string } | null;
}

/** A card from the server's deck. */
/** The decisions of a feed roll-up as the server sends them. */
interface ServerFeedDecisions {
  locale: string;
  bulk_approved?: number;
  decisions?: {
    card: ServerDeckCard;
    decision: string;
    at: string;
    note?: string;
    reasons?: string[];
    agent_host?: string;
    current: boolean;
    can_undo: boolean;
  }[];
}

export function cardFromServer(c: ServerDeckCard): DeckCard {
  let target: Run[] = [];
  if (c.target_runs && c.target_runs.length > 0) target = c.target_runs;
  else if (c.target_text) target = [{ text: c.target_text }];
  return {
    key: `${c.block_id}:${c.locale}`,
    blockId: c.block_id,
    item: c.item_name,
    locale: c.locale,
    collectionId: c.collection_id ?? "",
    place: c.place,
    contentKey: c.content_key || undefined,
    source:
      c.source_runs && c.source_runs.length > 0 ? c.source_runs : [{ text: c.source_text ?? "" }],
    target,
    targetRevision: c.target_revision,
    sourceRevision: c.source_revision,
    group: c.group ?? "unsorted",
    reason: c.reason,
    reasonCode: c.reason_code || undefined,
    preReview: c.pre_review,
    notes: c.notes ?? [],
    findingsCount: c.findings_count ?? 0,
    failingFindingsCount: c.failing_findings_count ?? 0,
    ownWork: c.own_work ?? false,
    writtenBy: c.written_by || undefined,
    coAuthored: c.co_authored || undefined,
    coAuthor: c.co_author || undefined,
    mine: c.mine || undefined,
    selfReview: c.self_review,
    copies: (c.copies ?? []).map((cp) => ({
      blockId: cp.block_id,
      item: cp.item_name,
      place: cp.place,
      collectionId: cp.collection_id ?? "",
      targetRevision: cp.target_revision,
      sourceRevision: cp.source_revision || undefined,
    })),
  };
}

interface ServerContainer {
  kind: ReviewContainer["kind"];
  title: string;
  item_name: string;
  locale: string;
  focus: string;
  more_before?: boolean;
  more_after?: boolean;
  next_waiting?: string;
  collection_id?: string;
  preview?: { kind: string; url: string; source_file: string };
  units?: {
    block_id: string;
    item_name: string;
    key: string;
    role: string;
    level?: number;
    marker?: string;
    source_runs?: Run[];
    target_runs?: Run[];
    target_status?: string;
    waiting?: boolean;
    source_revision: string;
    target_revision: string;
    message_key?: string;
    message_text?: string;
    overlays?: OverlayView[] | null;
  }[];
}

interface ServerConcept {
  id: string;
  domain?: string;
  definition?: string;
  do_not_translate?: boolean;
  terms?: {
    text: string;
    locale: string;
    status?: string;
    part_of_speech?: string;
    note?: string;
  }[];
}

export function conceptFromServer(c: ServerConcept): Concept {
  return {
    id: c.id,
    domain: c.domain || undefined,
    definition: c.definition || undefined,
    doNotTranslate: c.do_not_translate ?? false,
    terms: (c.terms ?? []).map((t) => ({
      text: t.text,
      locale: t.locale,
      status: t.status || "approved",
      partOfSpeech: t.part_of_speech || undefined,
      note: t.note || undefined,
    })),
  };
}

/** How many files one page of a project's files carries. */
export const DOCUMENTS_PAGE_SIZE = 100;

/** What the project's figures say about its files (TranslationDashboardStats). */
export interface ServerDocumentList {
  item_stats?:
    | {
        item_id: string;
        item_name: string;
        source_path?: string;
        collection_id?: string;
        locales?: { locale: string; translated_blocks: number }[] | null;
      }[]
    | null;
  item_total?: number;
  item_base?: string;
  collection_stats?:
    | { collection_id: string; collection_name?: string; item_count: number }[]
    | null;
}

/** A page of the project's figures as a page of its files. */
export function documentListOf(body: ServerDocumentList, offset: number): DocumentList {
  const items = body.item_stats ?? [];
  const next = offset + items.length;
  const total = body.item_total ?? next;
  return {
    documents: items.map((i) => ({
      id: i.item_id,
      item: i.item_name,
      path: i.source_path || i.item_name,
      collection: i.collection_id || undefined,
      locales: (i.locales ?? []).filter((l) => l.translated_blocks > 0).map((l) => l.locale),
    })),
    total,
    base: body.item_base ?? "",
    collections: (body.collection_stats ?? [])
      .filter((c) => c.item_count > 0)
      .map((c) => ({
        id: c.collection_id,
        name: c.collection_name ?? "",
        documents: c.item_count,
      })),
    nextOffset: items.length > 0 && next < total ? next : undefined,
  };
}

export function containerFromServer(c: ServerContainer): ReviewContainer {
  return {
    kind: c.kind,
    title: c.title,
    item: c.item_name,
    locale: c.locale,
    focus: c.focus,
    moreBefore: c.more_before ?? false,
    moreAfter: c.more_after ?? false,
    nextWaiting: c.next_waiting || undefined,
    collectionId: c.collection_id || undefined,
    preview: c.preview
      ? { kind: c.preview.kind, url: c.preview.url, sourceFile: c.preview.source_file }
      : undefined,
    units: (c.units ?? []).map((u) => ({
      blockId: u.block_id,
      item: u.item_name,
      key: u.key,
      role: u.role,
      level: u.level || undefined,
      marker: u.marker || undefined,
      source: u.source_runs ?? [],
      target: u.target_runs ?? [],
      targetStatus: u.target_status || undefined,
      waiting: u.waiting ?? false,
      sourceRevision: u.source_revision,
      targetRevision: u.target_revision,
      messageKey: u.message_key || undefined,
      runtimeText: u.message_text || undefined,
      overlays: u.overlays?.length ? u.overlays : undefined,
    })),
  };
}

interface ServerDeckPages {
  locale?: string;
  pages?: {
    kind: DeckPage["kind"];
    title: string;
    item_name: string;
    collection_id?: string;
    component?: string;
    waiting: number;
    findings?: number;
    first_block_id: string;
  }[];
  waiting?: number;
  more?: boolean;
}

export function deckPagesFromServer(body: ServerDeckPages, locale: string): DeckPages {
  const pages = (body.pages ?? []).map((p) => ({
    kind: p.kind,
    title: p.title,
    item: p.item_name,
    collectionId: p.collection_id ?? "",
    component: p.component || undefined,
    waiting: p.waiting,
    findings: p.findings ?? 0,
    firstBlockId: p.first_block_id,
  }));
  return {
    locale: body.locale ?? locale,
    pages,
    waiting: body.waiting ?? pages.reduce((n, p) => n + p.waiting, 0),
    more: body.more ?? false,
  };
}

/**
 * A container unit as a deck card, so a decision made in place goes through
 * the same change sets and queue as one made on a card.
 */
export function cardOfUnit(u: ContainerUnit, locale: string, collectionId = ""): DeckCard {
  return {
    key: `${u.blockId}:${locale}`,
    blockId: u.blockId,
    item: u.item,
    locale,
    collectionId,
    place: u.key ? { key: u.key } : undefined,
    source: u.source,
    target: u.target,
    targetRevision: u.targetRevision,
    sourceRevision: u.sourceRevision || undefined,
    group: "unsorted",
    notes: [],
    findingsCount: 0,
    failingFindingsCount: 0,
    ownWork: false,
  };
}

function deckFromServer(body: ServerDeck, locale: string): Deck {
  const cards = (body.cards ?? []).map(cardFromServer);
  return {
    locale: body.locale ?? locale,
    cards,
    total: body.counts?.total ?? cards.length,
    counts: body.counts,
    nextCursor: body.next_cursor || undefined,
    ordered: true,
    held: body.held ? { count: body.held.count, reason: "context" } : undefined,
  };
}

interface ServerFixCandidates {
  target_revision?: string;
  candidates?: (Omit<FixCandidate, "id" | "reasons"> & { reasons?: string[] })[];
  dropped?: FixCandidates["dropped"];
  notes?: string[];
}

function fixesFromServer(body: ServerFixCandidates): FixCandidates {
  return {
    candidates: (body.candidates ?? []).map((c, i) => ({
      ...c,
      id: `${c.kind}-${i}`,
      reasons: c.reasons ?? [],
    })),
    dropped: body.dropped ?? [],
    notes: body.notes ?? [],
    targetRevision: body.target_revision,
  };
}

/**
 * A context card as the server sends it, with the candidate fields filled in
 * when a server leaves them out: not proposed, and a reach with no
 * collections listed.
 */
function contextCard(card: ContextCard): ContextCard {
  const out: ContextCard = { ...card, proposed: card.proposed ?? false };
  if (card.reach) out.reach = { ...card.reach, collections: card.reach.collections ?? [] };
  return out;
}

/** A session's card, with no channels and no proposals when the server lists none. */
function sessionCard(card: ContextSessionCard): ContextSessionCard {
  return {
    ...contextCard(card),
    channels: card.channels ?? [],
    proposals: card.proposals ?? [],
  };
}
