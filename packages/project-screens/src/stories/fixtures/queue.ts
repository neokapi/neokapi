// The review queue of a workspace with two projects: KapiMart, whose
// suggestions the Decide fixtures hold, and Fernwell.

import type { QueueCounts, QueueEntry } from "../../queue";
import { DECIDE_VIEW } from "./rulesDecide";

const KAPIMART = { project: "kapimart", project_name: "KapiMart", stream: "main" };
const FERNWELL = { project: "fernwell", project_name: "Fernwell", stream: "main" };

/** A change another member wrote. */
export const QUEUE_CHANGE: QueueEntry = {
  id: "ch-plans",
  kind: "change",
  line: "Rename the plans",
  state: "in_review",
  at: "2026-12-20T09:00:00Z",
};

/** The questions of KapiMart, as the queue lists them. */
export const QUEUE_SUGGESTIONS: QueueEntry[] = DECIDE_VIEW.decisions.map((d) => ({
  ...KAPIMART,
  id: d.id ?? d.options[0].id!,
  kind: "suggestion",
  line: d.sentence || d.question,
}));

/** A text that a push and the server disagree about. */
export const QUEUE_CONFLICT: QueueEntry = {
  ...KAPIMART,
  id: "cf-1",
  kind: "conflict",
  line: "You can return a parcel for 30 days.",
  block_id: "b9",
  place: { doc: "docs/returns.md", block: "b9" },
  at: "2026-12-21T08:00:00Z",
  conflict: {
    field: "source",
    server_runs: [{ text: "Return a parcel within 30 days." }],
    pushed_runs: [{ text: "You can return a parcel for 30 days." }],
    by: { id: "u2", name: "Maria Schmidt" },
    revision: "r:01+r:02",
  },
};

/** A proposed wording of the source. */
export const QUEUE_SOURCE: QueueEntry = {
  ...KAPIMART,
  id: "sp-1",
  kind: "source",
  line: "Your order ships the same day.",
  block_id: "b7",
  place: { doc: "docs/shipping.md", block: "b7" },
  at: "2026-12-21T09:00:00Z",
};

/** Translations of both projects that wait. */
export const QUEUE_TRANSLATIONS: QueueEntry[] = [
  ["nb", "Track every parcel from one page."],
  ["de", "Track every parcel from one page."],
  ["nb", "Returns are free within 30 days."],
].map(([locale, line], i) => ({
  ...(i === 2 ? FERNWELL : KAPIMART),
  id: `b${i}::${locale}`,
  kind: "translation",
  line,
  block_id: `b${i}`,
  locale,
  place: { doc: "docs/tracking.md", block: `b${i}`, edition: locale },
}));

export const QUEUE_ENTRIES: QueueEntry[] = [
  QUEUE_CHANGE,
  ...QUEUE_SUGGESTIONS,
  QUEUE_CONFLICT,
  QUEUE_SOURCE,
  ...QUEUE_TRANSLATIONS,
];

export const QUEUE_COUNTS: QueueCounts = {
  kinds: [
    { kind: "change", waiting: 1 },
    { kind: "suggestion", waiting: QUEUE_SUGGESTIONS.length },
    { kind: "conflict", waiting: 1 },
    { kind: "source", waiting: 1 },
    { kind: "translation", waiting: QUEUE_TRANSLATIONS.length },
  ],
  languages: [
    { locale: "nb", waiting: 2 },
    { locale: "de", waiting: 1 },
  ],
};
