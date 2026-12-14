// The words for values the server sends as identifiers: a node's kind, a
// map tone, a review involvement, where a context change applies. Each value
// has its own t() call with the whole phrase, so the extractor reads every
// phrase and a translator sees each one on its own. A value the app does not
// know yet is shown as the server sent it.
import { t } from "@neokapi/i18n-react/runtime";

type Phrases = Record<string, () => string>;

function phrase(phrases: Phrases, value: string): string {
  return phrases[value]?.() ?? value;
}

const KINDS: Phrases = {
  block: () => t("Block"),
  concept: () => t("Term"),
  point: () => t("Place"),
  collection: () => t("Collection"),
  document: () => t("File"),
  voice: () => t("Voice profile"),
  decision: () => t("Decision"),
  person: () => t("Person"),
  version: () => t("Previous version"),
  rule: () => t("Rule"),
  operation: () => t("Change"),
};

/** A node's kind in Explore, as a noun: "Term", "File". */
export function kindLabel(kind: string): string {
  return phrase(KINDS, kind);
}

const TONES: Phrases = {
  over_limit: () => t("Over a limit"),
  stale: () => t("Stale"),
  awaiting_review: () => t("Awaiting review"),
  settled: () => t("Settled"),
  empty: () => t("Empty"),
};

/** The state a place on the map is in. */
export function toneLabel(tone: string): string {
  return phrase(TONES, tone);
}

const INVOLVEMENTS: Phrases = {
  context: () => t("Context"),
  interfaces: () => t("Interfaces"),
  every: () => t("Every translation"),
};

/** How much of a language a person reads in review. */
export function involvementLabel(involvement: string): string {
  return phrase(INVOLVEMENTS, involvement);
}

const WHERE: Phrases = {
  project: () => t("This project"),
  workspace: () => t("Every project"),
};

/** Where a context change applies once it is kept. */
export function contextWhereLabel(level: string): string {
  return phrase(WHERE, level);
}

const CONTEXT_KINDS: Phrases = {
  voice_rule: () => t("Voice rule"),
  concept: () => t("Term"),
  term_translation: () => t("Proposed translation"),
  term_rule: () => t("Term rule"),
  note: () => t("Note"),
};

/** What a context change is. */
export function contextKindLabel(kind: string): string {
  return phrase(CONTEXT_KINDS, kind);
}

const CONTEXT_STATUSES: Phrases = {
  suggested: () => t("Suggested"),
  contested: () => t("Contested"),
};

/** The state of a context change: a suggestion, or one people disagree on. */
export function contextStatusLabel(status: string): string {
  return phrase(CONTEXT_STATUSES, status);
}
