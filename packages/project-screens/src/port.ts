// The port a host implements to draw the project screens: the reads the
// Overview, Decide and the panel beside a document render from, and the actions a
// person can take on them. Each action is optional. A screen given no action draws no control for
// it, so a port with the reads alone is a read-only preview.

import type { Passage, PassageAddress, PassageRequest } from "@neokapi/contract-types";
import type {
  ContextActor,
  KeptRule,
  OverviewSummary,
  ReaderFile,
  RuleAnswer,
  FormAnswer,
  KeepAsked,
  RuleConsequence,
  RuleDecideResult,
  RulesDecideView,
  ScreenMember,
} from "./types";

/** A place a screen leads to. The host maps each to a view of its own. */
export type ScreenTarget =
  | { kind: "overview" }
  /**
   * One document, at one block when one is named. `from` is
   * the Overview row of the question it was opened from, for the way back. `at`
   * is the whole address of the place, for a host with a view of the document
   * that opens at an edition and at words.
   */
  | { kind: "reader"; path: string; block?: string; from?: string; at?: PassageAddress }
  /** The questions Decide asks, on one Overview row when one is named (`suggested:<id>`). */
  | { kind: "rules"; row?: string }
  /** The rules in force. */
  | { kind: "kept" }
  | { kind: "checks" }
  | { kind: "blocks" }
  /** Setting up a project whose folder is empty or matches a preset. */
  | { kind: "setup" }
  | { kind: "connect-assistant" }
  /** Where the project's rules are shared. */
  | { kind: "share" };

/** How a screen leads elsewhere. A target the host cannot open hides its control. */
export interface ScreenNavigation {
  navigate: (target: ScreenTarget) => void;
  /** Whether the host opens a target. Absent, it opens every one. */
  canNavigate?: (target: ScreenTarget) => boolean;
}

/** Whether a navigation opens a target. */
export function opens(nav: ScreenNavigation, target: ScreenTarget): boolean {
  return nav.canNavigate ? nav.canNavigate(target) : true;
}

/**
 * What a host implements for the screens to read and act through. A screen
 * reads again whenever it is given another port object, so a host keeps the
 * port stable across renders (`useMemo`) rather than building it inline.
 */
export interface ProjectScreensPort {
  /** One document. Its rules are for text in `language`, the original's when absent. */
  readerFile(path: string, language?: string): Promise<ReaderFile>;
  /**
   * The questions to decide. A host whose count takes a while marks them
   * `uncounted` and answers the counts from decideCounts.
   */
  decideView(): Promise<RulesDecideView>;
  /**
   * The same questions with their counts, read beside decideView. The signal
   * ends it when nobody waits for the answer. Absent, decideView counts.
   */
  decideCounts?(signal: AbortSignal): Promise<RulesDecideView>;
  /** One place in its document. It rejects with a `PassageRefused` for a place that is gone. */
  passage(request: PassageRequest): Promise<Passage>;
  /** The rules in force and who kept each. Absent, Kept by is not drawn. */
  keptRules?(): Promise<KeptRule[]>;
  /** What a keep does that its question does not state. */
  decideConsequence?(asked: KeepAsked): Promise<RuleConsequence>;
  /** Record an answer. Absent, Decide draws no Keep, Not a rule or Later. */
  decide?(
    id: string,
    answer: RuleAnswer,
    form?: string,
    revision?: string,
    forms?: FormAnswer,
  ): Promise<RuleDecideResult>;
  /**
   * Assign a question to a member, or to no one. Absent, Decide draws no
   * Assigned to column, picker or filter.
   */
  assign?(id: string, userId: string | null): Promise<void>;
  /** The members a question can be assigned to, read where assign is present. */
  members?(): Promise<ScreenMember[]>;
  /** The name a person is shown by. Absent, or answering nothing, a person with no name is "you". */
  actorName?(actor: ContextActor): string | undefined;
  /** Call onChange when what a screen reads changes. Answers the function that stops it. */
  subscribe?(onChange: (what: "overview" | "reader" | "decide") => void): () => void;
}

/** What the Overview reads as well. */
export interface OverviewPort extends ProjectScreensPort {
  overviewSummary(): Promise<OverviewSummary>;
}
