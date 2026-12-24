// The port a host implements to draw the project screens: the three reads the
// Overview, the Reader and Decide render from, and the actions a person can take on
// them. Each action is optional. A screen given no action draws no control for
// it, so a port with the reads alone is a read-only preview.

import type { Passage, PassageAddress, PassageRequest } from "@neokapi/contract-types";
import type {
  ContextActor,
  KeptRule,
  OverviewSummary,
  ReaderFile,
  ReaderFixFiled,
  RuleAnswer,
  RuleConsequence,
  RuleDecideResult,
  RulesDecideView,
  ScreenMember,
} from "./types";

/** A place a screen leads to. The host maps each to a view of its own. */
export type ScreenTarget =
  | { kind: "overview" }
  /**
   * One content file in the Reader, at one block when one is named. `from` is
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
  overviewSummary(): Promise<OverviewSummary>;
  readerFile(path: string): Promise<ReaderFile>;
  decideView(): Promise<RulesDecideView>;
  /** One place in its document. It rejects with a `PassageRefused` for a place that is gone. */
  passage(request: PassageRequest): Promise<Passage>;
  /** The rules in force and who kept each. Absent, Kept by is not drawn. */
  keptRules?(): Promise<KeptRule[]>;
  /** What keeping a name with a typed form does. */
  decideConsequence?(id: string, form: string): Promise<RuleConsequence>;
  /** Record an answer. Absent, Decide draws no Keep, Not a rule or Later. */
  decide?(
    id: string,
    answer: RuleAnswer,
    form?: string,
    revision?: string,
  ): Promise<RuleDecideResult>;
  /**
   * Assign a question to a member, or to no one. Absent, Decide draws no
   * Assigned to column, picker or filter.
   */
  assign?(id: string, userId: string | null): Promise<void>;
  /** The members a question can be assigned to, read where assign is present. */
  members?(): Promise<ScreenMember[]>;
  /**
   * Apply one finding's fix and answer with the file read again, or file it as
   * a proposal and answer with what was filed. Absent, the Reader draws no Fix.
   */
  fixFinding?(path: string, findingId: string): Promise<ReaderFile | ReaderFixFiled>;
  /** Apply every fix in a file, or file each as a proposal, and answer as fixFinding does. */
  fixFile?(path: string): Promise<ReaderFile | ReaderFixFiled>;
  /** Run the checks over the whole project. Absent, the Overview draws no check action. */
  runChecks?(): Promise<void>;
  /** The name a person is shown by. Absent, or answering nothing, a person with no name is "you". */
  actorName?(actor: ContextActor): string | undefined;
  /** Call onChange when what a screen reads changes. Answers the function that stops it. */
  subscribe?(onChange: (what: "overview" | "reader" | "decide") => void): () => void;
}
