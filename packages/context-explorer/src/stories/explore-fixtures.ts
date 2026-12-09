// A small project for Explore's stories and tests: four places, a file, two
// blocks and two terms, shaped as the navigation routes answer them.

import type { ContextDataSource } from "../source";
import type {
  DecisionContextAnswer,
  ExplainAnswer,
  ImpactAnswer,
  ImpactChange,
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

const DECISION_ID = "web/en/faq.md|u-faq|fr";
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
  [`decision:${DECISION_ID}`]: {
    subject: {
      ref: { kind: "decision", id: DECISION_ID, label: "u-faq" },
      document: "web/en/faq.md",
      locale: "fr",
      status: "approved",
    },
    shelves: [{ relation: "blesses", kind: "block", total: 1, items: [FAQ] }],
    notes: [],
  },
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

/** The server's answer: the point, and every recipe-bound aspect unavailable. */
export const EXPLAIN_SERVER: ExplainAnswer = {
  subject: FAQ,
  document: "web/en/faq.md",
  resolves_through: "file",
  point: "kapimart/web",
  aspects: [
    { aspect: "voice", status: "unavailable", note: "The server holds no recipe." },
    { aspect: "terms", status: "unavailable", note: "The server holds no recipe." },
    { aspect: "constraints", status: "unavailable", note: "The server holds no recipe." },
    { aspect: "span_rules", status: "unavailable", note: "The server holds no recipe." },
  ],
  notes: [
    "A block resolves through its file: points finer than the file are not built yet (#4053).",
  ],
};

/** A local answer, where the recipe is read and one binding wins. */
export const EXPLAIN_LOCAL: ExplainAnswer = {
  ...EXPLAIN_SERVER,
  aspects: [
    {
      aspect: "voice",
      status: "resolved",
      binding: "kapimart-web",
      layers: [
        {
          field: "profiles.kapimart.channels.web.voice",
          point: "kapimart/web",
          binding: "kapimart-web",
          state: "governs",
        },
        {
          field: "profiles.kapimart.voice",
          point: "kapimart",
          binding: "kapimart",
          state: "not_reached",
        },
        { field: "defaults", point: "", binding: "house", state: "not_reached" },
      ],
    },
    {
      aspect: "constraints",
      status: "resolved",
      constraint: { max_chars: 60, kind: "heading" },
      layers: [
        {
          field: "profiles.kapimart.channels.web.constraints",
          point: "kapimart/web",
          state: "layered",
        },
      ],
    },
  ],
  notes: [],
};

export const DECISION_SERVER: DecisionContextAnswer = {
  subject: {
    ref: { kind: "decision", id: DECISION_ID, label: "u-faq" },
    document: "web/en/faq.md",
    locale: "fr",
    status: "approved",
  },
  decision: {
    document: "web/en/faq.md",
    unit: "u-faq",
    variant: "fr",
    status: "established",
    review_state: "approved",
    at: "2026-11-25T11:53:00Z",
    governing_fingerprint: "2e7efbff986cda32",
  },
  check: "unavailable",
  changes: [],
  changes_total: 0,
  since: [],
  since_total: 0,
  notes: [
    "The server keeps no operation log, so it cannot reconstruct the context at the decision's instant.",
  ],
};

export const DECISION_LOCAL: DecisionContextAnswer = {
  ...DECISION_SERVER,
  check: "differs",
  then: {
    at: "2026-11-25T11:53:00Z",
    point: "kapimart/web",
    voice: { id: "v1", name: "kapimart-web", revision: 3 },
    terms: 98,
  },
  now: {
    at: "2026-12-06T10:00:00Z",
    point: "kapimart/web",
    voice: { id: "v1", name: "kapimart-web", revision: 4 },
    terms: 100,
  },
  changes: [{ aspect: "voice", from: "kapimart-web r3", to: "kapimart-web r4" }],
  changes_total: 1,
  since: [
    {
      id: "op1",
      kind: "voice.update",
      subject: "kapimart-web",
      actor: "M. Berg",
      at: "2026-12-01T09:00:00Z",
    },
  ],
  since_total: 1,
  notes: [],
};

const IMPACT: ImpactAnswer = {
  change: { kind: "term_rule", term: "prod", replacement: "production" },
  evaluated: true,
  locales: ["fr"],
  scopes: [
    {
      collection: "Website",
      before: { point: "kapimart/web" },
      after: { point: "kapimart/web" },
      changed: true,
      blocks: 273,
      translatable: 245,
      source_tokens: 900,
      locales: [
        {
          locale: "fr",
          fingerprint: { before: "a", after: "b" },
          changed: true,
          current: 40,
          would_stale: 12,
          already_stale: 0,
          unstamped: 0,
          token_estimate: 1200,
        },
      ],
    },
    {
      collection: "Contracts",
      before: { point: "kapimart/legal" },
      after: { point: "kapimart/legal" },
      changed: false,
      blocks: 177,
      translatable: 80,
      source_tokens: 400,
      locales: [
        {
          locale: "fr",
          fingerprint: { before: "c", after: "c" },
          changed: false,
          current: 10,
          would_stale: 0,
          already_stale: 0,
          unstamped: 0,
          token_estimate: 0,
        },
      ],
    },
  ],
  totals: {
    collections: 1,
    blocks: 273,
    would_stale: 12,
    already_stale: 0,
    unstamped: 0,
    token_estimate: 1200,
  },
  unavailable: ["over_limit: limits are not measured here"],
  notes: [],
};

/** A source that answers the navigation questions from the fixtures above. */
export function makeExploreSource(opts: { venue?: "server" | "local" } = {}): ContextDataSource {
  const local = opts.venue === "local";
  return {
    explain: () => (local ? EXPLAIN_LOCAL : EXPLAIN_SERVER),
    decisionContext: () => (local ? DECISION_LOCAL : DECISION_SERVER),
    impact: (change: ImpactChange) => ({ ...IMPACT, change }),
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
