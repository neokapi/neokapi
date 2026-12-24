// @neokapi/concept-ui holds the framework-level model for browsing a concept
// knowledge base (Apache-2.0): the ConceptDataSource adapter a view reads from,
// the concept types, naming and grouping rules, and a few small atoms. Kapi
// Desktop connects it to the local terms store and Bowrain to its REST API; each
// draws its own list and record on top.

// ── Adapter + capabilities ──
export { deriveCapabilities, resolveCapabilities } from "./adapter";
export type {
  ConceptDataSource,
  ConceptCapabilities,
  ConceptQuery,
  ConceptListResult,
  Awaitable,
} from "./adapter";

// ── Types ──
export { TERM_STATUSES, RELATION_TYPES } from "./types";
export type {
  Concept,
  ConceptSummary,
  Term,
  TermStatus,
  TermSource,
  Relation,
  RelationType,
  RelationInput,
  Validity,
  Market,
  Observation,
  ObservationKind,
  Comment,
  TimelineEvent,
  TimelineKind,
  WhereUsed,
  TermRef,
  TermPatch,
} from "./types";

// ── Shared vocabulary (labels, status colours, naming) ──
export {
  TERM_STATUS_CLASS,
  TERM_STATUS_LABEL,
  primaryName,
  isBannedStatus,
  isPreferredStatus,
} from "./concept-meta";
export type { ConceptNaming } from "./concept-meta";

// ── Naming hints, shared down a view's subtree ──
export { ConceptNamingProvider, useConceptName } from "./naming";

// ── Grouping (terms by locale, relations by type) ──
export { termsByLocale } from "./grouping";
export type { LocaleTerms, RelationGroup, RelationItem } from "./grouping";
export { buildRelationView } from "./relations-group";
export type { RelationView } from "./relations-group";

// ── Presentational atoms ──
export { LocalePill, EmptyHint, ErrorHint } from "./atoms";

// ── Hooks ──
export { useResource } from "./useResource";
export type { ResourceState } from "./useResource";
export { useContainerWidth } from "./useContainerWidth";
