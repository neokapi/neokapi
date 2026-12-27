/**
 * Governance profiles: the points a workspace's content occupies in its context
 * space, mirroring the server's `GET /:ws/profiles` aggregation.
 *
 * A profile is derived, not stored. A push declares each collection's
 * coordinates and the voice they resolved to; grouping the collections by point
 * recovers the profiles. The recipe's own `profiles:` regions never cross the
 * wire, so one broad profile governing two points reads here as two points.
 */

/**
 * The voice governing a profile, with the size of what it enforces. The term
 * counts are the workspace terms store's word rules, which every voice in the
 * workspace applies.
 */
export interface ContextProfileVoice {
  id: string;
  name: string;
  description?: string;
  version: number;
  updated_at: string;
  preferred_terms: number;
  forbidden_terms: number;
  competitor_terms: number;
  pattern_rules: number;
  locale_overrides: number;
  channel_overrides: number;
}

/** One collection sitting at a profile's point. */
export interface ContextProfileCollection {
  id: string;
  name: string;
  project_id: string;
  project_name: string;
  stream?: string;
  item_label: string;
  /** "recipe" when a kapi.yaml declares it, "workspace" when the hub created it. */
  owner: string;
}

/**
 * A profile's standing: what the translations its voice governs score on
 * average, as last recorded.
 *
 * Counted by voice, not by point: two points that share a voice share this
 * number. `scored_blocks` counts translations.
 */
export interface ContextProfileChecks {
  score: number;
  scored_blocks: number;
  findings: number;
  last_checked_at?: string;
}

/** One editor of a point. */
export interface ContextProfileEditor {
  user_id: string;
  name?: string;
  email?: string;
  /** The part of the content their membership is limited to; empty for an editor of everything. */
  scope?: string;
  /** The project of the membership that makes them an editor. A person can have several. */
  project_id: string;
}

/**
 * The editors of one point.
 *
 * `covered` is true when the point has an editor of its own. Editors of
 * everything do not make a point covered: the question is which content has
 * nobody who knows it, and an owner who can approve everything steps in where
 * there is nobody else.
 *
 * This reports and never blocks. A part without an editor is a gap in who does
 * what and no defect of the content.
 */
export interface ContextProfileEditors {
  covered: boolean;
  /** The editors whose limited reach includes this point. */
  own: ContextProfileEditor[];
  /** The editors of all of the content. */
  everywhere?: ContextProfileEditor[];
}

export interface ContextProfile {
  /** URL id: "default", `axis~value` pairs joined by ".", or `voice~<id>`. */
  slug: string;
  /**
   * The point's name: the coordinate values joined by a hyphen in alphabetical
   * axis order. A point on the product axis alone is named by its product, the
   * key a recipe declares that profile under in `profiles:`. Empty for the
   * default profile.
   */
  name: string;
  label: string;
  is_default: boolean;
  /** True once a push has placed content at this point. */
  declared: boolean;
  coordinates?: Record<string, string>;
  /** The point's value on the channel axis; it selects an override in the voice. */
  channel?: string;
  voice?: ContextProfileVoice;
  collections: ContextProfileCollection[];
  /** The stored checks that resolved through this profile's voice. Absent when
   *  nothing here has been checked. */
  checks?: ContextProfileChecks;
  /** Who may change the voice and the terms at this point. Absent for a voice
   *  bound to no point, which is not a place and therefore cannot be uncovered. */
  editors?: ContextProfileEditors;
}

/** The vocabulary every profile shares. */
export interface ContextProfileTerms {
  concept_count: number;
}

/** The workspace's most recent context scan. */
export interface ContextProfileScan {
  job_id: string;
  status: string;
  progress: number;
  updated_at: string;
}

export interface ContextProfilesResponse {
  profiles: ContextProfile[];
  /** Every axis the workspace's points name, sorted. */
  axes: string[];
  terms: ContextProfileTerms;
  scan?: ContextProfileScan;
  /** What a scan covers. "workspace": a scan job carries no coordinates. */
  scan_scope: string;
}
