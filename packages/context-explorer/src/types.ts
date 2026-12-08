// The answers the explorer renders (Apache-2.0). Each shape mirrors what the
// engine already produces, so an adapter maps fields rather than re-modelling:
//
//   GovernanceAnswer  ← the by-location resolution (host.ContextAnswer) at kapi,
//                       the profile aggregation (GET /:ws/profiles) at Bowrain
//   SearchAnswer      ← host.ContextSearchResult / context_search
//   RelationsAnswer   ← core/occurrence + the context graph's Uses queries
//
// Notes are carried on every answer because a retrieval result must never be
// ambiguous between "no answer here" and "nowhere to look": the staleness note
// the engine stamps when the graph moved under the reader rides this field.

import type { Run } from "@neokapi/kapi-format";
import type { ScopeTuple } from "./scope.ts";

/** How much of the graph an answer could have come from. */
export type AnswerScope = "project" | "profile" | "workspace";

/** The point a question resolved to. */
export interface ContextPoint {
  path?: string;
  profile?: string;
  channel?: string;
  collection?: string;
  /** The recipe key or binding the resolution came from. */
  ref?: string;
  /** True when nothing finer than the project default governs here. */
  default: boolean;
}

/** The voice profile in force at a point. */
export interface ContextVoice {
  name: string;
  /** Where it was loaded from — a path, `pack:<name>` or `store:<name>`. */
  source?: string;
  /** The recipe key that bound it. */
  field?: string;
  guide?: string;
}

/** A term decision that applies at the point. */
export interface TermHit {
  concept_id: string;
  term: string;
  locale?: string;
  status?: string;
  definition?: string;
  domain?: string;
  replacement?: string;
  discouraged: boolean;
  valid_from?: string;
  valid_to?: string;
  uses?: number;
  use_blocks?: number;
  top_uses?: TermUse[];
}

/** One place a term is used, and the point that place sits at. */
export interface TermUse {
  document?: string;
  block_id?: string;
  locale?: string;
  snippet?: string;
  /** The coordinate the document resolves to, written `profile/channel`. */
  point?: string;
}

/** Wording the project has already approved. */
export interface PrecedentHit {
  entry_id: string;
  text: string;
  locale?: string;
  note?: string;
  discouraged?: string[];
}

/** A governance profile with a validity window, and where that window stands. */
export interface ProfileWindow {
  name: string;
  valid_from?: string;
  valid_to?: string;
  /** "active" | "upcoming" | "expired". */
  state: string;
}

/** A rule bound at the point, with its window. */
export interface RuleBinding {
  id: string;
  label: string;
  /** The gate it runs in — voice, terms, dnt, placeholder, custom. */
  gate?: string;
  severity?: string;
  valid_from?: string;
  valid_to?: string;
  state?: string;
}

/** What governs at one point. */
export interface GovernanceAnswer {
  point: ContextPoint;
  scope: AnswerScope;
  voice?: ContextVoice;
  /** The terms in force, one per concept and language; the pane groups them by concept. */
  terms: TermHit[];
  /** Total concepts scoped here when `terms` is capped. */
  terms_total?: number;
  /**
   * True when `terms` is capped and the surface can count only the terms
   * behind it, not the concepts, so the pane says the list is partial
   * without a total.
   */
  terms_capped?: boolean;
  profiles: ProfileWindow[];
  rules?: RuleBinding[];
  /** Redaction clearance in force here, when the surface knows it. */
  clearance?: string;
  notes: string[];
}

/** One collection sitting at or under the point. */
export interface CollectionAtPoint {
  id: string;
  name: string;
  project?: string;
  stream?: string;
  /** The coordinate it binds to, written `profile/channel`. */
  point?: string;
  items?: number;
}

/** One content item at the point. */
export interface ContentItem {
  id: string;
  /** The document or unit this item belongs to. */
  document?: string;
  collection?: string;
  locale?: string;
  text?: string;
  /** "established" | "translated" | "withheld" | "not_gated" | "pending", when the surface derives it. */
  ship_state?: string;
  /** True when the decision for this item cites a superseded source. */
  stale?: boolean;
}

/** Per-locale coverage at the point. */
export interface LocaleCoverage {
  locale: string;
  units: number;
  covered: number;
  /** "established" | "translated" | "withheld" | "not_gated" | "pending". */
  ship_state?: string;
  stale?: number;
}

/** What lives at one point. */
export interface ContentAnswer {
  point: ContextPoint;
  scope: AnswerScope;
  collections: CollectionAtPoint[];
  items: ContentItem[];
  coverage: LocaleCoverage[];
  /** Total items at the point when `items` is capped. */
  items_total?: number;
  notes: string[];
}

/**
 * What a relations question is about, and the node a navigation answer names
 * (core/contextnav Ref). A point's id is written `profile/channel`, empty for
 * the project default; a decision's is `document|unit|variant`.
 */
export interface RelationSubject {
  kind: NodeKind;
  id: string;
  label?: string;
}

/** The kinds of node navigation starts from and steps to. */
export type NodeKind =
  | "concept"
  | "block"
  | "collection"
  | "point"
  | "document"
  | "voice"
  | "decision"
  | "person";

/**
 * The kinds of item a shelf lists: a node, a block's previous answer from
 * the content memory (`version`, on the previous_versions shelf), a voice's
 * `rule`, or a context `operation` (a voice's revisions and suggestions).
 * The last three are listed and never stepped to.
 */
export type ShelfKind = NodeKind | "version" | "rule" | "operation";

/** One occurrence of a concept in content. */
export interface OccurrenceRow {
  concept_id: string;
  term: string;
  term_locale?: string;
  block_id?: string;
  document?: string;
  collection?: string;
  locale: string;
  matched: string;
  snippet: string;
  /** The project the occurrence sits in; absent at a project-reach answer. */
  project?: string;
  stream?: string;
  /** The status of the spelling this use reached for, where the venue reads it. */
  status?: string;
  /** True when the use reached for a spelling the project discourages. */
  discouraged?: boolean;
}

/** One of a concept's terms as one project uses it, and how it stands there. */
export interface ProjectTermUse {
  term: string;
  locale?: string;
  status?: string;
  discouraged?: boolean;
  occurrences?: number;
}

/**
 * A project's share of a concept's use.
 *
 * Naming the projects is only half the answer. "Is it discouraged here" is a
 * question about the concept AT A COORDINATE — the same word can be admitted on
 * one surface and discouraged on another — so a project's row carries how the
 * concept stands in that project rather than borrowing a workspace-global flag
 * that is the same wherever the reader is standing.
 */
export interface ProjectUse {
  project: string;
  project_name?: string;
  stream?: string;
  blocks?: number;
  occurrences?: number;
  collections?: string[];
  /** The lifecycle status the project's own usage gives the concept. */
  status?: string;
  /** True when the project reached for a spelling a writer must stop using. */
  discouraged?: boolean;
  /** What to say instead, when it is discouraged here. */
  replacement?: string;
  /** The spellings this project reached for. */
  terms?: ProjectTermUse[];
}

/** A unit decision and its source basis. */
export interface BlessingRow {
  unit: string;
  variant?: string;
  status?: string;
  review_state?: string;
  /** The source hash recorded as the decision basis. */
  target_hash?: string;
  project?: string;
  stale?: boolean;
}

/** How a selection relates to the rest of the graph. */
export interface RelationsAnswer {
  subject: RelationSubject;
  /**
   * How far this answer could see. A project-reach answer inside a workspace is
   * a smaller answer, not a wrong one — the pane says so rather than implying
   * the workspace holds nothing.
   */
  reach: "project" | "workspace";
  occurrences: OccurrenceRow[];
  occurrences_total?: number;
  projects: ProjectUse[];
  blessings: BlessingRow[];
  notes: string[];
}

/**
 * One node a navigation answer lists (core/contextnav Item): where to step
 * next, and what identifies it without stepping.
 */
export interface NavItem {
  /**
   * The node to step to. An item on a `version` shelf carries kind `version`
   * and the content-memory entry and language as its id; it is not a node.
   */
  ref: RelationSubject;
  /** A block's source text, shortened; for a version, the source it translated. */
  text?: string;
  /** A previous version's approved translation. */
  target?: string;
  document?: string;
  collection?: string;
  /** The point the item sits at, `profile/channel`; absent for the project default. */
  point?: string;
  /** A block's type, as its reader set it. */
  kind?: string;
  locale?: string;
  status?: string;
  /** How strongly it relates: occurrences, shared terms, matched words, blocks. */
  weight?: number;
  /** When a decision or an operation was recorded (RFC 3339). */
  at?: string;
  /** Who recorded an operation. */
  actor?: string;
}

/** One kind of connection from a node: a count and a page of items. */
export interface Shelf {
  /** uses_term, used_in, used_with, in_collection, sits_at, holds, governs, binds, blessed_by, blesses, decided_by, decided, same_document, previous_versions, same_point_kind, similar_wording, same_terms. */
  relation: string;
  kind: ShelfKind;
  total: number;
  /** True when the venue could count only a lower bound. */
  floor?: boolean;
  offset?: number;
  items: NavItem[];
  note?: string;
  /** Why a shelf with no items has none, when the venue knows a reason other than no match: "no_terms" when the terms store holds no concept. */
  empty?: string;
}

/** A node and its one-hop links, one shelf per relation. */
export interface NeighboursAnswer {
  subject: NavItem;
  /** A block's text in each language it holds, on a block's page. */
  content?: BlockContent;
  /** Each edition measured against the limit it is held to, when a limit binds at the block's place. */
  limits?: BlockLimit[];
  shelves: Shelf[];
  notes: string[];
}

/**
 * A block's text in each language it holds (core/contextnav BlockContent).
 * Each text carries at most `cap` characters and says when it was cut.
 */
export interface BlockContent {
  source: ContentText;
  targets: ContentText[];
  cap: number;
  /**
   * The markup the text is written in: `markdown` for a Markdown document,
   * and for a value in a data file whose text uses Markdown's syntax.
   * Absent for plain text.
   */
  markup?: "markdown";
  /** The block's structural key in its document, which a document preview marks it by. */
  unit?: string;
}

/**
 * One edition of a block measured against its limit (core/contextnav
 * BlockLimit): the hard limit and the surface's guidance for its language,
 * what the text counts, and whether it runs over.
 */
export interface BlockLimit {
  locale?: string;
  limit: ResolvedLimit;
  chars: number;
  lines: number;
  words: number;
  /** Past a hard limit. */
  over?: boolean;
  /** Past the surface's guidance only. */
  over_guidance?: boolean;
  /** The overrun fails a check. */
  fails?: boolean;
}

/** A constraint resolved for one language (core/constraint Limit). */
export interface ResolvedLimit {
  language?: string;
  /** The hard character limit after the language's allowance; absent is unlimited. */
  max_chars?: number;
  base_chars?: number;
  allowance?: number;
  max_lines?: number;
  kind?: string;
  surface?: string;
  form_factor?: string;
  modality?: string;
  /** The surface's guidance for the slot kind. */
  guide?: {
    max_chars?: number;
    base_chars?: number;
    allowance?: number;
    max_lines?: number;
    max_words?: number;
    max_seconds?: number;
    words_per_minute?: number;
    fails?: boolean;
  };
}

/** One edition of a block as plain text. */
export interface ContentText {
  /** The source language, or the edition key (`fr`, `fr;tone=formal`) of a translation. */
  locale?: string;
  text: string;
  /**
   * The edition as runs, for a page that draws its placeholders, paired codes
   * and plural forms. Absent when the text was cut, or from an older server.
   */
  runs?: Run[];
  /** draft, translated or established, when recorded. */
  status?: string;
  truncated?: boolean;
}

/**
 * One node a feed entry affected. A block item carries its source text
 * (`text`) and its translation in each language it holds (`targets`), each
 * cut at the answer's `text_cap` characters and ending in an ellipsis when
 * cut.
 */
export interface FeedTouchedItem extends NavItem {
  /** A block's translation by language. */
  targets?: Record<string, string>;
}

/**
 * The nodes one feed entry affected (GET /:ws/:id/feed/:entry/touched): the
 * blocks a push wrote, the blocks a review roll-up decided on, or for a
 * context change the collections it re-governs and the blocks that hold its
 * term. `floor` marks a count that is a lower bound. The server reads every
 * block item's texts for the page, so a client fetches nothing per row.
 */
export interface FeedTouched {
  entry: string;
  kind: string;
  total: number;
  floor?: boolean;
  offset?: number;
  /** The most characters a block item's source or translation carries. */
  text_cap: number;
  items: FeedTouchedItem[];
  notes: string[];
}

/**
 * A request to draft one block again into one language (POST
 * /:ws/:id/context/redraft): a decision id, or a block's content key with
 * the language and, when the key is ambiguous, the file. The draft is made
 * with the block's prior version and the governance in force now, and lands
 * in review like any draft.
 */
export interface RedraftRequest {
  decision?: string;
  block?: string;
  document?: string;
  locale?: string;
}

/** The queued re-draft job. */
export interface RedraftResult {
  job_id: string;
  status: string;
  document: string;
  unit: string;
  locale: string;
}

/** The ways a block can be like another. A wording match is approximate. */
export type SimilarMode = "point" | "wording" | "terms";

/** A block and the blocks like it, strongest first. */
export interface SimilarAnswer {
  subject: NavItem;
  mode: SimilarMode;
  approximate?: boolean;
  shelf: Shelf;
  notes: string[];
}

/** How a tile's content stands. An absent measure is one the venue cannot answer. */
export interface TileHealth {
  stale?: number;
  awaiting_review?: number;
  /** Blocks whose source runs past a limit, as the last check of each file found them. */
  over_limit?: number;
  /**
   * In a slice: the translatable blocks of the tile's files that have nothing
   * stale, awaiting review or over a limit.
   */
  settled?: number;
}

/**
 * How a slice's axis is drawn: `category` as tiles, `ordered` as a sequence,
 * `range` as bands, `geo` on a map, `structure` (collection, file) as tiles.
 */
export type MapAxisKind = "category" | "ordered" | "range" | "geo" | "structure";

/** One axis a slice can be grouped by, as the project holds it. */
export interface MapAxis {
  /** The axis: product, channel, a declared axis such as brand, or collection or file. */
  name: string;
  kind: MapAxisKind;
  /** The recipe's display name, when it declares one. */
  label?: string;
  /** What a range axis counts. */
  unit?: string;
  /** How many distinct values the axis takes in the slice. */
  values: number;
}

/** A filter of a slice: the files whose value on `axis` sits within `value`, or on no value of it when `value` is empty. */
export interface AxisFilter {
  axis: string;
  value: string;
}

/** The place a tile of a geo axis holds. */
export interface TilePlace {
  name?: string;
  type?: string;
  /** Place ids from the world down to the place. */
  path?: string[];
  /** [lat, lon], when the place states one. */
  centroid?: number[];
}

/** One cell of the project map: a point, a file, a block kind, or one value of a slice's axis. */
export interface MapTile {
  ref:
    | RelationSubject
    | { kind: "kind"; id: string; label?: string }
    | { kind: "coordinate"; id: string; label?: string };
  point?: string;
  voice?: string;
  collections?: number;
  blocks: number;
  translatable: number;
  health: TileHealth;
  /** In a slice: the tile's value on the axis. Empty is the files on no value of it. */
  value?: string;
  /** In a slice: how many files the tile holds. */
  files?: number;
  /** In a slice by a geo axis: the place. */
  place?: TilePlace;
}

/**
 * The project's content on its points, one point by document or kind, or a
 * slice of its files grouped by an axis (`by: "axis"`).
 */
export interface MapSummary {
  by: "point" | "document" | "kind" | "axis";
  point?: string;
  zoom?: boolean;
  tiles: MapTile[];
  blocks: number;
  /** Each health measure the answer could not give, and why. */
  unavailable: string[];
  notes: string[];
  /** In a slice: the axis grouped by, and how the project holds it. */
  group_by?: string;
  axis?: MapAxis;
  /** In a slice: the filters applied. */
  where?: AxisFilter[];
  /** In a slice: every axis the slice can be grouped by next, coarse to fine, collection and file last. */
  axes?: MapAxis[];
  /** In a slice: how many files it holds. */
  files?: number;
}

/** A slice of the project map: group by an axis within filters. */
export interface MapSlice {
  groupBy: string;
  where?: AxisFilter[];
}

/**
 * The lenses (`kapi context map --lens`): the project laid out by one kind of
 * node instead of by place. `places` is the map itself.
 */
export type Lens = "places" | "terms" | "voices" | "people" | "time";

/** Every lens, in the order a picker lists them. */
export const LENSES: readonly Lens[] = ["places", "terms", "voices", "people", "time"];

/** A lens over the project, within the map's filters. */
export interface LensQuery {
  lens: Exclude<Lens, "places">;
  /** `status` for terms, `kind` for people. */
  groupBy?: string;
  where?: AxisFilter[];
  /** The time strip: `day` (default) or `week`, and how many of them. */
  period?: "day" | "week";
  periods?: number;
  limit?: number;
}

/**
 * What a lens tile is shaded by. An absent measure is one the venue could not
 * answer (the summary's `unavailable` says why); zero is an answer.
 */
export interface LensShade {
  /** Blocks that reach for a spelling of the concept the project discourages. */
  breaks?: number;
  /** Open suggestions: on a concept's rules, in a voice's content, or by a person. */
  suggestions?: number;
  /** Check findings in the files a voice governs. */
  findings?: number;
  /** Tone rules whose findings fail a check in the files a voice governs. */
  failing_tone?: number;
  /** Reviews assigned to a person that still wait on them. */
  waiting?: number;
}

/** One node of a lens. A time tile's ref is a `period` named by its first day. */
export interface LensTile {
  ref: { kind: NodeKind | "period"; id: string; label?: string };
  /** The tile's term status or actor kind. */
  group?: string;
  size: number;
  /** A concept's occurrences, where size counts its blocks. */
  uses?: number;
  shade: LensShade;
  /** How many points a voice governs. */
  points?: number;
  /** A period's operations by kind: decision, rule, suggestion, check, push. */
  kinds?: Record<string, number>;
  /** A period's bounds: from its first instant up to, not including, `until`. */
  from?: string;
  until?: string;
}

/** One value of a lens's grouping. */
export interface LensGroup {
  value: string;
  tiles: number;
  size: number;
}

/** A lens over the project (`GET /:ws/:id/context/lens`). */
export interface LensSummary {
  lens: Exclude<Lens, "places">;
  /** What a tile's size counts: blocks, decisions or operations. */
  size: "blocks" | "decisions" | "operations";
  group_by?: string;
  groups?: LensGroup[];
  where: AxisFilter[];
  period?: "day" | "week";
  tiles: LensTile[];
  /** How many nodes the lens holds within the filters; tiles lists the first of them. */
  total: number;
  files: number;
  filtered?: boolean;
  unavailable: string[];
  notes: string[];
}

/**
 * A proposed governance change (`kapi context impact`). `kind` says which
 * fields are read. `constraint` is reserved: constraints are not built yet
 * (#4054), and every venue answers it as not evaluated.
 */
export type ImpactChange =
  | { kind: "move"; collection: string; to: string }
  | { kind: "voice"; profile: string; voice: string }
  | { kind: "term_rule"; term: string; replacement: string; scope?: string; locale?: string }
  | { kind: "constraint"; constraint: { point: string; constraint: string; value?: string } };

/** A governing fingerprint now, and the one the change would put in force. */
export interface FingerprintPair {
  before: string;
  after: string;
}

/** The point a collection resolves to, and the voice bound there. */
export interface ScopeGovernance {
  point?: string;
  voice?: string;
}

/** One collection in one target language under a change. */
export interface LocaleImpact {
  locale: string;
  fingerprint: FingerprintPair;
  changed: boolean;
  /** Approvals standing under the context in force now. */
  current: number;
  /** Current approvals the change would make stale. */
  would_stale: number;
  already_stale: number;
  /** Approvals with no governing basis: reported, never failed. */
  unstamped: number;
  /** Stamped drafts the change would make stale; absent where the venue does not grade drafts. */
  drafts?: number;
  token_estimate: number;
}

/** One collection under a change. */
export interface ImpactScope {
  collection: string;
  before: ScopeGovernance;
  after: ScopeGovernance;
  changed: boolean;
  blocks: number;
  translatable: number;
  /** Tokens to re-draft every translatable block once, priced as `kapi up --plan` prices a block. */
  source_tokens: number;
  locales: LocaleImpact[];
}

/** What a proposed change would do. */
export interface ImpactAnswer {
  change: ImpactChange & Record<string, unknown>;
  evaluated: boolean;
  /** Why the venue cannot evaluate this kind of change. */
  unsupported?: string;
  locales: string[];
  scopes: ImpactScope[];
  totals: {
    collections: number;
    blocks: number;
    would_stale: number;
    already_stale: number;
    unstamped: number;
    drafts?: number;
    token_estimate: number;
  };
  unavailable: string[];
  notes: string[];
}

/** A validity window; each bound a date or an RFC 3339 instant, absent when open. */
export interface ValidityWindow {
  from?: string;
  to?: string;
}

/** One binding resolution checked for an aspect (core/contextnav Layer). */
export interface ExplainLayer {
  /** The recipe key that declared the layer; `defaults` for the project default. */
  field: string;
  /** The point the layer names, `profile/channel`; empty for the project default. */
  point: string;
  /** What the layer binds for the aspect: a voice profile, a terms store. */
  binding?: string;
  binding_field?: string;
  window?: ValidityWindow;
  /** `layered` for a constraints layer, where every key contributes. */
  state: "governs" | "out_of_window" | "not_reached" | "layered";
}

/** The resolution of one aspect of governance. */
export interface ExplainAspect {
  aspect: "voice" | "terms" | "constraints" | "span_rules";
  /** `not_built` names the issue that builds the aspect; `unavailable` says why in the note. */
  status: "resolved" | "unavailable" | "not_built";
  issue?: number;
  layers?: ExplainLayer[];
  binding?: string;
  binding_field?: string;
  window?: ValidityWindow;
  /** The constraints aspect's constraint in force: each layer over the coarser ones. */
  constraint?: {
    max_chars?: number;
    max_lines?: number;
    allowance?: Record<string, number>;
    kind?: string;
    modality?: string;
  };
  note?: string;
}

/** How governance resolved for a block or a file (`kapi context explain`). */
export interface ExplainAnswer {
  subject: NavItem;
  document?: string;
  /** The finest location resolution reads: `file` until block-level points exist. */
  resolves_through: string;
  point: string;
  at?: string;
  fallback?: string;
  aspects: ExplainAspect[];
  notes?: string[];
}

/** One recorded decision, as a venue's ledger holds it. */
export interface NavDecision {
  document: string;
  path?: string;
  unit: string;
  variant: string;
  status?: string;
  review_state?: string;
  actor?: string;
  at: string;
  governing_fingerprint?: string;
}

/** The governing context at an instant. */
export interface GoverningContext {
  at: string;
  point: string;
  fallback?: string;
  voice?: { id: string; name?: string; revision?: number; source?: string };
  term_store?: string;
  terms: number;
  fingerprint?: string;
  /** What was read as it is now rather than reconstructed. */
  limits?: string[];
}

/** One way the governing context differs between the decision and now. */
export interface ContextChange {
  aspect: "point" | "voice" | "terms" | "constraints";
  subject?: string;
  from?: string;
  to?: string;
}

/** One context operation recorded since a decision. */
export interface ContextOperation {
  id: string;
  kind: string;
  subject?: string;
  actor?: string;
  status?: string;
  at: string;
}

/** The context a decision was made in, beside the context now (`kapi context decision`). */
export interface DecisionContextAnswer {
  subject: NavItem;
  decision: NavDecision;
  then?: GoverningContext;
  now?: GoverningContext;
  /** How the reconstruction compares with the fingerprint the decision recorded. */
  check: "matches" | "differs" | "unrecorded" | "unavailable";
  changes: ContextChange[];
  changes_total: number;
  since: ContextOperation[];
  since_total: number;
  notes?: string[];
}

/** One kind of by-content result. Kinds are never merged into one ranking. */
export type SearchGroup =
  | { kind: "terms"; hits: TermHit[] }
  | { kind: "precedent"; hits: PrecedentHit[] }
  | { kind: "profiles"; hits: ProfileWindow[] }
  | { kind: "content"; hits: ContentItem[] };

/** The kinds a group can carry, in the order the panel renders them. */
export const SEARCH_GROUP_ORDER: readonly SearchGroup["kind"][] = [
  "terms",
  "precedent",
  "content",
  "profiles",
] as const;

/** The by-content answer. */
export interface SearchAnswer {
  query: string;
  scope: AnswerScope;
  groups: SearchGroup[];
  notes: string[];
}

/** An option for one dimension of the filter bar, and the next ladder rung. */
export interface RungOption {
  value: string;
  label?: string;
  /** Items at this option, when the surface counts them. */
  count?: number;
}

/** A question asked at a point, with the tuple that scopes it. */
export interface ScopedQuery {
  scope: ScopeTuple;
  /** Cap on each result group. */
  limit?: number;
}
