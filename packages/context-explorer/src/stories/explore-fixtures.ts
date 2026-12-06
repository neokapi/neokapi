// A small project for Explore's stories and tests: four places, a file, two
// blocks and two terms, shaped as the navigation routes answer them.

import type { ContextDataSource } from "../source";
import type {
  MapSummary,
  NavItem,
  NeighboursAnswer,
  RelationSubject,
  RelationsAnswer,
  SimilarAnswer,
  SimilarMode,
} from "../types";

const block = (id: string, text: string, kind?: string, document = "web/en/faq.md"): NavItem => ({
  ref: { kind: "block", id, label: `u-${id}` },
  text,
  document,
  collection: "Website",
  point: "kapimart/web",
  kind,
});

export const EXPLORE_MAP: MapSummary = {
  by: "point",
  blocks: 835,
  tiles: [
    {
      ref: { kind: "point", id: "kapimart/store", label: "kapimart/store" },
      point: "kapimart/store",
      collections: 1,
      blocks: 346,
      translatable: 346,
      health: { stale: 4, awaiting_review: 12 },
    },
    {
      ref: { kind: "point", id: "kapimart/web", label: "kapimart/web" },
      point: "kapimart/web",
      collections: 1,
      blocks: 273,
      translatable: 245,
      health: { stale: 0, awaiting_review: 0 },
    },
    {
      ref: { kind: "point", id: "kapimart/legal", label: "kapimart/legal" },
      point: "kapimart/legal",
      collections: 1,
      blocks: 177,
      translatable: 80,
      health: { stale: 0, awaiting_review: 3, over_limit: 2 },
    },
    {
      ref: { kind: "point", id: "kapimart/marketing", label: "kapimart/marketing" },
      point: "kapimart/marketing",
      collections: 2,
      blocks: 39,
      translatable: 37,
      health: { stale: 0, awaiting_review: 0 },
    },
    {
      ref: { kind: "point", id: "", label: "project default" },
      collections: 1,
      blocks: 0,
      translatable: 0,
      health: {},
    },
  ],
  unavailable: [],
  notes: [],
};

const ZOOM_DOCS: MapSummary = {
  by: "document",
  point: "kapimart/web",
  zoom: true,
  blocks: 273,
  tiles: [
    ["web/en/api-reference.md", 67],
    ["web/en/installation.md", 43],
    ["web/en/configuration.md", 42],
    ["web/en/faq.md", 30],
  ].map(([id, blocks]) => ({
    ref: { kind: "document" as const, id: id as string },
    point: "kapimart/web",
    blocks: blocks as number,
    translatable: blocks as number,
    health: {},
  })),
  unavailable: [],
  notes: [],
};

const ZOOM_KINDS: MapSummary = {
  ...ZOOM_DOCS,
  by: "kind",
  tiles: [
    ["heading", 78],
    ["table-cell", 67],
    ["", 53],
  ].map(([id, blocks]) => ({
    ref: { kind: "kind" as const, id: id as string },
    point: "kapimart/web",
    blocks: blocks as number,
    translatable: blocks as number,
    health: {},
  })),
};

const FAQ = block("faq", "Frequently Asked Questions", "heading");
const WHAT = block("what", "What is KapiMart?", "heading");
const TRIAL = block("trial", "Is there a free trial?", "heading");
const SANDBOX = block(
  "sandbox",
  "Sandbox accounts are limited to 100 requests a minute; production keys are not.",
  undefined,
  "web/en/troubleshooting.md",
);

const ANSWERS: Record<string, NeighboursAnswer> = {
  "block:faq": {
    subject: FAQ,
    shelves: [
      {
        relation: "uses_term",
        kind: "concept",
        total: 1,
        items: [
          { ref: { kind: "concept", id: "km-001", label: "cart" }, status: "admitted", weight: 2 },
        ],
      },
      {
        relation: "in_collection",
        kind: "collection",
        total: 1,
        items: [{ ref: { kind: "collection", id: "Website" }, point: "kapimart/web" }],
      },
      {
        relation: "sits_at",
        kind: "point",
        total: 1,
        items: [{ ref: { kind: "point", id: "kapimart/web", label: "kapimart/web" } }],
      },
      { relation: "same_document", kind: "block", total: 29, items: [WHAT, TRIAL] },
      { relation: "blessed_by", kind: "decision", total: 0, items: [] },
    ],
    notes: [],
  },
  "concept:km-100": {
    subject: { ref: { kind: "concept", id: "km-100", label: "production" }, weight: 23 },
    shelves: [
      { relation: "used_in", kind: "block", total: 23, items: [SANDBOX] },
      {
        relation: "sits_at",
        kind: "point",
        total: 2,
        items: [
          { ref: { kind: "point", id: "kapimart/store", label: "kapimart/store" }, weight: 15 },
          { ref: { kind: "point", id: "kapimart/web", label: "kapimart/web" }, weight: 8 },
        ],
      },
      {
        relation: "used_with",
        kind: "concept",
        total: 1,
        items: [{ ref: { kind: "concept", id: "km-090", label: "Sandbox" }, weight: 4 }],
      },
    ],
    notes: [],
  },
  "point:kapimart/web": {
    subject: {
      ref: { kind: "point", id: "kapimart/web", label: "kapimart/web" },
      point: "kapimart/web",
      weight: 273,
    },
    shelves: [
      {
        relation: "holds",
        kind: "collection",
        total: 1,
        items: [{ ref: { kind: "collection", id: "Website" }, point: "kapimart/web", weight: 273 }],
      },
      { relation: "binds", kind: "voice", total: 0, items: [] },
    ],
    notes: [],
  },
};

const SIMILAR: Record<SimilarMode, NavItem[]> = {
  point: [WHAT, TRIAL],
  wording: [block("q", "Questions", "heading", "campaigns/oslo/en/summer-pass.md")],
  terms: [],
};

const RELATES: RelationsAnswer = {
  subject: { kind: "concept", id: "km-100" },
  reach: "workspace",
  occurrences: [
    {
      concept_id: "km-100",
      term: "prod",
      matched: "prod",
      snippet: "Point the client at prod once the sandbox tests pass.",
      locale: "en",
      document: "web/en/installation.md",
      discouraged: true,
      status: "forbidden",
    },
    {
      concept_id: "km-100",
      term: "production",
      matched: "production",
      snippet: "Production keys start with km_live_.",
      locale: "en",
      document: "web/en/api-reference.md",
    },
  ],
  projects: [],
  blessings: [],
  notes: [],
};

/** A source that answers the navigation questions from the fixtures above. */
export function makeExploreSource(): ContextDataSource {
  return {
    governs: () => ({
      point: { default: true },
      scope: "project",
      terms: [],
      profiles: [],
      notes: [],
    }),
    relates: () => RELATES,
    neighbours: (node: RelationSubject) => {
      const answer = ANSWERS[`${node.kind}:${node.id}`];
      if (!answer) throw new Error(`no such node: ${node.kind} ${node.id}`);
      return answer;
    },
    similar: (blockId: string, mode: SimilarMode): SimilarAnswer => ({
      subject: ANSWERS[`block:${blockId}`]?.subject ?? FAQ,
      mode,
      approximate: mode === "wording",
      shelf: {
        relation: `similar_${mode}`,
        kind: "block",
        total: SIMILAR[mode].length,
        items: SIMILAR[mode],
      },
      notes: [],
    }),
    map: (zoom) => (zoom ? (zoom.by === "kind" ? ZOOM_KINDS : ZOOM_DOCS) : EXPLORE_MAP),
  };
}
