// @neokapi/project-screens: the project screens kapi-desktop and the Bowrain
// web app both draw (the Overview, Decide and what stands beside a document), with
// the shapes they render (Apache-2.0). Each app reads its own backend and passes the data in.

export type {
  ContextActor,
  ContextEvidence,
  DigestConflict,
  DigestItem,
  DigestSubject,
  DigestTermRule,
  DigestUsage,
  KeptRule,
  OverviewFileRow,
  MapSuggestionRow,
  OverviewStep,
  OverviewSummary,
  ReaderBlock,
  ReaderFile,
  ReaderFinding,
  ReaderRefusal,
  ReaderRule,
  RuleAnswer,
  FormAnswer,
  FormOffer,
  KeepAsked,
  RuleConsequence,
  RuleOffer,
  RuleDecideResult,
  RuleDecision,
  RuleOption,
  RuleReported,
  RulesDecideView,
  ScreenMember,
  VoiceChange,
  VoiceQuestion,
  VoiceBrief,
} from "./types";

export type { OverviewPort, ProjectScreensPort, ScreenNavigation, ScreenTarget } from "./port";
export { opens } from "./port";

export {
  DecideShape,
  DocumentChecksShape,
  DocumentsTableShape,
  KeptRulesShape,
  NeedsYouShape,
  OverviewShape,
  ReviewFiltersShape,
  ReviewQueueShape,
  ReviewShape,
} from "./shapes";

export { ConflictLine, ConflictQuestion, RuleLine, RuleSentence, themeLabel } from "./DigestRule";
export {
  RecordedBy,
  RecordedMark,
  formerMember,
  memberName,
  personName,
  toolName,
  unnamedMember,
} from "./RecordedBy";

export { OverviewView, ReadLine, decideRowKey, type OverviewViewProps } from "./OverviewView";
export { OverviewSteps, type OverviewStepsProps } from "./OverviewSteps";
export { FilesList, type FilesListProps } from "./FilesList";
export {
  DocumentsView,
  type DocumentItem,
  type DocumentLinkProps,
  type DocumentStanding,
  type DocumentTarget,
  type DocumentsFilter,
  type DocumentsViewProps,
} from "./DocumentsView";
export { DocumentChecks, type DocumentChecksProps, type FixAll } from "./DocumentChecks";
export {
  canSuggest,
  ownerLine,
  useDocumentText,
  type DocumentText,
  type DocumentTextPort,
  type TextRights,
} from "./DocumentText";
export { KeptRulesView, type KeptRulesViewProps } from "./KeptRulesView";
export {
  DecideView,
  answerArgs,
  decisionForRow,
  type DecidePick,
  type DecideViewProps,
} from "./DecideView";
export { decisionKey, type DecideCounts } from "./counts";
export {
  DecideScreen,
  KeptRulesScreen,
  OverviewScreen,
  QuestionScreen,
  type DecideScreenProps,
  type KeptRulesScreenProps,
  type OverviewScreenProps,
  type QuestionScreenProps,
} from "./screens";

export {
  DecisionActs,
  DecisionBar,
  isPageKey,
  usePageKeys,
  isSubmitKey,
  type DecisionAction,
  type DecisionActsProps,
  type DecisionBarProps,
} from "./DecisionBar";
export type { Why } from "./AskWhy";
export {
  QUEUE_KINDS,
  entryLine,
  proposalLine,
  knownKinds,
  queueKey,
  queueTotal,
  type QueueConflict,
  type QueueCorrection,
  type QueueCounts,
  type QueueEntry,
  type QueueFilter,
  type QueueKind,
  type QueuePage,
  type QueueTerm,
  type WordProposal,
} from "./queue";
export { shown } from "@neokapi/kapi-format";
export {
  NEEDS_YOU_COVER,
  LookingAtFiles,
  NeedsYou,
  NeedsYouFrame,
  NeedsYouPaused,
  NeedsYouRow,
  waitingLabel,
  type NeedsYouFrameProps,
  type NeedsYouLinkProps,
  type NeedsYouProps,
  type PausedWork,
} from "./NeedsYou";
export { ReviewView, queueKindLabel, type QueueScope, type ReviewViewProps } from "./ReviewView";
