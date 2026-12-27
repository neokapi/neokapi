export { default as ThemedVideo } from "./ThemedVideo";
export { default as ThemedImage } from "./ThemedImage";
export { default as PendingMedia } from "./PendingMedia";
export { default as OutdatedNotice } from "./OutdatedNotice";
export type { OutdatedKind, OutdatedNoticeProps } from "./OutdatedNotice";
export { KapiLink, BowrainLink } from "./CrossSiteLink";
export { default as DocsSearch, openDocsSearch } from "./search/DocsSearch";
export type { DocsSearchLabels } from "./search/DocsSearch";
export { default as DecisionLinks } from "./DecisionLinks";
export { DECISION_PROPS, decisionPages, isDecision } from "./decisionPages";
export { readCdnConfig, cdnEnabled, cdnHref } from "./cdn";
export type { CdnConfig } from "./cdn";

// Cookieless analytics shared by both docs sites (key-gated; see analytics.ts).
export { initDocsAnalytics, captureDocsEvent, captureDocsPageview } from "./analytics";
export type { DocsAnalyticsOptions } from "./analytics";

// Diagram kit — uniform, theme-aware SVG diagrams shared by both docs sites.
// Each component imports its own `diagram.css`, so the styles ship with the
// component (no separate CSS import needed at the consumer).
export {
  ArchitectureDiagram,
  PipelineDiagram,
  StreamDiagram,
  RoundTripDiagram,
  PhaseFlow,
  LanesDiagram,
  SwimlaneDiagram,
  RedactionDiagram,
  AxisLadderDiagram,
  AxisFamiliesDiagram,
  CycleDiagram,
  PlaceGraphDiagram,
  TypeDiagram,
  GatedLoopDiagram,
  ReuseLadderDiagram,
} from "./diagram";
export type {
  ArchitectureDiagramProps,
  PipelineDiagramProps,
  PipelineStage,
  StageRole,
  StreamDiagramProps,
  StreamItem,
  StreamRole,
  RoundTripDiagramProps,
  PhaseFlowProps,
  PhaseNode,
  LanesDiagramProps,
  LaneThread,
  SwimlaneDiagramProps,
  SwimlaneActor,
  SwimlaneMessage,
  RedactionDiagramProps,
  RedactSpan,
  AxisLadderDiagramProps,
  AxisRung,
  AxisFamiliesDiagramProps,
  AxisFamily,
  CycleDiagramProps,
  CycleStep,
  PlaceGraphDiagramProps,
  PlaceGraphNode,
  PlaceGraphMadeOf,
  TypeDiagramProps,
  TypeBox,
  TypeField,
  TypeEdge,
  GatedLoopDiagramProps,
  LoopNode,
  LoopPhase,
  LoopGate,
  LoopDone,
  LoopRole,
  ReuseLadderDiagramProps,
  ReuseRung,
} from "./diagram";
export { RelationGraphDiagram } from "./diagram";
export type { RelationGraphDiagramProps, RelationNode, RelationEdge } from "./diagram";

// Capability evidence: the operation inventory and observation history shared
// by the format maturity dashboard and the connector maturity page.
export {
  CapabilityCoverage,
  CapabilityInventory,
  CapabilityState,
  ObservationList,
  operationChanges,
} from "./capability";
export type {
  Capability,
  CapabilityLabels,
  CapabilityInventoryProps,
  CapabilitySubject,
  CoverageLabels,
  Observation,
  ObservationListProps,
  OperationChange,
  Profile,
} from "./capability";
