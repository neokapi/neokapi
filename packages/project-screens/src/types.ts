// The shapes the project screens render. The desktop backend and
// the Bowrain server each produce them; the views read nothing else.

import type { Anchor, PassageAddress, ReplaceTextOp, Run } from "@neokapi/contract-types";

// --- A document (matches backend ReaderFileDTO, backend/reader.go) ---

/** One content file, with its findings and the rules that hold at it. */
export interface ReaderFile {
  /** Project-relative and slash-separated. */
  path: string;
  abs: string;
  format?: string;
  /** The file's source blocks in file order. */
  blocks: ReaderBlock[];
  /** Findings that name no block of the file. */
  document: ReaderFinding[];
  findings: number;
  fixable: number;
  verdict: "passed" | "failed" | "did_not_run";
  /** The context answer for the file, in the order `kapi context <path>` prints it. */
  rules: ReaderRule[];
  rules_total: number;
  /** What could not be read, so that `rules` may not be all of them. */
  attention: string[];
  /** The fixes the change service refused in the last fix, with its reasons. */
  refused: ReaderRefusal[];
}

/** One block of the file. */
export interface ReaderBlock {
  id: string;
  /** The key an address names the block by, where it is not the id. */
  key?: string;
  runs: Run[];
  findings: ReaderFinding[];
}

/** One finding, placed on its block. */
export interface ReaderFinding {
  /** Names the finding among those of its file. */
  id: string;
  block_id?: string;
  position?: Anchor;
  span?: { start: number; end: number };
  /** name, word, tone, or the check that raised it. */
  kind: string;
  label: string;
  fails: boolean;
  suggested?: boolean;
  fixable: boolean;
  /**
   * The operation that writes the fix, in a change set. Absent where the file
   * cannot be edited, such as on a server that receives it from a checkout.
   */
  fix?: ReplaceTextOp;
  /** The translation a target-side finding is about. */
  locale?: string;
}

/** One rule that holds at the file. */
export interface ReaderRule {
  /** tone, name, word, keep or note. */
  kind: string;
  /** The rule as one line. */
  rule: string;
  status: string;
  /** Where the rule is held: terms, a pack, the workspace. */
  from?: string;
  /** Who recorded the rule, and when (RFC 3339), when the answer carries them. */
  by?: string;
  at?: string;
  /** What the voice asks for, on the tone rule alone. */
  voice?: VoiceBrief;
}

/** A voice in the parts a writer reads (core/profile VoiceBrief). A part it does not set is absent. */
export interface VoiceBrief {
  name: string;
  /** What the voice is for. */
  about?: string;
  /** Its tone and style as one sentence. */
  manner?: string;
  guidelines?: string;
  avoid?: string[];
  requires?: string[];
  /** The limits of code comments. */
  comments?: string;
  examples?: { before: string; after: string }[];
  /** The rules it shares with other voices. */
  constraints?: string[];
}

/** One fix the change service refused, with its reason. */
export interface ReaderRefusal {
  finding_id: string;
  reason: string;
}

// --- Context operations: who recorded a rule, where it was seen, the digest ---

/** Who performed a context operation. */
export interface ContextActor {
  /** "person", "agent" or "tool". */
  kind: string;
  /** The person's handle, the agent's client name, or the tool's name. */
  name?: string;
  /** The id one agent run's operations share. */
  session?: string;
  /** The machine the agent ran on, when its name carries one. */
  host?: string;
}

/** Where a subject was seen. */
export interface ContextEvidence {
  path?: string;
  unit?: string;
  quote?: string;
}

/** A term rule as the operation log holds it. */
export interface DigestTermRule {
  /** The word the rule avoids. A rule without one says a word to write. */
  term?: string;
  replacement?: string;
  forms?: string[];
  advisory?: boolean;
}

/** What a digest item is about, as the operation log holds it. */
export interface DigestSubject {
  kind?: string;
  term?: DigestTermRule;
  /** A standing or a language that is not the usual one. The item's sentence says it. */
  entry?: { status?: string; locale?: string };
  memory?: { source: string; target: string; target_locale: string; source_locale?: string };
  text?: string;
}

/** How often the project's content writes a rule's forms. */
export interface DigestUsage {
  preferred: string;
  preferred_count: number;
  rejected: string[];
  rejected_count: number;
  within?: string;
  line: string;
}

/** One rule, suggestion or fact as the digest shows it. */
export interface DigestItem {
  id: string;
  short: string;
  status: string;
  /** "names", "words", "writing" or "memory". */
  theme: string;
  sentence: string;
  subject: DigestSubject;
  quote?: ContextEvidence;
  collection?: string;
  standing?: string;
  usage?: DigestUsage;
  recorded_by: { kind: string; name?: string; session?: string };
  at: string;
  /** Recorded (or established) after the person last looked. */
  new: boolean;
  scope: string;
  keepable: boolean;
  /** A suggestion, or a rule in force, a person can drop. */
  droppable: boolean;
  /** A rule in force a person can apply more widely. */
  widenable: boolean;
  /** The widenings open to a widenable rule: "workspace", and each axis of its point. */
  widen_to?: string[];
  established_at?: string;
  how?: string[];
  /** The later records in which the same author suggested it again. One answer settles all of them. */
  others?: string[];
  /** When it was last suggested, for a suggestion made more than once. */
  last_at?: string;
  /** What accepting it changes, for a suggested edit of a voice. */
  voice?: VoiceQuestion;
}

/** One field of a voice before and after (VoiceChangeDTO). */
export interface VoiceChange {
  /** The field's path in the voice's document: `tone.formality`. */
  field: string;
  from?: string;
  to?: string;
}

/** What accepting a suggested edit of a voice changes (VoiceQuestionDTO). */
export interface VoiceQuestion {
  /** The voice's name. Absent for a voice nothing names. */
  name?: string;
  /** The edit adds the voice. */
  creates?: boolean;
  /** The edit takes the voice away. */
  removes?: boolean;
  /** The project does not hold the voice the edit is about. */
  missing?: boolean;
  /** The fields accepting it changes, each value whole, as the voice reads now
   * and as it then does. A refused change can list fewer and shorter ones. */
  changes: VoiceChange[];
  /** How many more fields change than are listed. */
  omitted?: number;
  /** Why the change cannot be accepted. Absent for one that can. */
  refused?: string;
  /** Names what the question says. Accepting the change sends it back. */
  revision: string;
}

/** A disagreement a person settles by choosing a side. */
export interface DigestConflict {
  sides: DigestItem[];
  by_evidence: boolean;
  reason: string;
}

// --- The Overview and Decide (backend OverviewSummary, RulesDecideViewDTO) ---

/** One content file on the Overview (OverviewSummary). */
export interface OverviewFileRow {
  /** Absolute, for the preview. */
  path: string;
  /** Project-relative and slash-separated, for the row. */
  relative: string;
  format?: string;
  collection?: string;
  /** The file's blocks in the block cache. */
  blocks: number;
  /** The file's findings in the last checks run over the whole project. */
  findings: number;
}

/** One item awaiting a decision on the Overview. */
export interface MapSuggestionRow {
  /** "conflict" (the item is the disagreement's first side) or "suggested". */
  group: "conflict" | "suggested";
  item: DigestItem;
  conflict?: DigestConflict;
  /** Distinct blocks and files the item's evidence names. */
  blocks: number;
  files: number;
}

/** What a check reports once a rule is kept (ReportedDTO). */
export interface RuleReported {
  /** Every block that writes a wording the rule avoids. */
  blocks: number;
  /**
   * The first of them, each at the first such wording: the one the suggestion
   * was seen in, then the others in reading order.
   */
  places: PassageAddress[];
}

/** One form of a word a rule avoids, with what to write in its place (FormOfferDTO). */
export interface FormOffer {
  word: string;
  form: string;
  /** Absent where the rule writes nothing in place of the form. */
  replacement?: string;
}

/**
 * The regular forms of a rule's words that the rule leaves out, and what
 * keeping it with all of them does (OfferDTO). The consequence beside an offer
 * is that of the words alone.
 */
export interface RuleOffer {
  forms: FormOffer[];
  consequence: string;
  reported?: RuleReported;
}

/**
 * What a keep answers about the forms that were shown: the ones to add, and
 * `exact` when the person took one out, so that none is offered again. No
 * answer keeps the words alone, and the offer stays open.
 */
export interface FormAnswer {
  word_forms: FormOffer[];
  exact?: boolean;
}

/**
 * A keep whose outcome the question does not state: one with a form the person
 * typed, or with some of the forms that were offered. `id` names the
 * suggestion, or the side of a disagreement.
 */
export interface KeepAsked {
  id: string;
  form: string;
  word_forms?: FormOffer[];
}

/** What such a keep does, and the forms offered with a typed form (RuleConsequenceDTO). */
export interface RuleConsequence {
  consequence: string;
  reported?: RuleReported;
  also?: RuleOffer;
}

/** One answer to a Decide question (RuleOptionDTO): a form of a name, or one side of a disagreement. */
export interface RuleOption {
  /** One wording of a name. */
  form?: string;
  /** One side of a disagreement: its id, short id and sentence. */
  id?: string;
  short?: string;
  sentence?: string;
  /** Where the project's source writes it. */
  blocks: number;
  files: number;
  /** What keeping this option does, and where a check then reports it. */
  consequence: string;
  reported?: RuleReported;
  /** The other forms of the words this option avoids. */
  also?: RuleOffer;
  /** Who suggested the side, for a disagreement. */
  recorded_by?: ContextActor;
  /** The members whose keep of the side waits for approval. */
  proposed_by?: ContextActor[];
}

/** One question Decide asks about a suggestion (RuleDecisionDTO), as `kapi rules` asks it. */
export interface RuleDecision {
  /** The suggestion's id. A disagreement has none; each option carries its side's. */
  id?: string;
  short?: string;
  kind: "name" | "word" | "note" | "memory" | "voice" | "disagreement";
  question: string;
  /** What a disagreement is about. */
  reason?: string;
  sentence: string;
  /** The wording the question is about, for its row in the list. */
  label: string;
  /** How many wordings a word rule's check reports. */
  avoided: number;
  /** The forms of a name or the sides of a disagreement, the most used first. */
  options: RuleOption[];
  /** The option a keep takes unless the person picks another. */
  chosen: number;
  /** The question takes a form the person types (Other…). */
  other: boolean;
  /**
   * The project's texts are not counted for it yet: blocks, files, consequence
   * and reported say nothing, and the options stand in the order they were
   * recorded in.
   */
  uncounted?: boolean;
  /** What keeping it does and where a check then reports it, for a question with no options. */
  consequence?: string;
  reported?: RuleReported;
  /** The other forms of the words it avoids, for a question with no options. */
  also?: RuleOffer;
  /** The sentence the suggestion was seen in, and its file. */
  seen?: ContextEvidence;
  /** The sentence's place in the project's source as it is now. */
  seen_at?: PassageAddress;
  /**
   * Why there is no such place: the project has no such document, the document
   * does not hold the text, or it holds it more than once.
   */
  seen_lost?: "document" | "text" | "several";
  /** Where a kept rule holds. */
  applies: string;
  recorded_by: ContextActor;
  /** How often they suggested it, for a suggestion made more than once. One answer settles all of them. */
  times?: number;
  /** When they last suggested it (RFC 3339), for a suggestion made more than once. */
  last_at?: string;
  /** What accepting it changes, for a suggested edit of a voice. */
  voice?: VoiceQuestion;
  /** The members whose decision on the suggestion waits for approval, where the host reviews one. */
  proposed_by?: ContextActor[];
  /** The member the question is assigned to, where the host assigns questions. */
  assignee?: ContextActor;
  /** The assigned member's user id, for a picker among the members. */
  assignee_id?: string;
}

/** A member a question can be assigned to. */
export interface ScreenMember {
  /** The user id an assignment names. */
  id: string;
  /** The name the member is shown by. */
  name: string;
  /** The member reading the screen. */
  me?: boolean;
}

/** An answer to a Decide question: "drop" is Not a rule, or leaves a voice as it is. */
export type RuleAnswer = "keep" | "drop" | "later";

/** What one answer recorded (RuleDecideResultDTO). */
export interface RuleDecideResult {
  answer: RuleAnswer;
  kept: number;
  dropped: number;
  later: number;
  /**
   * The members whose change to the rule still waits for a reviewer. The
   * answer stands as a suggestion beside it, and the question stays open.
   */
  proposed_by?: ContextActor[];
}

/** One rule in force: what it says, where it comes from and holds, and who kept it when. */
export interface KeptRule {
  /** tone, name, word, keep or note. */
  kind: string;
  rule: string;
  /** Where the rule is held: terms, a pack, the workspace, the voice profile. */
  from?: string;
  /** Where the rule holds. */
  applies: string;
  kept_by: ContextActor;
  /** RFC 3339. */
  kept_at: string;
}

/** Every question Decide asks about one project (RulesDecideViewDTO). */
export interface RulesDecideView {
  project: string;
  project_name: string;
  decisions: RuleDecision[];
  /** The counts `kapi rules list` opens with. */
  rules: number;
  suggested: number;
  narrowed: number;
  /** The first look at the project runs, so more questions can follow. */
  looking?: boolean;
}

/** Everything the Overview renders, in one read (OverviewSummary). */
export interface OverviewSummary {
  project_key?: string;
  files: number;
  blocks: number;
  rules: number;
  /** Findings of the last whole-project checks run; null when none has run. */
  findings: number | null;
  checked_at?: string;
  /** Files the block cache holds blocks for, and when the store sync last found it current. */
  read_files: number;
  read_at?: string;
  suggested: number;
  conflicts: number;
  awaiting: number;
  /** The first look at the project runs, so an empty list of suggestions is not the answer yet. */
  looking?: boolean;
  target_languages: string[];
  file_rows: OverviewFileRow[];
  suggestions: MapSuggestionRow[];
  /** A first project's steps, while one that stays done is open; absent once set up. */
  steps?: OverviewStep[];
  /**
   * How the project's assistants stand. An outdated one is connected, and
   * `kapi connect` has files of its to update. Absent for a host that reads no
   * assistant.
   */
  assistant?: "connected" | "outdated" | "not_connected";
}

/** One step of a first project, in the order "Your first project" takes them. */
export interface OverviewStep {
  id: "decide" | "check" | "fix" | "connect" | "share";
  /** Somebody did it, or the project shows that it was done before. */
  done: boolean;
  /** What is left: items awaiting a decision, or failing findings. */
  count?: number;
}
