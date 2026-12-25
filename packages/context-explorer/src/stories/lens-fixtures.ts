// The lenses of the KapiMart project for the map's stories and tests: one
// answer per lens, shaped as `GET /context/lens?lens=` answers them, and a
// voice profile's page as `GET /context/neighbours?node=voice:` answers it.

import type { ContextDataSource } from "../source";
import type { LensQuery, LensSummary, NeighboursAnswer, RelationSubject } from "../types";
import { makeSliceSource } from "./slice-fixtures";

export const TERMS_LENS: LensSummary = {
  lens: "terms",
  size: "blocks",
  group_by: "status",
  groups: [
    { value: "approved", tiles: 3, size: 1880 },
    { value: "forbidden", tiles: 1, size: 120 },
    { value: "never_translate", tiles: 1, size: 640 },
  ],
  where: [],
  tiles: [
    {
      ref: { kind: "concept", id: "c-checkout", label: "checkout" },
      group: "approved",
      size: 1200,
      uses: 1430,
      shade: { breaks: 18, suggestions: 2 },
    },
    {
      ref: { kind: "concept", id: "c-basket", label: "basket" },
      group: "approved",
      size: 520,
      uses: 610,
      shade: { breaks: 0, suggestions: 1 },
    },
    {
      ref: { kind: "concept", id: "c-loyalty", label: "loyalty points" },
      group: "approved",
      size: 160,
      shade: { breaks: 0, suggestions: 0 },
    },
    {
      ref: { kind: "concept", id: "c-cart", label: "cart" },
      group: "forbidden",
      size: 120,
      shade: { breaks: 120, suggestions: 0 },
    },
    {
      ref: { kind: "concept", id: "c-kapimart", label: "KapiMart" },
      group: "never_translate",
      size: 640,
      shade: { breaks: 0, suggestions: 0 },
    },
  ],
  total: 5,
  files: 18,
  unavailable: [],
  notes: [],
};

export const VOICES_LENS: LensSummary = {
  lens: "voices",
  size: "blocks",
  where: [],
  tiles: [
    {
      ref: { kind: "voice", id: "kapimart", label: "KapiMart" },
      size: 2400,
      points: 3,
      shade: { findings: 41, failing_tone: 2, suggestions: 3 },
    },
    {
      ref: { kind: "voice", id: "legal", label: "Legal" },
      size: 600,
      points: 1,
      shade: { findings: 4, failing_tone: 0, suggestions: 0 },
    },
    {
      ref: { kind: "voice", id: "support" },
      size: 0,
      points: 0,
      shade: { findings: 0, failing_tone: 0, suggestions: 0 },
    },
  ],
  total: 3,
  files: 18,
  unavailable: [],
  measures: ["findings count what the last check of each file found."],
  notes: [],
};

/** The voices lens on a venue that records no check per file: findings are not answered. */
export const VOICES_LENS_UNANSWERED: LensSummary = {
  ...VOICES_LENS,
  tiles: VOICES_LENS.tiles.map((tile) => ({
    ...tile,
    shade: { suggestions: tile.shade.suggestions },
  })),
  unavailable: ["findings and failing_tone: this checkout does not record a check per file."],
  notes: [],
};

export const PEOPLE_LENS: LensSummary = {
  lens: "people",
  size: "decisions",
  group_by: "kind",
  groups: [
    { value: "person", tiles: 3, size: 40 },
    { value: "agent", tiles: 1, size: 12 },
    { value: "tool", tiles: 1, size: 2 },
  ],
  where: [],
  tiles: [
    {
      ref: { kind: "person", id: "ana", label: "Ana Lima" },
      group: "person",
      size: 26,
      shade: { waiting: 4, suggestions: 1 },
    },
    {
      ref: { kind: "person", id: "jon", label: "Jon Berg" },
      group: "person",
      size: 14,
      shade: { waiting: 0, suggestions: 0 },
    },
    {
      ref: { kind: "person", id: "" },
      group: "person",
      size: 0,
      shade: { waiting: 0, suggestions: 0 },
    },
    {
      ref: { kind: "person", id: "claude", label: "Claude" },
      group: "agent",
      size: 12,
      shade: { waiting: 0, suggestions: 6 },
    },
    {
      ref: { kind: "person", id: "kapi", label: "kapi" },
      group: "tool",
      size: 2,
      shade: { waiting: 0, suggestions: 0 },
    },
  ],
  total: 5,
  files: 18,
  unavailable: [],
  notes: [],
};

const DAY = 86_400_000;

function days(n: number, period: "day" | "week"): LensSummary["tiles"] {
  const step = period === "week" ? 7 * DAY : DAY;
  const end = Date.UTC(2026, 11, 7);
  const out: LensSummary["tiles"] = [];
  for (let i = n - 1; i >= 0; i--) {
    const from = new Date(end - i * step);
    const until = new Date(from.getTime() + step);
    const seed = (i * 7 + 3) % 11;
    const kinds = {
      decision: seed * 2,
      rule: seed % 3,
      suggestion: (seed + 1) % 4,
      check: seed > 5 ? 2 : 0,
      push: i % 4 === 0 ? 1 : 0,
    };
    const size = Object.values(kinds).reduce((s, v) => s + v, 0);
    out.push({
      ref: { kind: "period", id: from.toISOString().slice(0, 10) },
      size,
      shade: {},
      kinds,
      from: from.toISOString(),
      until: until.toISOString(),
    });
  }
  return out;
}

export function timeLens(period: "day" | "week" = "day"): LensSummary {
  return {
    lens: "time",
    size: "operations",
    period,
    where: [],
    tiles: days(period === "week" ? 12 : 14, period),
    total: period === "week" ? 12 : 14,
    files: 18,
    unavailable: [],
    notes: [],
  };
}

export const VOICE_PAGE: NeighboursAnswer = {
  subject: { ref: { kind: "voice", id: "kapimart", label: "KapiMart" }, weight: 2400 },
  shelves: [
    {
      relation: "governs",
      kind: "point",
      total: 2,
      items: [
        { ref: { kind: "point", id: "kapimart/web" }, weight: 1600 },
        { ref: { kind: "point", id: "kapimart/store" }, weight: 800 },
      ],
    },
    {
      relation: "rules",
      kind: "rule",
      total: 4,
      items: [
        {
          ref: { kind: "rule", id: "pattern.exclaim", label: "No exclamation marks" },
          text: "!",
          kind: "pattern",
          status: "fails",
        },
        {
          ref: { kind: "rule", id: "tone.formality", label: "Formality" },
          text: "neutral",
          kind: "measure",
          status: "reports",
        },
        {
          ref: { kind: "rule", id: "style.person_pov", label: "Point of view" },
          text: "second person",
          kind: "measure",
          status: "reports",
        },
        {
          ref: { kind: "rule", id: "pattern.hype", label: "No hype words" },
          text: "amazing, incredible",
          kind: "pattern",
          status: "fails",
        },
      ],
    },
    {
      relation: "findings",
      kind: "document",
      total: 2,
      note: "As the last check of each file found them.",
      items: [
        {
          ref: { kind: "document", id: "web/en/checkout.json" },
          document: "web/en/checkout.json",
          collection: "web",
          weight: 31,
          status: "fails",
        },
        {
          ref: { kind: "document", id: "store/en/listing.md" },
          document: "store/en/listing.md",
          collection: "store",
          weight: 10,
        },
      ],
    },
    {
      relation: "revisions",
      kind: "operation",
      total: 1,
      items: [
        {
          ref: { kind: "operation", id: "op-17", label: "op-17" },
          text: "changed tone.formality, patterns",
          kind: "voice",
          status: "applied",
          actor: "Ana Lima",
          at: "2026-12-04T10:12:00Z",
        },
      ],
    },
    {
      relation: "suggestions",
      kind: "operation",
      total: 1,
      items: [
        {
          ref: { kind: "operation", id: "op-21", label: "op-21" },
          text: "prefer “basket” over “cart”",
          kind: "term",
          status: "suggested",
          actor: "Claude",
          at: "2026-12-06T08:30:00Z",
          document: "web/en/checkout.json",
        },
      ],
    },
  ],
  notes: [],
};

/** The lens the source answers for a query, with the query's filters echoed back. */
export function lensFor(q: LensQuery): LensSummary {
  const base =
    q.lens === "terms"
      ? TERMS_LENS
      : q.lens === "voices"
        ? VOICES_LENS
        : q.lens === "people"
          ? PEOPLE_LENS
          : timeLens(q.period ?? "day");
  return { ...base, where: q.where ?? [], filtered: (q.where?.length ?? 0) > 0 };
}

/** The slice source with lenses and a voice page added; it records each lens asked. */
export function makeLensSource(
  opts: { voices?: LensSummary } = {},
): ContextDataSource & { lensAsked: LensQuery[] } {
  const base = makeSliceSource();
  const lensAsked: LensQuery[] = [];
  return {
    ...base,
    lensAsked,
    lens: (q) => {
      lensAsked.push(q);
      return q.lens === "voices" && opts.voices
        ? { ...opts.voices, where: q.where ?? [] }
        : lensFor(q);
    },
    neighbours: (node: RelationSubject, page) =>
      node.kind === "voice" ? VOICE_PAGE : base.neighbours!(node, page),
  };
}
