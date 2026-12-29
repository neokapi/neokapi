// The voice profile as the backend serves it.
//
// These mirror core/profile's JSON tags one-to-one rather than projecting a
// subset: a field the recipe can author and this surface cannot show is a rule
// governing the project invisibly, which is the defect the Voice page exists to
// close. A field added to the profile appears here and is rendered.

/** How the voice sounds. */
export interface ToneProfile {
  personality?: string[];
  formality?: string;
  emotion?: string;
  humor?: string;
  guidelines?: string;
}

/** How often a pattern may appear before it counts as a violation. */
export interface PatternRate {
  max: number;
  per_words?: number;
}

/** A regular expression the writing must avoid, or must contain. */
export interface Pattern {
  regex: string;
  description: string;
  /** A match fails a check. Unset, a match reports. */
  fails?: boolean;
  /** A match reports whatever `fails` says. */
  advisory?: boolean;
  rate?: PatternRate;
  /** Where it applies: prose, code or heading. Empty means everywhere. */
  scope?: string;
}

/** How the voice is constructed. */
export interface StyleRules {
  active_voice?: boolean;
  sentence_length?: string;
  person_pov?: string;
  contractions?: string;
  prohibited_patterns?: Pattern[];
  required_patterns?: Pattern[];
}

/** One term, what to use instead, and whether a use of it fails a check. */
export interface TermRule {
  /** The wording to avoid. Empty for a preferred form, which rejects nothing. */
  term?: string;
  replacement?: string;
  note?: string;
  /** A use reports without failing a check. */
  advisory?: boolean;
  /** The term is a competitor's name. */
  competitor?: boolean;
  /** Ties the rule to a concept in the terms store. */
  concept_id?: string;
  do_not_translate?: boolean;
  forms?: string[];
  case_sensitive?: boolean;
  scope?: string;
  /** Compared by the grammar check: noun, verb, adjective or adverb. */
  part_of_speech?: string;
}

/** A rewrite that shows the voice rather than describing it. */
export interface VoiceExample {
  before: string;
  after: string;
  explanation?: string;
  category?: string;
}

/** What changes for one language. */
export interface LocaleOverride {
  formality?: string;
  humor?: string;
  person_pov?: string;
  sentence_length?: string;
  contractions?: string;
  active_voice?: boolean;
  /** Takes the place of the profile's own list. An empty list turns it off. */
  prohibited_patterns?: Pattern[];
  /** Takes the place of the profile's own list. An empty list turns it off. */
  required_patterns?: Pattern[];
  cultural_notes?: string;
  example_overrides?: VoiceExample[];
}

/** What changes on one channel: a tone and style that replace the profile's. */
export interface ChannelOverride {
  tone?: ToneProfile;
  style?: StyleRules;
}

/** What changes for one author voice: a tone and style applied after a channel's. */
export interface PersonaOverride {
  tone?: ToneProfile;
  style?: StyleRules;
}

/** How far a profile may promote its own suggested rules without review. */
export interface AutonomyConfig {
  auto_promote_at_count?: number;
}

export interface VoiceConstraintScope {
  locale?: string;
  channel?: string;
  persona?: string;
}

export interface VoiceConstraintException {
  scope: VoiceConstraintScope;
  reason: string;
  approved_by: string;
  approval_ref: string;
}

/** Picks spans by role or by language: exactly one is set. */
export interface VoiceSpanSelector {
  role?: "quotation" | "legal" | "product_name" | "citation" | "code";
  /** A BCP 47 tag, or "other" for any language but the source's. */
  language?: string;
}

export interface VoiceConstraint {
  id: string;
  version: number;
  source: string;
  statement: string;
  kind: "prohibited_pattern" | "guidance" | "keep_span";
  regex?: string;
  /** The spans a keep_span constraint holds to their source wording. */
  span?: VoiceSpanSelector;
  scope?: VoiceConstraintScope;
  exceptions?: VoiceConstraintException[];
}

/** A voice profile, as authored. */
export interface VoiceProfile {
  constraints?: VoiceConstraint[];
  id?: string;
  name: string;
  description?: string;
  tone?: ToneProfile;
  style?: StyleRules;
  examples?: VoiceExample[];
  locales?: Record<string, LocaleOverride>;
  channels?: Record<string, ChannelOverride>;
  personas?: Record<string, PersonaOverride>;
  autonomy?: AutonomyConfig;
  /** The compliance score a target must reach. */
  min_score?: number;
  version?: number;
  version_note?: string;
}

/** A declared validity window, and where it stands at the resolution instant. */
export interface VoiceValidity {
  from?: string;
  to?: string;
  /** "active", "upcoming" or "expired". */
  state: string;
}

/** A binding the instant excluded, and what governs in its place. */
export interface VoiceFallback {
  profile: string;
  expired: boolean;
  boundary?: string;
  /** Empty when the project's default point governs instead. */
  governing?: string;
  message: string;
}

/** The recipe binding that selected a profile. */
export interface VoiceBinding {
  /** "profile" or "pack". */
  kind: string;
  value: string;
}

/** The point a question resolved to. */
export interface VoicePointRef {
  path?: string;
  profile?: string;
  channel?: string;
  collection?: string;
  ref?: string;
  default: boolean;
}

/** One point in the project's context space, and the voice in force there. */
export interface VoicePoint {
  point: VoicePointRef;
  label: string;
  coordinates?: Record<string, string>;
  channels?: string[];
  collections: string[];
  /** The recipe key the governing binding was declared on. */
  field?: string;
  /** A path, `pack:<name>` or `store:<name>`. */
  source?: string;
  binding?: VoiceBinding;
  termstore?: string;
  profile?: VoiceProfile;
  guide?: string;
  validity?: VoiceValidity;
  fallback?: VoiceFallback;
  notes?: string[];
  edit: VoiceEditTarget;
}

/** The profile a save at a point writes, and whether it may. */
export interface VoiceEditTarget {
  /** The id a save writes in the project's voice store. */
  profile?: string;
  writable: boolean;
  /** False when a save would create the profile. */
  exists: boolean;
  /** True when the point reads a voice bound coarser than itself. */
  inherited: boolean;
  reason?: string;
}

/** A problem `kapi voice validate` reports. */
export interface ProfileProblem {
  field?: string;
  message: string;
  /** True when the problem is a note rather than a refusal. */
  warning?: boolean;
}

/** What a save did to the project's rules files: .kapi/rules.md and the
 * per-folder files in .claude/rules/, which state the voice and the rules in
 * force, as `kapi init` writes them. */
export interface RulesFilesDTO {
  /** Project-relative files the save changed. */
  changed?: string[];
  /** Why the files could not be written. */
  warning?: string;
}

/** The result of a save. */
export interface VoiceSaveResult {
  saved: boolean;
  /** The id written in the project's voice store. */
  profile?: string;
  changed: boolean;
  /** The context operation the save left on the project's record. */
  recorded?: string;
  problems: ProfileProblem[];
  guide?: string;
  /** Absent when the profile was refused. */
  rulesFiles?: RulesFilesDTO;
}

/** The values a constrained field accepts, and what happens to one outside. */
export interface FieldValueSet {
  values: string[];
  /** True when a value outside the set is kept and rendered rather than refused. */
  open: boolean;
}

/** Every point the recipe declares, with its voice. */
export interface ProjectVoiceResult {
  /** The instant governance was resolved at. */
  at: string;
  points: VoicePoint[];
  notes?: string[];
}

/** The two values of the active voice, where it is set. */
export const ACTIVE_VOICE: FieldValueSet = { values: ["active", "any"], open: false };

/** The value of the active voice as a person sees it, empty where it is not set. */
export function activeVoiceValue(active?: boolean): string {
  if (active === undefined) return "";
  return active ? "active" : "any";
}

/** The two outcomes a rule can have, as the editor offers them. */
export const RULE_OUTCOMES: FieldValueSet = { values: ["fails", "reports"], open: false };

/** A term rule's outcome as the editor names it: it fails unless it is advisory. */
export function ruleOutcome(advisory?: boolean): "fails" | "reports" {
  return advisory ? "reports" : "fails";
}

/**
 * A pattern's outcome as the editor names it: it fails only when it is marked
 * `fails` and not `advisory`.
 */
export function patternOutcome(pattern: Pick<Pattern, "fails" | "advisory">): "fails" | "reports" {
  return pattern.fails && !pattern.advisory ? "fails" : "reports";
}

/**
 * The pattern with the outcome a person chose: `fails: true` for "fails", and
 * neither key for "reports", the default. `advisory` is cleared either way, so
 * the choice is the whole answer.
 */
export function withPatternOutcome(pattern: Pattern, outcome: string): Pattern {
  const { fails: _fails, advisory: _advisory, ...rest } = pattern;
  return outcome === "fails" ? { ...rest, fails: true } : rest;
}
