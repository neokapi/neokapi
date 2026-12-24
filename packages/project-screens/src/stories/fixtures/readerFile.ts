// Reader fixtures: one file of the Fernwell sample as ReaderFile answers it,
// in the states the page draws. Shared by the stories and the tests.

import type { ReaderFile, ReaderFinding, ReaderRule } from "../../types";

/** The context answer for docs/billing.md, in the order `kapi context` prints it. */
export const BILLING_RULES: ReaderRule[] = [
  {
    kind: "tone",
    rule: "Plain and direct, for people who run a studio.",
    status: "established",
    voice: {
      name: "Fernwell",
      about: "Plain and direct, for people who run a studio. They are not accountants.",
      manner: "Neutral register, short sentences, second person (you).",
      guidelines: "Name the thing on the screen and what it does.",
      avoid: ["Hype words (such as powerful, seamless)", "Implementation vocabulary"],
      examples: [{ before: "Utilize the export", after: "Use the export" }],
    },
  },
  { kind: "word", rule: "Sign in, not Login", status: "established", from: "terms" },
  { kind: "name", rule: "Fernwell, not Fern Well", status: "established", from: "terms" },
  { kind: "word", rule: "Avoid utilize", status: "established", from: "pack technical-docs" },
  {
    kind: "note",
    rule: "Address the reader as you.",
    status: "established",
    by: "ada",
    at: "2026-10-20T09:00:00Z",
  },
  {
    kind: "word",
    rule: "plan, not tier",
    status: "suggested",
    by: "claude-code",
    at: "2026-10-28T14:10:00Z",
  },
];

/** The fix of a finding on some words of a text with one run. */
const inPlaceOf = (start: number, end: number, text: string): ReaderFinding["fix"] => ({
  op: "replace_text",
  at: { doc: "docs/billing.md", block: "p2" },
  if_match: "r:3f1c2a9e5b7d0846",
  edits: [{ range: { start: { run: 0, offset: start }, end: { run: 0, offset: end } }, text }],
});

/** Findings with fixes: two term rules with a replacement, and a voice rule. */
export const READER_WITH_FIXES: ReaderFile = {
  path: "docs/billing.md",
  abs: "/work/fernwell/docs/billing.md",
  format: "markdown",
  verdict: "failed",
  findings: 3,
  fixable: 2,
  rules: BILLING_RULES,
  rules_total: BILLING_RULES.length,
  attention: [],
  refused: [],
  document: [],
  blocks: [
    { id: "p1", runs: [{ text: "Billing" }], findings: [] },
    {
      id: "p2",
      runs: [{ text: "Login to see your invoices, then utilize the export to download them." }],
      findings: [
        {
          id: "a1f0-1",
          block_id: "p2",
          position: { kind: "range", start: { run: 0, offset: 0 }, end: { run: 0, offset: 5 } },
          span: { start: 0, end: 5 },
          kind: "word",
          label: "Sign in, not Login",
          fails: true,
          fixable: true,
          fix: inPlaceOf(0, 5, "Sign in"),
        },
        {
          id: "b2c3-1",
          block_id: "p2",
          position: { kind: "range", start: { run: 0, offset: 33 }, end: { run: 0, offset: 40 } },
          span: { start: 33, end: 40 },
          kind: "word",
          label: "use, not utilize",
          fails: true,
          fixable: true,
          fix: inPlaceOf(33, 40, "use"),
        },
      ],
    },
    {
      id: "p3",
      runs: [
        { text: "Your credits reset on " },
        { ph: { id: "1", type: "var", data: "{date}", equiv: "date" } },
        { text: ". We would be absolutely delighted to help you plan ahead." },
      ],
      findings: [
        {
          id: "c4d5-1",
          block_id: "p3",
          position: { kind: "range", start: { run: 2, offset: 14 }, end: { run: 2, offset: 34 } },
          span: { start: 36, end: 56 },
          kind: "tone",
          label: "Prohibited pattern: no intensifiers",
          fails: false,
          fixable: false,
        },
      ],
    },
  ],
};

/** Findings without fixes: a voice rule and a placeholder missing from a translation. */
export const READER_WITHOUT_FIXES: ReaderFile = {
  ...READER_WITH_FIXES,
  findings: 2,
  fixable: 0,
  blocks: [
    READER_WITH_FIXES.blocks[0],
    {
      id: "p2",
      runs: [{ text: "Sign in to see your invoices." }],
      findings: [],
    },
    {
      ...READER_WITH_FIXES.blocks[2],
      findings: [
        ...READER_WITH_FIXES.blocks[2].findings,
        {
          id: "e6f7-1",
          block_id: "p3",
          position: { kind: "run", runId: "1" },
          kind: "placeholder",
          label: "Placeholder {date} is missing",
          fails: true,
          fixable: false,
          locale: "fr",
        },
      ],
    },
  ],
};

/** No findings: the blocks and the margin. */
export const READER_CLEAN: ReaderFile = {
  ...READER_WITH_FIXES,
  verdict: "passed",
  findings: 0,
  fixable: 0,
  blocks: [
    READER_WITH_FIXES.blocks[0],
    { id: "p2", runs: [{ text: "Sign in to see your invoices." }], findings: [] },
    {
      id: "p3",
      runs: [
        { text: "Your credits reset on " },
        { ph: { id: "1", type: "var", data: "{date}", equiv: "date" } },
        { text: "." },
      ],
      findings: [],
    },
  ],
};

/** More findings than a panel lists at first, one of them about the file. */
export const READER_WITH_MANY: ReaderFile = {
  ...READER_WITH_FIXES,
  document: [
    { id: "d1", kind: "hygiene", label: "The file has no title.", fails: false, fixable: false },
  ],
  blocks: Array.from({ length: 9 }, (_, i) => ({
    ...READER_WITH_FIXES.blocks[1],
    id: `u-${i}`,
    key: `k-${i}`,
    findings: [
      ...(i === 0 ? [READER_WITH_FIXES.blocks[1].findings[0]] : []),
      { ...READER_WITH_FIXES.blocks[1].findings[1], id: `m${i}`, block_id: `u-${i}` },
      ...(i < 5
        ? [
            {
              ...READER_WITH_FIXES.blocks[2].findings[0],
              id: `s${i}`,
              block_id: `u-${i}`,
              label: `Sentence of ${20 + i} words, up to 18.`,
            },
          ]
        : []),
    ],
  })),
  findings: 16,
  fixable: 10,
};

/** Nothing was checked: no voice is set for the file. */
export const READER_NOT_CHECKED: ReaderFile = {
  ...READER_CLEAN,
  verdict: "did_not_run",
  rules: [],
  rules_total: 0,
};

/** A fix the change service refused, with its reason, under the finding it was for. */
export const READER_REFUSED: ReaderFile = {
  ...READER_WITH_FIXES,
  refused: [
    {
      finding_id: "b2c3-1",
      reason:
        'the edit introduces 1 failing finding in docs/billing.md#p2, listed with the document\'s findings: Prohibited pattern: Write "use"',
    },
  ],
};
