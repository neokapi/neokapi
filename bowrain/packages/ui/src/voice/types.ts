/** Voice types matching Go core/profile package */

import type { Anchor } from "@neokapi/contract-types";

export type { Anchor };

export interface ToneProfile {
  personality: string[] | null;
  formality: "casual" | "neutral" | "formal" | "technical";
  emotion: "warm" | "neutral" | "authoritative";
  humor: "none" | "light" | "frequent";
  guidelines?: string;
}

export interface Pattern {
  regex: string;
  description: string;
  /** A match fails a check. Unset, a match reports. */
  fails?: boolean;
  /** A match reports whatever `fails` says. */
  advisory?: boolean;
}

export interface StyleRules {
  active_voice: boolean;
  sentence_length: "short" | "medium" | "varied";
  person_pov: "first_plural" | "second" | "third";
  contractions: "always" | "sometimes" | "never";
  prohibited_patterns?: Pattern[];
  required_patterns?: Pattern[];
  /** The rules for comments in code, which a checkout sets and the web keeps. */
  comments?: Record<string, unknown>;
}

/**
 * A word rule: a term, what to write instead, and whether a use of it fails.
 * Word rules are terms, held in the workspace terms store. Mirror of Go
 * core/profile.TermRule.
 */
export interface TermRule {
  term?: string;
  replacement?: string;
  note?: string;
  /** A use of the term reports without failing a check. */
  advisory?: boolean;
  /** The term is a competitor's name. */
  competitor?: boolean;
  concept_id?: string;
}

export interface VoiceExample {
  before: string;
  after: string;
  explanation?: string;
  category?: "tone" | "style" | "vocabulary";
}

export interface LocaleOverride {
  formality?: string;
  humor?: string;
  person_pov?: string;
  cultural_notes?: string;
  example_overrides?: VoiceExample[];
}

/**
 * ChannelOverride adjusts the voice on one channel: its tone and style replace
 * the resolved ones. Mirror of Go core/profile.ChannelOverride.
 */
export interface ChannelOverride {
  tone?: ToneProfile;
  style?: StyleRules;
}

/**
 * PersonaOverride layers an individual author's voice on top of the profile:
 * a tone and style that replace the resolved ones, applied after any
 * channel's. Mirror of Go core/profile.PersonaOverride.
 */
export interface PersonaOverride {
  tone?: ToneProfile;
  style?: StyleRules;
}

export interface VoiceProfile {
  id: string;
  name: string;
  description?: string;
  tone: ToneProfile;
  style: StyleRules;
  examples: VoiceExample[] | null;
  locales?: Record<string, LocaleOverride>;
  channels?: Record<string, ChannelOverride>;
  personas?: Record<string, PersonaOverride>;
  workspace_id: string;
  /**
   * The minimum voice-compliance score (0–100) a block must reach to count as
   * compliant. Absent or 0 means the default bar (complianceBar / core/profile's
   * DefaultMinScore).
   */
  min_score?: number;
  version: number;
  /** Replaced on every write; a delete names the revision it was based on. */
  revision?: string;
  created_at: string;
  updated_at: string;
  created_by?: string;
}

export type Dimension = "tone" | "style" | "vocabulary" | "clarity" | "compliance";

/**
 * A reviewer's in-place correction (original → corrected), fed to the
 * correction-learning loop via `POST /:ws/:id/voice/:ref/corrections`.
 * Repeated corrections surface as candidate rules and, past the profile's
 * threshold, are proposed for review in the project; a kept rule is checked. `profile_id` is the
 * bound voice profile — resolved from `stream.properties.voice_profile_id`
 * (falling back to the workspace default).
 */
export interface VoiceCorrectionRequest {
  profile_id: string;
  block_id?: string;
  dimension: Dimension;
  original_text: string;
  corrected_text: string;
  finding_id?: string;
}

/** Server acknowledgement of a stored correction. */
export interface VoiceCorrectionResult {
  /** The term of the rule this correction proposed for review, when it reached the threshold. */
  proposed?: string;
}

export type VoiceSeverity = "neutral" | "minor" | "major" | "critical";

/**
 * One voice finding, exactly as `core/check.Finding` serializes it — the shape
 * the profile check, the draft check and the stored brand scores all emit.
 *
 * Two fields used to be described wrongly, and both failed silently. The
 * grouping field is `category` on the wire, not `dimension`: the findings list
 * read `finding.dimension` and rendered an empty chip for every server-sourced
 * finding, and `ContextScanLiveTester` carried a normaliser to paper over it on
 * the one path it knew about. And `position` is a run-anchored
 * {@link Anchor}, not `{start, end}` character offsets — a consumer that
 * believed the declaration would have indexed into the wrong thing.
 *
 * `position` is optional because a finding need not locate anything: a checker
 * that judges the whole block leaves it at the zero range.
 */
export interface VoiceFinding {
  /**
   * Groups the finding. A voice check reports a {@link Dimension}; the field
   * is free-form on the Go side so a new checker adds a category without
   * touching the core, and it is typed as such here.
   */
  category: string;
  /**
   * Whether the finding fails a check, as the rule that raised it decides: a
   * rule fails unless it is marked advisory, and a style measure reports.
   */
  fails: boolean;
  message: string;
  suggestion?: string;
  /** Run-anchored span over the checked runs. */
  position?: Anchor;
  original_text?: string;
  /**
   * The checker that produced this finding, stamped when it was recorded.
   * Several checkers accumulate into one annotation and only the last of them
   * is named on it, so a consumer holding findings alone — a flow run's report,
   * where the steps are whatever the recipe declared — reads this to attribute
   * each one. Optional: a finding recorded before the stamp existed carries
   * none, and a single-checker surface already knows the answer.
   */
  check?: string;
  /** Checker-specific detail: the matched rule id, a replacement, a concept id. */
  metadata?: Record<string, string>;
  /**
   * Marks a finding raised by a suggested rule, one nobody has kept. It never
   * fails and weighs nothing in the score; read it to show the finding as the
   * suggestion it is rather than as a rule that was broken.
   */
  suggested?: boolean;
}

export interface DimensionScore {
  dimension: Dimension;
  score: number;
  penalty: number;
  issues: number;
}

export interface VoiceComplianceScore {
  overall: number;
  dimensions: DimensionScore[];
  findings: VoiceFinding[];
  word_count: number;
  profile_id: string;
}

/** What a stream's present translations score against the voice where each sits. */
export interface VoiceSummary {
  stream: string;
  /** The mean score; null while no translation has one. */
  overall: number | null;
  /** The translations with a score, and the ones still waiting for theirs. */
  texts: number;
  waiting: number;
  dimensions?: DimensionScore[];
  languages: VoiceLanguageSummary[];
}

/** The part of a summary one voice has in one language. */
export interface VoiceLanguageSummary {
  locale: string;
  profile_id: string;
  overall: number | null;
  texts: number;
  waiting: number;
  issues: number;
}

/** What the translations a project held at the end of one day scored on average. */
export interface ScoreTrend {
  /** YYYY-MM-DD, in UTC. */
  date: string;
  avg_score: number;
  count: number;
  /** Translations the pass had not reached yet: the average leaves them out. */
  waiting: number;
}

export interface CreateVoiceProfileRequest {
  name: string;
  description?: string;
  tone: ToneProfile;
  style: StyleRules;
  examples: VoiceExample[] | null;
  personas?: Record<string, PersonaOverride>;
  /**
   * The profile's own compliance bar (0–100); omitted or 0 means the default
   * (complianceBar / core/profile's DefaultMinScore). Authored content, not
   * server-managed metadata: the bar decides which blocks the ship gate and
   * bulk approve-passing count as compliant, so every write surface carries it.
   */
  min_score?: number;
}

// ── Correction-learning loop (AD-019) ──────────────────────────────────────

/** A word rule derived from repeated corrections. */
export interface SuggestedRule {
  term: string;
  replacement: string;
  correction_count: number;
  dimension: Dimension;
  /** The concept the phrasing already denotes in the workspace's terms, when it denotes one. */
  concept_id?: string;
}

export type RuleDecisionStatus = "pending" | "approved" | "rejected" | "promoted";

/** A suggested rule paired with the team's decision about it. */
export interface CandidateRule extends SuggestedRule {
  status: RuleDecisionStatus;
  promoted_version?: number;
  auto?: boolean;
  decided_by?: string;
  decided_at?: string;
}

/** Outcome of a voice compliance drift analysis. */
export interface DriftResult {
  drifted: boolean;
  recent_avg: number;
  baseline_avg: number;
  drop: number;
  recent_days: number;
  recent_count: number;
  reason?: string;
}

// ── Workspace voice compliance rollup ──────────────────────────────────────

/** Coarse score-trend direction; "" when a project has no history yet. */
export type VoiceTrend = "up" | "down" | "flat" | "";

/** One project's row in the workspace voice compliance rollup. */
export interface VoiceRollupEntry {
  project_id: string;
  project_name: string;
  /** Effective bound profile (resolution ladder); absent when nothing is bound. */
  profile_id?: string;
  profile_name?: string;
  /**
   * Why the row names no profile although one is bound: it could not be read
   * just now, or nothing can be held to it. Absent when none is bound.
   */
  voice_state?: "unread" | "unusable";
  /** What its translations scored on average when last recorded; null when none had a score. */
  overall: number | null;
  dimensions?: DimensionScore[];
  trend: VoiceTrend;
  drift?: DriftResult;
  scored_blocks: number;
  /** When that was recorded; null when never. */
  last_scored_at: string | null;
}

/** The workspace-wide voice compliance rollup, plus its pagination envelope. */
export interface VoiceRollup {
  projects: VoiceRollupEntry[];
  total: number;
  limit: number;
  offset: number;
}

/** Query options for the rollup: pagination + drift-window overrides. */
export interface VoiceRollupOptions {
  limit?: number;
  offset?: number;
  recentDays?: number;
  minScore?: number;
  dropPoints?: number;
}
