/**
 * The shapes the Bowrain server answers with, as the client reads them. Each
 * mirrors a Go response type in bowrain/server, named in its comment; a field
 * the server leaves out is optional here.
 */

import {
  PERSON_REASONS,
  type DecisionReason,
  type OverlayView,
  type PassageAddress,
  type PersonReason,
  type ReviewContext,
  type ValueChange,
} from "@neokapi/contract-types";
import type { Run } from "@neokapi/kapi-format";

import type { ReviewInboxProject } from "./languages.ts";

/** The access and refresh tokens the server issues (venueauth.TokenResponse). */
export interface AuthTokens {
  access_token: string;
  refresh_token?: string;
  token_type?: string;
  /** Seconds until the access token expires. */
  expires_in?: number;
}

/** The signed-in person (meResponse, GET and PATCH /auth/me). */
export interface User {
  id: string;
  email: string;
  /** The name the person set; absent until they set one. */
  name?: string;
  /** The name to show: the name they set, else their handle, else the email before the @. */
  shown_name?: string;
  /** The slug of their personal workspace. */
  handle?: string;
}

/** A workspace the person belongs to (auth.Workspace). */
export interface Workspace {
  id: string;
  name: string;
  slug: string;
  role?: string;
}

/** A project in a workspace (ProjectInfoResponse, summary view). */
export interface Project {
  id: string;
  name: string;
  default_source_language: string;
  target_languages: string[];
  default_stream?: string;
  block_count?: number;
}

/**
 * What the caller may do on one project (CallerPermissionsResponse). An empty
 * `languages` list means every language.
 */
export interface CallerPermissions {
  permissions: string[];
  languages: string[];
}

/**
 * One language waiting for the caller's review (reviewInboxLanguage). The
 * counts are the language's review deck: `waiting` is everything in it,
 * `unclassified` the part the deck groups when it is opened.
 */
export interface ReviewInboxLanguage {
  workspace: string;
  workspace_name: string;
  project: string;
  project_name: string;
  stream: string;
  locale: string;
  waiting: number;
  fast: number;
  closer: number;
  desk: number;
  unclassified: number;
  /** Translations held until the context is decided; not part of `waiting`. */
  held?: number;
}

/**
 * One project whose context waits for the caller's review
 * (contextInboxEntry). `by_kind` counts the cards of each kind the caller
 * may keep.
 */
export interface ContextInboxEntry {
  workspace: string;
  workspace_name: string;
  project: string;
  project_name: string;
  waiting: number;
  by_kind: Partial<Record<ContextCardKind, number>>;
}

/**
 * One project whose source has approvals a push sent for review that the
 * caller may decide (sourceInboxEntry). `locale` is the source language and
 * `proposals` the approvals waiting.
 */
export interface SourceInboxEntry {
  workspace: string;
  workspace_name: string;
  project: string;
  project_name: string;
  stream: string;
  locale: string;
  proposals: number;
}

/**
 * The review inbox: the context waiting first, then the languages, the source
 * approvals a push sent for review, and the projects with the languages the
 * person follows and each plan in brief.
 */
export interface ReviewHome {
  context: ContextInboxEntry[];
  languages: ReviewInboxLanguage[];
  /** Empty from a server that does not count them. */
  sources: SourceInboxEntry[];
  projects: ReviewInboxProject[];
  /** The workspaces that reject every decision. Absent in a home stored by an earlier version. */
  readOnly?: ReadOnlyWorkspace[];
}

/** A workspace that accepts no changes until its owner subscribes, or its editors fit its seats. */
export interface ReadOnlyWorkspace {
  workspace: string;
  workspace_name: string;
  reason:
    | "trial_offered"
    | "trial_ended"
    | "subscription_ended"
    | "payment_failed"
    | "no_subscription"
    | "too_many_editors";
  /** What the owner can do, as the server writes it into a rejected change. */
  message: string;
}

/**
 * The kinds of card the context deck holds. A `term_translation` card
 * proposes the term a kept concept takes in one target language, and is dealt
 * right after its concept's card.
 */
export type ContextCardKind = "voice_rule" | "concept" | "term_translation" | "term_rule" | "note";

/**
 * What a context card offers. `edit` sits beside `keep` on a card whose
 * wording the reviewer may change as they keep it: the decision is a keep
 * that carries the wording in `ContextDecision.text`.
 */
export type ContextAction = "keep" | "edit" | "reject" | "later";

/** The ground a keep is valid on, decided by the server. */
export type ContextReviewBasis =
  | "peer"
  | "agent_authored"
  | "solo_owner"
  | "self_warned"
  | "unknown_author"
  | "self_review";

/** The item a context card names, in whichever store holds it. */
export interface ContextItemRef {
  kind: "op" | "concept" | "voice_rule" | "term_proposal";
  id: string;
  profile?: string;
}

/** Who wrote a context item, as its store recorded it. */
export interface ContextAuthor {
  kind: "person" | "agent" | "tool";
  name?: string;
  session?: string;
  /** The agent host a person recorded the item from. */
  host?: string;
  /** The member an agent or a tool ran for, when the record names one. */
  on_behalf_of?: string;
  agent_authored: boolean;
}

/**
 * Why a card offers no keep to this reader (contextDeckCard.KeepRefused):
 * they wrote it, nobody is recorded as writing it, they may not decide it,
 * they suggested a wording for it already, people disagree about it, it also
 * applies where they manage no terms, it would replace a term of another
 * project, the terms say already what it would write, or the terms cannot hold
 * its dates. The server decides; a client shows it.
 */
export type ContextKeepRefused =
  | "own_work"
  | "unknown_author"
  | "no_permission"
  | "suggested"
  | "contested"
  | "elsewhere"
  | "other_project"
  | "no_change"
  | "dates";

/**
 * Why the card of a voice rule offers no reject to this reader
 * (contextDeckCard.DropRefused): kapi.yaml takes the voice from a starter pack,
 * a channel or a persona of the voice has the rule in a style of its own, they
 * may not change voices here, or the voice also applies where they manage none.
 */
export type ContextDropRefused = "starter_pack" | "override" | "no_permission" | "elsewhere";

/** An earlier attestation of an older revision of the item. */
export interface ContextReview {
  id: string;
  by: { kind: string; name?: string };
  at: string;
  revision: string;
  basis: ContextReviewBasis;
}

/**
 * The bulk operation that brought a context item in or last changed it: an
 * import of a context file, or a whole voice-profile write
 * (contextDeckOrigin). The deck deals the items it carried, never the
 * operation itself.
 */
export interface ContextOrigin {
  id: string;
  short: string;
  kind: "import" | "voice_edit";
  /** What an import read. */
  source?: "terms" | "memory" | "voice" | "decisions";
  /** The file an import read. */
  path?: string;
  /** The voice profile a voice edit wrote. */
  profile?: string;
  /** Items an import carried, or fields a voice edit changed. */
  count?: number;
  author: ContextAuthor;
  at: string;
  note?: string;
}

/** One place a voice rule matches the project's source text. */
export interface ContextRuleExample {
  before: string;
  match: string;
  after: string;
  /** The file the text sits in. */
  item?: string;
}

/** Where a voice rule matches the project's source text (a bounded walk). */
export interface ContextRuleExamples {
  examples: ContextRuleExample[];
  scanned: number;
  /** The walk read every block. False with no examples means it stopped early. */
  complete: boolean;
}

/**
 * The blocks of a project whose source has one of a set of words, as whole
 * words (contextUses).
 */
export interface ContextUses {
  blocks: number;
  /** The first of them, by document, each addressed at the words. */
  places: PassageAddress[];
  /** The search read the whole project. Without it, `blocks` is the least there are. */
  complete: boolean;
}

/** What a change that waits for review does (contextReview). */
export interface ContextApproval {
  /** The names of the members who proposed the change. */
  proposed_by?: string[];
  waiting: string[];
  changes: ContextApprovalChange[];
  digest: string;
}

/** One governed rule a waiting change changes; `before` or `after` is absent when it is added or removed. */
export interface ContextApprovalChange {
  kind: "term" | "do_not_translate" | "replaced_by" | "ledger" | "widened";
  id?: string;
  locale?: string;
  text?: string;
  before?: string;
  after?: string;
}

/** One context item waiting for review (contextDeckCard). */
export interface ContextCard {
  item: ContextItemRef;
  kind: ContextCardKind;
  revision: string;
  /**
   * Names what the card showed. On a concept card it covers the whole
   * concept. On the card of a proposed target term it covers the concept
   * without its terms in further languages, and on the card of a term that
   * somebody suggested every concept and link the suggestion writes. A
   * decision that writes the terms (keeping a suggestion or a proposed target
   * term, keeping or dropping a candidate, retiring a concept) sends it back
   * as `base_revision`. The server refuses one without it, and refuses it as
   * stale once they changed.
   */
  base_revision?: string;
  /**
   * What keeping the card approves: the operations that wait for review to
   * settle it, each governed rule they change, and a digest of those
   * changes. A keep sends `waiting` and `digest` back as `approval`; the
   * server refuses one without it, and refuses it as stale when the change
   * differs from it.
   */
  approval?: ContextApproval;
  status?: "suggested" | "established" | "contested";
  term?: { term: string; replacement?: string; forms?: string[]; word_forms?: FormOffer[] };
  terms?: ContextTerm[];
  /**
   * What a term that somebody suggested would leave of each concept it
   * writes, and how many concepts it writes when it lists no more of them.
   * `terms` and `text` are the first one's. A proposed target term writes its
   * one concept, whose terms in further languages are not listed.
   */
  writes?: ContextWrite[];
  write_count?: number;
  /** The concepts it would remove, listed and counted the same way. */
  removed?: ContextRemoval[];
  removed_count?: number;
  /** How many links between concepts it would add, change and remove. */
  links?: { added?: number; changed?: number; removed?: number };
  pattern?: {
    list: "prohibited" | "required";
    regex: string;
    description?: string;
    rate?: string;
    profile?: string;
    /** The words and phrases the regex matches, when it is a short list of them. */
    words?: string[];
  };
  text?: string;
  language?: string;
  flags?: string[];
  where: {
    level: "project" | "workspace";
    coordinates?: Record<string, string>;
    /** The part of the project that an item with coordinates applies to. */
    in?: RuleWhere;
    valid_from?: string;
    valid_to?: string;
  };
  author: ContextAuthor;
  at?: string;
  review?: ContextReview;
  own_work: boolean;
  basis?: ContextReviewBasis;
  actions: ContextAction[];
  /** Why the card offers no keep, when it offers none. */
  keep_refused?: ContextKeepRefused;
  /** Why the card of a voice rule offers no reject, when it offers none. */
  drop_refused?: ContextDropRefused;
  /**
   * The rule was kept once and waits for an answer again: who had kept it, and
   * whether they may no longer decide about it (`rights`), the API token they
   * used may not (`token`), the terms say to write the word it avoids
   * (`terms`), or they cannot hold its dates (`dates`).
   */
  lapsed?: { by?: string; why: "rights" | "token" | "terms" | "dates" };
  /** A keep stands as the reader's suggestion: somebody else decides the item. */
  suggests?: boolean;
  /** The bulk operation that brought the item in, when one did. */
  origin?: ContextOrigin;
  /**
   * Who self-reviewed the item at its current revision: the member who
   * directed the agent's work checked it, and a peer's keep decides it.
   */
  self_review?: { by: string; at: string };
  /** An attestation covers the item at its current revision (origin listings only). */
  reviewed?: boolean;
  /**
   * A candidate term: a concept whose source-language term is proposed. Keep
   * makes it a term of the project; reject deletes it, and no later scan
   * proposes it again. The deck deals candidates first, widest reach first.
   */
  proposed?: boolean;
  /** How many blocks use a candidate term, in all and per collection. */
  reach?: ContextReach;
  /**
   * The target term a `term_translation` card proposes for a concept, with
   * its other forms. Keep adds both, or the reviewer's wording in
   * `ContextDecision.text` and `forms`, as the concept's preferred term in
   * `locale`; reject turns the term down for good.
   */
  translation?: ContextTranslation;
}

/** One term of a concept. */
export interface ContextTerm {
  text: string;
  locale: string;
  status?: string;
  /** A rival's name. */
  competitor?: boolean;
  /** Other forms that count as the term. */
  forms?: string[];
  /** When the term holds, and the coordinates it holds at. */
  validity?: { valid_from?: string; valid_to?: string; tags?: Record<string, string> };
}

/**
 * Where a concept applies: in the project, in it and others, or in every
 * project of the workspace.
 */
export type ContextApplies = "project" | "projects" | "workspace";

/**
 * Where in a project a rule applies (Go rulesview.Where). `part` is the
 * collections and files its groups name, and `nowhere` is no file of the
 * project.
 */
export interface RuleWhere {
  kind: "workspace" | "project" | "part" | "nowhere";
  groups?: RuleWhereGroup[];
}

/** A collection a rule applies to, or a folder for files in no collection. */
export interface RuleWhereGroup {
  /** The collection or the folder, "." for the project's root folder. */
  name: string;
  /** Some of the files, where the rule does not apply to all of the group. */
  files?: string[];
  /** How many files the names leave out. */
  more_files?: number;
}

/** Where a concept applies, on a card. */
export interface ContextPlace {
  applies?: ContextApplies;
  /**
   * The names of the projects, where they are not this one alone or all of the
   * workspace. Only a reader who manages terms in each gets them.
   */
  projects?: string[];
  /** How many projects the names leave out. */
  more_projects?: number;
}

/** A concept as a suggested write would leave it, the source language first. */
export interface ContextWrite extends ContextPlace {
  definition?: string;
  do_not_translate?: boolean;
  /** Its rules report and fail no check. */
  advisory?: boolean;
  terms: ContextTerm[];
  /** The concept as it is now. One that the write adds has none. */
  was?: ContextWrite;
  /** The write also changes something of the concept that is not listed here. */
  more_details?: boolean;
  /**
   * The concept belongs to another project and the write would replace it. What
   * it says now is not sent.
   */
  other_project?: boolean;
}

/** A concept that a suggested write would remove from the project. */
export interface ContextRemoval extends ContextPlace {
  text: string;
  locale?: string;
  /** It still applies in other projects. */
  stays?: boolean;
}

/**
 * A proposed target term: the source term, the term proposed, the other forms
 * it takes in text, such as its plural, and its language.
 */
export interface ContextTranslation {
  term: string;
  proposed: string;
  forms?: string[];
  locale: string;
  /**
   * What members who may not decide the proposal suggest for it, oldest first:
   * all of it to a reader who may decide it, and their own to anybody else.
   */
  suggested?: ContextTermSuggestion[];
}

/** The wording one member suggests for a proposed target term. */
export interface ContextTermSuggestion {
  /** The member's name, empty for one whose account has none. */
  by: string;
  /** The reader suggested it. */
  mine?: boolean;
  text: string;
  forms?: string[];
  at: string;
}

/**
 * What a request to propose target terms did (POST .../context/term-proposals):
 * how many concept and language pairs have no term, and the job proposing them.
 */
export interface TermProposalsResult {
  waiting: number;
  job_id?: string;
  status?: string;
}

/** The blocks that use a candidate term, in all and per collection, most first. */
export interface ContextReach {
  blocks: number;
  collections: { name: string; blocks: number }[];
}

/** A page of the items one bulk operation brought in (GET .../context/deck/origins/:op). */
export interface ContextOriginPage {
  origin: ContextOrigin;
  /** Items of the project from the operation, and those still waiting for review. */
  total: number;
  pending: number;
  cards: ContextCard[];
  next_cursor?: string;
}

/** A page of the context deck (GET /:ws/:id/context/deck). */
export interface ContextDeck {
  mode: "pending";
  /** False for a project no push has bound: nothing can be kept yet. */
  bound: boolean;
  counts: {
    total: number;
    by_kind: Record<ContextCardKind, number>;
    /** Candidate terms among the concepts. */
    proposed: number;
    agent: number;
    person: number;
    /** Cards an agent or a tool co-authored for the reader: work they directed. */
    mine: number;
  };
  cards: ContextCard[];
  next_cursor?: string;
}

/**
 * Narrows a deck or a session to the cards an agent or a tool co-authored
 * (`agent`), or to those of them the reader directed (`mine`).
 */
export type CoAuthored = "agent" | "mine";

/**
 * A context card as a session deals it: the deck's card, the channels its
 * term appears in, and for a concept the target terms proposed for it in the
 * languages the caller may review.
 */
export interface ContextSessionCard extends ContextCard {
  channels: string[];
  proposals: ContextTranslation[];
}

/** A context session's id and times. */
export interface ContextSessionInfo {
  id: string;
  started_at: string;
  expires_at: string;
  ended_at?: string;
}

/** A term in the "since the last session" header. */
export interface ContextSinceTerm {
  item: ContextItemRef;
  term: string;
  blocks: number;
  /** The blocks the term reached when the last session started. */
  before?: number;
}

/**
 * What changed in the project's context queue since the team's last session
 * ended: candidates added, terms whose reach grew, and decisions other people
 * made in their sessions. `added` and `grew` name the first few, widest first.
 */
export interface ContextSessionSince {
  at: string;
  /** Who ran the last session, when it was someone else. */
  by?: string;
  added_total: number;
  added: ContextSinceTerm[];
  grew_total: number;
  grew: ContextSinceTerm[];
  decided_by_others: number;
}

/**
 * A context session as it starts (POST .../context/sessions): up to ten
 * cards from the project's one queue, held for the caller while it runs.
 */
export interface ContextSession {
  session: ContextSessionInfo;
  bound: boolean;
  cards: ContextSessionCard[];
  /** Absent on a project's first session. */
  since?: ContextSessionSince;
  /** Cards the caller could decide that the session did not deal. */
  waiting: number;
  /** Cards other people's sessions hold. */
  held_by_others: number;
}

/**
 * What a session's decisions did. A figure the server cannot count is left
 * out rather than estimated.
 */
export interface ContextSessionSummary {
  decided: number;
  kept: number;
  changed: number;
  rejected: number;
  /** Blocks that use the terms kept or changed. */
  blocks?: number;
  /** Source findings the term rules turned down raised at the last check. */
  findings_cleared?: number;
  /** Cards still waiting for the caller, and the first of them. */
  waiting: number;
  next?: string;
}

/** A context session as it ends (POST .../context/sessions/:sid/end). */
export interface ContextSessionEnd {
  session: ContextSessionInfo;
  summary: ContextSessionSummary;
}

/** One decision about a context card. */
export interface ContextDecision {
  item: ContextItemRef;
  revision: string;
  /** The card's `base_revision`, which the decision acts at. */
  base_revision?: string;
  /** What the card showed of a waiting change: its `approval` without the changes. */
  approval?: { waiting: string[]; digest: string };
  /** Edit is never sent: an edit is a keep that carries `text`. */
  action: Exclude<ContextAction, "edit">;
  note?: string;
  /**
   * The reviewer's own wording, with keep on a card that offers edit: the
   * target term in place of the proposed one, or a suggested term rule's
   * replacement.
   */
  text?: string;
  /**
   * The other forms to keep a proposed target term with. Left out, the
   * proposed term keeps the proposed forms, and a term of the reviewer's own
   * has none.
   */
  forms?: string[];
  /**
   * The forms offered with a suggested term rule (`RuleConsequence.also`) that
   * the reviewer was shown and accepted. Left out, the rule is kept for its
   * words alone and the forms are offered again.
   */
  word_forms?: FormOffer[];
  /** The reviewer took out a form that was shown, so none is offered again. */
  exact?: boolean;
}

/** One form of a word a rule avoids, with what to write in its place. */
export interface FormOffer {
  word: string;
  form: string;
  /** Absent where the rule writes nothing in place of the form. */
  replacement?: string;
}

/** What keeping a suggested rule does, and the other forms of its words to ask about. */
export interface RuleConsequence {
  consequence: string;
  also?: { forms: FormOffer[]; consequence: string };
}

/** What a context decision did. */
export interface ContextDecisionResult {
  /**
   * `suggested`: another person decides it, because the wording is the
   * reviewer's own (separation of duties) or the card said the keep is a
   * suggestion (`ContextCard.suggests`). `waiting`: a teammate's change to the rule still
   * waits for a reviewer, so the reject is saved as a suggestion.
   */
  outcome:
    | "attested"
    | "kept"
    | "dropped"
    | "proposed"
    | "suggested"
    | "self_reviewed"
    | "waiting"
    | "later";
  changeset_id?: string;
  /** Whose change still waits, for `waiting`. */
  proposed_by?: string[];
  /** Puts a dropped voice rule back: send it with the card's item (`undoContext`). */
  undo?: string;
}

/** Takes the drop of a voice rule back (contextDeckUndoRequest). */
export interface ContextUndo {
  item: ContextItemRef;
  /** `ContextDecisionResult.undo` of the drop. */
  undo: string;
}

/**
 * What an undo did. `suggested`: the caller lost the right to manage voices
 * while the request ran, and somebody who has it decides.
 */
export interface ContextUndoResult {
  outcome: "restored" | "suggested";
}

/**
 * A language's review deck narrowed to one collection (deckCollection). The
 * counts are those of ReviewInboxLanguage; `translations` is every
 * translation of the language in the collection and `decided` the part no
 * longer waiting, so `decided` of `translations` is the progress. An empty
 * `collection_id` is the blocks in no collection.
 */
export interface DeckCollection {
  collection_id: string;
  name: string;
  /** The channel the collection's recipe binds, such as `neokapi/desktop`. */
  channel?: string;
  /** The point the collection declares: axis to value, such as `product: kapi`. */
  coordinates?: Record<string, string>;
  /** The collection's review priority; absent for no collection and for the whole language. */
  priority?: "high" | "normal" | "low";
  waiting: number;
  fast: number;
  closer: number;
  desk: number;
  unclassified: number;
  translations: number;
  decided: number;
}

/**
 * A language's review deck split by collection, in the server's order:
 * collections with anything waiting first, finished ones last. `all` is the
 * whole language.
 */
export interface DeckCollections {
  locale: string;
  stream: string;
  all: DeckCollection;
  collections: DeckCollection[];
}

/** One locale's committed target (BlockTargetInfo). */
export interface BlockTarget {
  text: string;
  status?: string;
}

/** A block as the blocks and pending-review routes serve it (BlockInfoResponse). */
export interface BlockInfo {
  id: string;
  source_id?: string;
  name?: string;
  source: string;
  source_runs?: Run[];
  targets: Record<string, BlockTarget>;
  targets_runs?: Record<string, Run[]>;
  properties?: Record<string, string>;
  target_revisions?: Record<string, string>;
  /** The revision of the source edition. */
  source_revision?: string;
  translatable?: boolean;
}

/** One file of a project, as a list of the project's files shows it. */
export interface ProjectDocument {
  id: string;
  /** The name the server knows the file by, which the calls that read it take. */
  item: string;
  /** The path to show: the file the text was extracted from, when the item is a catalog of it. */
  path: string;
  /** The collection the file is in; absent when it is in none. */
  collection?: string;
  /** The languages at least one of the file's blocks is translated into. */
  locales: string[];
}

/** A collection a project's files can be narrowed to. */
export interface DocumentCollection {
  /** Empty for the files in no collection. */
  id: string;
  name: string;
  documents: number;
}

/** One page of a project's files, by name. */
export interface DocumentList {
  documents: ProjectDocument[];
  /** How many files there are over every page. */
  total: number;
  /** The folder every file shares, with a slash at its end; empty when they share none. */
  base: string;
  /** Every collection of the project, whichever one the page is narrowed to. */
  collections: DocumentCollection[];
  /** Where the next page starts; absent after the last. */
  nextOffset?: number;
}

/** An agent's pre-review of a translation (preReviewView). */
export interface PreReview {
  score: number;
  reviewer: string;
  reasons?: string[];
}

/** One pending-review entry (pendingReviewEntry). */
export interface PendingReviewEntry {
  block_id: string;
  item_name: string;
  locale: string;
  block?: BlockInfo;
  collection_id: string;
  term_compliance?: string;
  voice_score?: number;
  voice_bar?: number;
  pre_review?: PreReview;
}

/** A page of the pending-review queue (pendingReviewResponse). */
export interface PendingReviewPage {
  entries: PendingReviewEntry[];
  total: number;
  limit: number;
  offset: number;
}

/**
 * The group the server places a card in. `fast` cards suit a swipe, `closer`
 * cards need a slower read, and `desk` cards are reviewed on a desktop. A deck
 * read from the plain pending-review queue has no grouping, so every card is
 * `unsorted` and keeps the server's order.
 */
export type DeckGroup = "fast" | "closer" | "desk" | "unsorted";

/**
 * Where in its document a text stands, in words a reader of the document knows.
 * A text the document says nothing about has none.
 */
export interface TextPlace {
  /** The component, the heading of the section, or the sheet. */
  title?: string;
  /** The name of its cell in a worksheet, such as `B4`. */
  cell?: string;
  /** Its key path, in a format that names its texts by key: `errors.timeout`. */
  key?: string;
}

/** One card of the review deck: one block's translation in one language. */
export interface DeckCard {
  /** Stable key: the block and the locale. */
  key: string;
  blockId: string;
  /** The item (file) the block is in: the `doc` a change set addresses. */
  item: string;
  locale: string;
  collectionId: string;
  /**
   * Where the text stands in its document. A held decision keeps its card
   * across updates of the app, and an older one has no place.
   */
  place?: TextPlace;
  /** The block's content key: `block:<contentKey>` opens its navigation page and its Why. */
  contentKey?: string;
  source: Run[];
  target: Run[];
  /** The translation's revision the card shows, sent back as `if_match`. */
  targetRevision: string;
  /** The source's revision the card shows, when the server serves it. */
  sourceRevision?: string;
  group: DeckGroup;
  /** Why the server placed the card in its group. */
  reason?: string;
  /**
   * The reason as a code a client words itself: rejected, failing_findings,
   * stale_source, original_changed, redraft, long_source, findings,
   * no_pre_review, low_score or fast. A code a newer server adds falls back to
   * `reason`.
   */
  reasonCode?: string;
  preReview?: PreReview;
  /** The term, voice, check and pre-review notes the server returns for the card. */
  notes: DeckNote[];
  findingsCount: number;
  failingFindingsCount: number;
  /**
   * True when the person wrote this translation. Under a `block`
   * separation-of-duties policy the server refuses their approval, so the
   * card offers no approve swipe.
   */
  ownWork: boolean;
  /** The member the server last records writing the translation. */
  writtenBy?: string;
  /** True when an agent or an AI model co-authored the translation. */
  coAuthored?: boolean;
  /** The agent or AI model that co-authored it, when its origin names one. */
  coAuthor?: string;
  /** True when the person directed the co-authored work: they pushed it. */
  mine?: boolean;
  /**
   * The self-review of the translation at its current wording: the member
   * who directed the work checked it, and another member's approval decides.
   */
  selfReview?: { by: string; at: string };
  /**
   * The other translations waiting with the same source and the same
   * translation. A decision on the card is sent for each of them in the same
   * change set. A card read before the server dealt copies has none.
   */
  copies?: DeckCopy[];
}

/** A translation a deck card stands for (`copies[]` of a deck card). */
export interface DeckCopy {
  blockId: string;
  item: string;
  place?: TextPlace;
  collectionId: string;
  targetRevision: string;
  sourceRevision?: string;
}

/** A note on a card (`notes[]` of a deck card). */
export interface DeckNote {
  /** check, term, voice or pre_review; a kind a newer server adds reads as text. */
  kind: string;
  text: string;
}

/** How many cards each group holds. */
export interface DeckCounts {
  /**
   * Every translation the deck deals, grouped or not. The review inbox and
   * the deck's collections count the same way, so a language shows one
   * number on every screen.
   */
  waiting: number;
  fast: number;
  closer: number;
  desk: number;
  /**
   * Translations the server has not classified yet. Their cards are absent
   * until a later request classifies them, so a client asks again while this
   * is above zero.
   */
  unclassified: number;
  /** The classified part of `waiting`: the cards the deck can deal now. */
  total: number;
  /** Translations held until the context is decided; not part of `waiting`. */
  held?: number;
  /**
   * The waiting translations by co-authorship, as the context deck counts
   * them, whatever `coauthored` filter the request named: those an agent or
   * an AI model co-authored, the rest, and the co-authored ones the reader
   * pushed. Absent from a server that does not count them.
   */
  agent?: number;
  person?: number;
  mine?: number;
}

/** A review deck for one language. */
export interface Deck {
  locale: string;
  cards: DeckCard[];
  total: number;
  counts?: DeckCounts;
  /** The cursor of the next page, absent on the last one. */
  nextCursor?: string;
  /** False when the deck was read from the pending-review queue. */
  ordered: boolean;
  /**
   * Set while the review plan holds translations back until the key
   * language is decided. The deck then deals only the exceptions.
   */
  held?: { count: number; reason: "context" };
}

/** Where a ready-made fix comes from. */
export type FixKind = "term" | "memory" | "ai";

/** A ready-made fix for a translation, computed by the server. */
export interface FixCandidate {
  id: string;
  kind: FixKind;
  /** A short description of the fix, such as the term rule it applies. */
  label?: string;
  /** What a fix sends as `set_content`. */
  runs: Run[];
  text?: string;
  /** The server's word diff of the draft against this fix. */
  diff?: FixDiff;
  /** The numbers and dates that this fix changes, empty when it changes none. */
  changed_values?: ValueChange[];
  /** The reasons this fix addresses. */
  reasons?: string[];
  /**
   * How closely the words an approved translation was found for match this
   * text's, from 0 to 100. Only capitals, spacing and punctuation can differ.
   */
  score?: number;
  /** The source text the translation was approved for, when it has changed since. */
  source?: string;
}

/** One span of the server's word diff. */
export interface FixDiffSpan {
  text: string;
  op: "same" | "cosmetic" | "removed" | "added";
}

/** The server's word diff: the draft's spans and the fix's spans. */
export interface FixDiff {
  kind?: string;
  prior: FixDiffSpan[];
  current: FixDiffSpan[];
}

/** The fix candidates for one card (GET .../fix-candidates). */
export interface FixCandidates {
  candidates: FixCandidate[];
  /** Candidates the server computed and withheld, with why. */
  dropped: { kind: string; label?: string; why: string }[];
  /** Why a kind of fix is missing, such as no AI provider being configured. */
  notes: string[];
  targetRevision?: string;
}

/** The reasons a reviewer can give for a fix or a rejection (core/venue.DecisionReasons). */
export const FIX_REASONS = PERSON_REASONS;
export type FixReason = PersonReason;
export type { DecisionReason };

/** The project feed's kinds (bstore.FeedKinds): a closed list. */
export const FEED_KINDS = [
  "push",
  "convergence_activity",
  "review_summary",
  "recipe_change",
  "context_change",
  "change_set",
  "coverage_milestone",
] as const;
export type FeedKind = (typeof FEED_KINDS)[number];

/** Who did what a feed entry records: a person, an agent or a tool. */
export type FeedActorKind = "person" | "agent" | "tool";

/** The client screens a feed entry can open (FeedScreen*): a closed list. */
export const FEED_SCREENS = [
  "stream",
  "run",
  "review_deck",
  "recipe_diff",
  "context_deck",
  "change_set",
  "language",
] as const;
export type FeedScreen = (typeof FEED_SCREENS)[number];

/** What the server calls a person whose account was deleted, in place of their name. */
export const FORMER_MEMBER = "Former member";

/** The actor of a feed entry, as recorded (FeedActor). */
export interface FeedActor {
  id: string;
  kind: FeedActorKind;
  name?: string;
  session?: string;
  host?: string;
  /** Set on the entries the signed-in reader made. */
  viewer?: boolean;
}

/** The member an agent or a tool acted for (FeedMember). */
export interface FeedMember {
  id: string;
  name?: string;
  /** Set when the member is the signed-in reader. */
  viewer?: boolean;
}

/** The screen an entry opens and what to open there (FeedLink). */
export interface FeedLink {
  screen: FeedScreen;
  /** The push, run or change set; the entry itself for a recipe diff. */
  id?: string;
  stream?: string;
  locale?: string;
  /** The context deck's mode. */
  mode?: "pending" | "replay";
  items?: string[];
}

/** One collection a recipe change touched (event.CollectionChange). */
export interface FeedCollectionChange {
  name: string;
  change: "added" | "removed" | "coordinates";
  before?: Record<string, string>;
  after?: Record<string, string>;
}

/** A recipe change's values before and after (event.RecipeChange). */
export interface FeedRecipeDiff {
  collections?: FeedCollectionChange[];
  settings?: { name: string; before: string; after: string }[];
  targets?: { before: string[]; after: string[] };
}

/**
 * One entry of a project's feed (FeedEntry). It carries counts and names,
 * never a sentence; the client renders each in the reader's language.
 */
export interface FeedEntry {
  id: string;
  /** A kind from FEED_KINDS; a kind a newer server adds reads as another string. */
  kind: FeedKind | (string & {});
  /** RFC 3339, with microseconds. */
  at: string;
  actor: FeedActor;
  on_behalf_of?: FeedMember;
  locales?: string[];
  coordinates?: Record<string, string>;
  /** Typed counts, keyed by what they count, such as `files` and `blocks` for a push. */
  counts: Record<string, number>;
  stream?: string;
  /** A run's outcome or a change set's step. */
  state?: string;
  /**
   * Why a parked run stopped: no_progress (the rest waits for review),
   * checks_failing, source_not_ready, needs_credits, needs_ai_key,
   * rate_limited, first_import or read_only.
   */
  stall_reason?: string;
  diff?: FeedRecipeDiff;
  /** The first few items a context change touched; `counts` holds the full number. */
  samples?: FeedSample[];
  /** Who proposed what the actor approved, when that was someone else. */
  proposed_by?: FeedMember[];
  /** The actor approved work of their own, which no other member could approve. */
  approved_alone?: boolean;
  /**
   * The actor kept an item without another person's review, as the workspace
   * lets them: one of their own (`self_warned`), or one with no recorded author
   * (`unknown_author`).
   */
  review_basis?: "self_warned" | "unknown_author";
  /** The reason that the actor of a context change wrote. */
  note?: string;
  /** A run's result per language. */
  standing?: FeedStanding[];
  /** A change set's name. */
  name?: string;
  /**
   * The project the entry is filed under. Absent in the feed of one project, and
   * on an entry about what the workspace shares.
   */
  project?: FeedProject;
  /**
   * The last few texts somebody reviewed or edited, or the first few a push wrote,
   * the changed ones before the new ones. `counts` holds the full numbers.
   */
  texts?: FeedText[];
  /**
   * How many different texts the entry is about. `counts` holds each decision, and
   * a text can be changed and then approved.
   */
  text_count?: number;
  /** What a change set changes, for a reader who may read it. */
  change?: FeedChange;
  /** What a stream's convergence activity did over its period (FeedStreamActivity). */
  activity?: FeedStreamActivity;
  /** What a decision about the terms or the voice led to, once its check has finished. */
  led_to?: FeedLedTo;
  link: FeedLink;
}

/**
 * What a decision led to, counted in translations (store.LedTo): how many were
 * checked for it, how many of those were drafted again, and how many wait for
 * the reader's review.
 */
export interface FeedLedTo {
  checked: number;
  drafted?: number;
  waiting?: number;
  /** They were checked with later decisions, which have the numbers. */
  uncounted?: boolean;
}

/** The project of a feed entry (FeedProject). */
export interface FeedProject {
  id: string;
  name: string;
}

/** A text somebody worked on, with its address in its document (FeedText). */
export interface FeedText {
  place: PassageAddress;
  /** The language they worked in: the source language for the source text. */
  locale: string;
  source: Run[];
  /** The translation as their work left it. Absent for the source text. */
  text?: Run[];
  /** What the text said before, when they changed it. */
  was?: Run[];
}

/** The numbers of a decision, each with a list of its translations. */
export const FEED_LED_SHOWS = [
  "checked",
  "drafted",
  "waiting",
] as const satisfies readonly (keyof FeedLedTo)[];
export type FeedLedShow = (typeof FEED_LED_SHOWS)[number];

/** A translation behind a number of a decision, as it reads now (FeedLedText). */
export interface FeedLedText extends FeedText {
  project: FeedProject;
  stream: string;
}

/** A page of the translations behind a number (GET /:ws/feed/:entry/led-to). */
export interface FeedLedToPage {
  /** The numbers of the decision now. */
  led_to: FeedLedTo;
  /** How many there are. The server lists the ones checked up to a bound. */
  total: number;
  items: FeedLedText[];
}

/** The first of what a change set changes (FeedChange). */
export interface FeedChange {
  ops: { op: string; payload: unknown }[];
  /** It changes more than `ops` holds. */
  more?: boolean;
  /** The concepts the operations name, by id. */
  concept_names?: Record<string, string>;
}

/**
 * A stream's convergence activity over one quiet period: the work its views
 * did, by kind, and each language's state when the stream went quiet
 * (FeedStreamActivity).
 */
export interface FeedStreamActivity {
  views: number;
  drafted: number;
  converged: number;
  check_failed: number;
  held: number;
  needs_person: number;
  languages_passed?: string[];
  languages_behind?: string[];
}

/** One item a context change touched (event.ContextSample). */
export interface FeedSample {
  /** term_rule, note or voice_rule. */
  kind: string;
  operation?: string;
  /** The word a term rule avoids. */
  term?: string;
  /** The word a term rule writes. */
  replacement?: string;
  text?: string;
}

/** One language's standing at the end of a run (FeedStanding). */
export interface FeedStanding {
  locale: string;
  /** shippable, parked or pending. */
  state: string;
  units?: number;
  produced?: number;
}

/** A page of a project's feed (FeedResponse), newest first. */
export interface FeedPage {
  entries: FeedEntry[];
  /** Absent on the last page. */
  next_cursor?: string;
}

/** One review decision a feed entry counts, beside the translation as it stands now. */
export interface FeedDecision {
  /** The translation now, in the deck's shape: a withdrawal names its revision. */
  card: DeckCard;
  /** approved, rejected, or unreviewed for a withdrawal. */
  decision: string;
  at: string;
  /** What the person wrote with the decision. */
  note?: string;
  /** The reason codes chosen with the decision, sorted. */
  reasons?: string[];
  /** The agent host whose shell the person decided in, such as "claude-code". */
  agentHost?: string;
  /** Still the newest decision on the translation, which stands where it left it. */
  current: boolean;
  /** The reader made it and it still holds, so it can be withdrawn. */
  canUndo: boolean;
}

/** The decisions of a review entry of the feed (GET /:ws/:id/feed/:entry/decisions). */
export interface FeedDecisions {
  locale: string;
  decisions: FeedDecision[];
  /** Approvals of a bulk pass, which records no decision per translation. */
  bulkApproved: number;
}

/** The feed's filters (the query parameters of GET /:ws/:id/feed and GET /:ws/feed). */
export interface FeedQuery {
  /** Narrows the feed of a workspace to one project. */
  project?: string;
  kinds?: FeedKind[];
  locale?: string;
  /** Axis values the entries sit at, such as `{ product: "kapi" }`. */
  coordinates?: Record<string, string>;
  actor?: string;
  actorKind?: FeedActorKind;
  /** RFC 3339. */
  since?: string;
  /** RFC 3339: entries before this instant, closing a period with `since`. */
  until?: string;
  cursor?: string;
  limit?: number;
}

export type { ReviewContext };

/**
 * What a reader meets a block inside: a React component's strings, a
 * document's section from its heading to the next, or the blocks around it.
 */
export interface ReviewContainer {
  kind: "component" | "section" | "window";
  /** The component, the section's heading, or the file. */
  title: string;
  item: string;
  locale: string;
  /** The block the container was asked for. */
  focus: string;
  units: ContainerUnit[];
  /** Blocks of the container past what the response holds. */
  moreBefore: boolean;
  moreAfter: boolean;
  /**
   * The first translation waiting in the item after the container: where a
   * reviewer walking a document goes next. Absent when none waits.
   */
  nextWaiting?: string;
  /** The collection of the container's item. */
  collectionId?: string;
  /** Where a component's container runs, when its collection declares a host. */
  preview?: ContainerPreview;
}

/** A preview host a component can be seen running in. */
export interface ContainerPreview {
  /** The host kind, such as `storybook`. */
  kind: string;
  url: string;
  /** The component's source path, which names the story that renders it. */
  sourceFile: string;
}

/** One story, as a Storybook's `index.json` describes it. */
export interface StoryEntry {
  id: string;
  title: string;
  name: string;
  importPath: string;
  type?: string;
}

/** The `index.json` a Storybook serves. */
export interface StoryIndex {
  entries: Record<string, StoryEntry>;
}

/**
 * A part of a language's review deck a reviewer reads whole: one component's
 * strings, or the blocks of one document that belong to no component.
 */
export interface DeckPage {
  kind: "component" | "document";
  /** The component, or the document's file name. */
  title: string;
  item: string;
  collectionId: string;
  component?: string;
  waiting: number;
  /** The page's waiting translations with a failing finding. */
  findings: number;
  /** The page's first waiting translation, which opens its container. */
  firstBlockId: string;
}

/** A language's review deck by page. */
export interface DeckPages {
  locale: string;
  pages: DeckPage[];
  /** The sum of the pages' waiting counts. */
  waiting: number;
  /** Pages past the ones returned. */
  more: boolean;
}

/** One block of a container, laid out by its role. */
export interface ContainerUnit {
  blockId: string;
  item: string;
  key: string;
  /** heading, paragraph, list_item, button, label, link, caption, cell, code or text. */
  role: string;
  /** A heading's level, 1 to 6. */
  level?: number;
  /** The number of an item of a numbered list, such as "3.". */
  marker?: string;
  source: Run[];
  target: Run[];
  targetStatus?: string;
  /** A translation waiting for review. */
  waiting: boolean;
  sourceRevision: string;
  targetRevision: string;
  /** The key a running component looks the string up by. */
  messageKey?: string;
  /**
   * The translation as the runtime's catalog holds it, codes in their native
   * syntax. It goes to a running component and is never drawn.
   */
  runtimeText?: string;
  /**
   * The term check's spans over the source and the translation, run-anchored
   * (unitTerms reads them). A client draws them and matches no text itself.
   */
  overlays?: OverlayView[];
}

/** One term of a concept, in one language. */
export interface ConceptTerm {
  text: string;
  locale: string;
  status: string;
  partOfSpeech?: string;
  note?: string;
}

/** A concept in the workspace terms store: one meaning and its terms in each language. */
export interface Concept {
  id: string;
  domain?: string;
  definition?: string;
  doNotTranslate: boolean;
  terms: ConceptTerm[];
}
