// Two versions of one text, and what each has that the other has not: the words,
// the codes, and the text a changed pair of codes is around.

import { commonPairs } from "@neokapi/bowrain-client";
import type { ChangedParts } from "@neokapi/editor";
import {
  codeDisplays,
  codeKey,
  projectRuns,
  type ModelRunSpec,
  type Run,
} from "@neokapi/kapi-format";
import { shown } from "@neokapi/project-screens";
import {
  referenceCharacters,
  runsToSegments,
  semanticLabel,
  type SpanInfo,
} from "@neokapi/ui-primitives";

/** One version of the text, with what the other version does not have. */
export interface Version {
  runs: Run[];
  changed: ChangedParts;
  /**
   * What tells the changed codes from the other version's where the text does
   * not: the address a link leads to, the name of a variable.
   */
  details: string[];
}

const same = (r: Run): Run => r;

const SHOWN: ModelRunSpec<Run> = {
  text: (r) => ({ ...r, text: shown(r.text) }),
  ph: same,
  pcOpen: same,
  pcClose: same,
  sub: same,
  plural: ({ plural }) => ({ plural: { ...plural, forms: shownBranches(plural.forms) } }),
  select: ({ select }) => ({ select: { ...select, cases: shownBranches(select.cases) } }),
  fallback: (kind) => ({ text: `{${kind}}` }),
};

const shownBranches = <T extends Partial<Record<string, Run[]>>>(branches: T): T =>
  Object.fromEntries(Object.entries(branches).map(([b, runs]) => [b, shownRuns(runs ?? [])])) as T;

/** Runs with each character of their text that a reader would not see as its code. */
export const shownRuns = (runs: readonly Run[]): Run[] => projectRuns(runs, SHOWN);

/** A word, the space between two words, or a code. */
interface Token {
  /** Equal for two tokens a reader reads as the same. */
  key: string;
  /** Where it is in the plain text, in code points. A code takes no room. */
  start: number;
  end: number;
  /** The code, with its number among the codes of the text. */
  code?: { number: number; span: SpanInfo; detail?: string };
}

/** Reads what the text does not say about a code in it: the address a link leads to, a name. */
function detailsOf(runs: readonly Run[]): (code: Run) => string | undefined {
  const display = codeDisplays(runs);
  const details: ModelRunSpec<string | undefined> = {
    text: { dropped: "text is no code" },
    ph: ({ ph }) => ph.attrs?.src ?? display.ph(ph).name,
    pcOpen: ({ pcOpen }) => pcOpen.attrs?.href,
    pcClose: { dropped: "the opening half of the pair has the address" },
    sub: ({ sub }) => display.sub(sub).name,
    plural: { dropped: "a plural is written out as text" },
    select: { dropped: "a select is written out as text" },
    fallback: () => undefined,
  };
  return (code) => projectRuns([code], details)[0];
}

function tokensOf(runs: readonly Run[]): Token[] {
  const tokens: Token[] = [];
  const detail = detailsOf(runs);
  let at = 0;
  let codes = 0;
  for (const run of runs) {
    for (const segment of runsToSegments([run])) {
      if (segment.type === "tag") {
        const code = { number: codes++, span: segment.spanInfo, detail: detail(run) };
        // A character reference is the word it shows, so that `&mdash;` and a
        // dash typed as text are one and the same.
        const key = referenceCharacters(segment.spanInfo) ?? codeKey(run) ?? "";
        tokens.push({ key, start: at, end: at, code });
        continue;
      }
      for (const word of segment.value.split(/(\s+)/)) {
        if (!word) continue;
        const start = at;
        at += Array.from(word).length;
        tokens.push({ key: word, start, end: at });
      }
    }
  }
  return tokens;
}

/** The two codes of a pair, by either of them. */
function pairOf(tokens: readonly Token[], at: number): [Token, Token] | undefined {
  const { span } = tokens[at].code!;
  if (span.span_type === "placeholder") return undefined;
  const opens = span.span_type === "opening";
  const other = (t: Token) =>
    t.code?.span.id === span.id && t.code.span.span_type === (opens ? "closing" : "opening");
  const half = opens ? tokens.slice(at + 1).find(other) : tokens.slice(0, at).reverse().find(other);
  return half && (opens ? [tokens[at], half] : [half, tokens[at]]);
}

/** The tokens of one version, and the indices of those the other has too. */
interface Side {
  tokens: readonly Token[];
  shared: ReadonlySet<number>;
}

function changedParts({ tokens, shared }: Side): ChangedParts {
  const stretches: { start: number; end: number }[] = [];
  const codes = new Set<number>();
  const isChanged = (i: number) => i >= 0 && i < tokens.length && !shared.has(i);
  tokens.forEach((token, i) => {
    if (!token.code) {
      // The space between two changed words belongs to the change.
      const between =
        !token.key.trim() &&
        isChanged(i - 1) &&
        isChanged(i + 1) &&
        !tokens[i - 1].code &&
        !tokens[i + 1].code;
      if (isChanged(i) || between) stretches.push(token);
      return;
    }
    if (!isChanged(i)) return;
    codes.add(token.code.number);
    const [open, close] = pairOf(tokens, i) ?? [];
    if (open && close && open.start < close.start) {
      stretches.push({ start: open.start, end: close.start });
    }
  });
  const text: { start: number; end: number }[] = [];
  for (const { start, end } of stretches.sort((a, b) => a.start - b.start)) {
    const last = text[text.length - 1];
    if (last && start <= last.end) last.end = Math.max(last.end, end);
    else text.push({ start, end });
  }
  return { text, codes };
}

/** The changed codes of one side that have a detail, each with its label if it stands alone. */
const detailed = ({ tokens, shared }: Side) =>
  tokens.flatMap((t, i) => {
    if (!t.code || shared.has(i)) return [];
    const [open] = pairOf(tokens, i) ?? [];
    const { detail } = (open ?? t).code!;
    return detail ? [{ detail: shown(detail), label: open ? "" : semanticLabel(t.code.span) }] : [];
  });

/**
 * The details that tell the changed codes of one side from those of the other:
 * a pair draws none of its own, and a code that stands alone does not where one
 * of the other side has the same label.
 */
function detailsBeside(side: Side, other: Side): string[] {
  const there = detailed(other);
  const beside = detailed(side).filter(
    ({ detail, label }) =>
      (!label || there.some((o) => o.label === label)) && !there.some((o) => o.detail === detail),
  );
  return [...new Set(beside.map(({ detail }) => detail))];
}

/**
 * Two versions of one text, each with what the other does not have. The hidden
 * characters are written out before the two are compared, so one that differs
 * is marked.
 */
export function versions(a: readonly Run[], b: readonly Run[]): [Version, Version] {
  const [runsA, runsB] = [shownRuns(a), shownRuns(b)];
  const [tokensA, tokensB] = [tokensOf(runsA), tokensOf(runsB)];
  const pairs = commonPairs(
    tokensA.map((t) => t.key),
    tokensB.map((t) => t.key),
  );
  const sideA: Side = { tokens: tokensA, shared: new Set(pairs.map(([i]) => i)) };
  const sideB: Side = { tokens: tokensB, shared: new Set(pairs.map(([, j]) => j)) };
  return [
    { runs: runsA, changed: changedParts(sideA), details: detailsBeside(sideA, sideB) },
    { runs: runsB, changed: changedParts(sideB), details: detailsBeside(sideB, sideA) },
  ];
}
