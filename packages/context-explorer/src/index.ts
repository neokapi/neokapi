// @neokapi/context-explorer — framework-level, data-source-agnostic UI for the
// context explorer (Apache-2.0). One component set answers the same three
// questions at any point in the context space; a mount decides which dimensions
// are pinned and which are free.
//
//   • kapi (desktop) drives it against the local project — workspace, project
//     and stream pinned, answers resolved from the recipe and the project store.
//   • Bowrain drives it against its REST API — the dimensions free, so the same
//     views slice a workspace by project, stream, collection, coordinate and
//     language.
//
// Retrieval-first by design: by-location and by-content need no persisted edges
// and answer today. Traversal views widen as the graph does, through the same
// components and the same `reach` field.

// ── The shell ──
export { ContextExplorer } from "./ContextExplorer";
export type { ContextExplorerProps } from "./ContextExplorer";
export { ContextExplorerShape, ProjectMapShape } from "./shapes";
export type { TextLink, TextLinkProps, TextPlace } from "./textLink";

// ── Scope: the provider, the ladder, the filter bar ──
export { ScopeProvider, useScope } from "./ScopeProvider";
export type { ScopeProviderProps, ScopeContextValue } from "./ScopeProvider";
export { LadderBreadcrumbs } from "./LadderBreadcrumbs";
export type { LadderBreadcrumbsProps } from "./LadderBreadcrumbs";
export { ScopeFilterBar, dimensionLabel } from "./ScopeFilterBar";
export type { ScopeFilterBarProps } from "./ScopeFilterBar";

// ── The three panes and by-content search ──
export { GovernsPane } from "./GovernsPane";
export type { GovernsPaneProps } from "./GovernsPane";
export { LivesPane } from "./LivesPane";
export type { LivesPaneProps } from "./LivesPane";
export { RelatesPane } from "./RelatesPane";
export type { RelatesPaneProps } from "./RelatesPane";
export { ContextSearchPanel } from "./ContextSearchPanel";
export type { ContextSearchPanelProps } from "./ContextSearchPanel";

// ── Data source + capabilities ──
export { deriveCapabilities, MINIMAL_CAPABILITIES } from "./source";
export type { ContextDataSource, ExplorerCapabilities, Awaitable } from "./source";
export type {
  CreatePinnedInput,
  PinnedCollection,
  PinnedCollectionsSource,
  PinnedItem,
  PinnedItemInput,
  PinnedListAnswer,
  PinnedReview,
  PinnedReviewLanguage,
  PinnedReviewScope,
  RenamePinnedInput,
} from "./pinned";
export { collectionsHolding, holdsNode, pinnedBlocks, pinnedRef } from "./pinned";
export { LENSES } from "./types";

// ── The scope tuple and its `context://` addresses ──
export {
  LADDER,
  FILTERS,
  clearDimension,
  contextAddress,
  dimensionValue,
  isRoot,
  ladderOf,
  profileAddress,
  withDimension,
} from "./scope";
export type { Dimension, LadderRung, ScopeTuple } from "./scope";

// ── Answer shapes ──
export { SEARCH_GROUP_ORDER } from "./types";
export type {
  AnswerScope,
  CollectionAtPoint,
  ContentAnswer,
  ContentItem,
  ContextChange,
  ContextOperation,
  ContextPoint,
  ContextVoice,
  DecisionContextAnswer,
  ExplainAnswer,
  ExplainAspect,
  ExplainLayer,
  FingerprintPair,
  GovernanceAnswer,
  GoverningContext,
  FeedTouched,
  FeedTouchedItem,
  ImpactAnswer,
  ImpactChange,
  ImpactScope,
  LocaleCoverage,
  LocaleImpact,
  AxisFilter,
  MapAxis,
  MapAxisKind,
  Lens,
  LensGroup,
  LensQuery,
  LensShade,
  LensSummary,
  LensTile,
  MapSlice,
  MapSummary,
  TilePlace,
  MapTile,
  NavDecision,
  BlockContent,
  BlockLimit,
  ContentText,
  NavItem,
  NeighboursAnswer,
  NodeKind,
  ShelfKind,
  OccurrenceRow,
  PrecedentHit,
  ProfileWindow,
  RedraftRequest,
  RedraftResult,
  ResolvedLimit,
  ProjectTermUse,
  ProjectUse,
  RelationSubject,
  RelationsAnswer,
  RuleBinding,
  RungOption,
  ScopeGovernance,
  ScopedQuery,
  SearchAnswer,
  SearchGroup,
  Shelf,
  SimilarAnswer,
  SimilarMode,
  TermHit,
  TermUse,
  TileHealth,
  ValidityWindow,
} from "./types";

// ── Explore: the project map and the Focus pages made of shelves ──
export { ExploreMap } from "./explore/ExploreMap";
export type { ExploreMapProps } from "./explore/ExploreMap";
export { FocusPage } from "./explore/FocusPage";
export { DockedSlice, placeFilters } from "./explore/DockedSlice";
export type { DockedSliceProps } from "./explore/DockedSlice";
export type { FocusPageProps } from "./explore/FocusPage";
export { FocusTrail } from "./explore/FocusTrail";
export type { FocusTrailProps } from "./explore/FocusTrail";
export { ProjectMap, tileId } from "./explore/ProjectMap";
export type { ProjectMapProps } from "./explore/ProjectMap";
export { ShelfCard, ShelfRow } from "./explore/ShelfCard";
export type { ShelfCardProps } from "./explore/ShelfCard";
export { NodeCard } from "./explore/NodeCard";
export { WhyPanel } from "./explore/WhyPanel";
export type { WhyPanelProps } from "./explore/WhyPanel";
export { DecisionFocus } from "./explore/DecisionFocus";
export type { DecisionFocusProps } from "./explore/DecisionFocus";
export { ImpactPreview } from "./explore/ImpactPreview";
export type { ImpactPreviewProps } from "./explore/ImpactPreview";
export type { NodeCardProps } from "./explore/NodeCard";
export { PinMenu } from "./explore/PinMenu";
export type { PinMenuProps } from "./explore/PinMenu";
export { PinnedCollections } from "./explore/PinnedCollections";
export type { PinnedCollectionsProps } from "./explore/PinnedCollections";
export { KIND_ICON, kindLabel, shelfTitle } from "./explore/labels";
export {
  bars,
  lastSegment,
  nodeLabel,
  parseRef,
  pointAxes,
  refString,
  shelfOf,
  squarify,
  tileTint,
  tileTone,
  trailOf,
} from "./explore/model";
export type { PointAxis, TileRect, TileTone, TrailStep } from "./explore/model";
export { explorerPath, exploreLink, parseExploreLink } from "./explore/link";
export type { ExploreLinkTarget } from "./explore/link";
export {
  FILE_AXIS,
  defaultAxis,
  drawingFor,
  formatFilter,
  needsALook,
  nextAxis,
  parseFilter,
  parseRange,
  placeTree,
  shouldAdvance,
  withFilter,
  withoutFilter,
} from "./explore/slice";
export type { PlaceNode, RangeBounds, SliceDrawing, SliceState } from "./explore/slice";
export { axisLabel, rangeLabel, sliceValueLabel } from "./explore/labels";

// ── Lenses: the project map drawn through terms, voices, people or time ──
export { VoiceFocus, ruleFails } from "./explore/VoiceFocus";
export type { VoiceFocusProps } from "./explore/VoiceFocus";
export {
  LensLegend,
  LensMap,
  TimeStrip,
  groupLabel,
  lensLabel,
  lensTileLabel,
  measureLabel,
  periodKindLabel,
} from "./explore/LensViews";
export type { LensMapProps, TimeStripProps } from "./explore/LensViews";
export {
  LENS_GROUP_BY,
  LENS_GROUP_ORDER,
  LENS_MEASURES,
  PERIOD_KINDS,
  droppedFilters,
  isToolActor,
  lensGroups,
  lensTileRef,
  lensTone,
  measureOf,
  parseLens,
  parsePeriod,
  periodLink,
  unavailableReason,
} from "./explore/lens";
export type { LensMeasure, LensTone, NodeLens, PeriodKind, PeriodLink } from "./explore/lens";
export { useLens } from "./explore/useNav";

// ── Presentational atoms (for surfaces composing their own layout) ──
export {
  AddressChip,
  NoteStrip,
  Pane,
  PaneError,
  PaneSkeleton,
  ReachNote,
  ValidityChip,
} from "./atoms";
