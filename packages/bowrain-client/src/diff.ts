/**
 * A word-level diff between two run sequences, for showing a fix against the
 * draft it changes. Inline codes are tokens of their own and compare by id, so
 * a moved or dropped placeholder shows as a change.
 */

import {
  codeDisplays,
  projectRuns,
  type CodeDisplay,
  type ModelRunSpec,
  type Run,
} from "@neokapi/kapi-format";
import { commonPairs } from "./sequence.ts";

/**
 * One unit a diff compares: a word, the space between words, or a code. A
 * code carries its display (never its data), which is what a surface draws.
 */
export type DiffToken =
  | { kind: "text"; text: string }
  | { kind: "code"; id: string; display: CodeDisplay; role: "ph" | "open" | "close" | "sub" }
  | { kind: "branch"; display: CodeDisplay; key: string };

/** One span of a diff. */
export interface DiffSpan {
  op: "same" | "add" | "del";
  token: DiffToken;
}

function tokenSpec(runs: readonly Run[]): ModelRunSpec<DiffToken[]> {
  const code = codeDisplays(runs);
  return {
    text: (r) => splitWords(r.text).map((text) => ({ kind: "text", text })),
    ph: ({ ph }) => [{ kind: "code", id: ph.id, display: code.ph(ph), role: "ph" }],
    pcOpen: ({ pcOpen }) => [
      { kind: "code", id: pcOpen.id, display: code.pcOpen(pcOpen), role: "open" },
    ],
    pcClose: ({ pcClose }) => [
      { kind: "code", id: pcClose.id, display: code.pcClose(pcClose), role: "close" },
    ],
    sub: ({ sub }) => [{ kind: "code", id: sub.id, display: code.sub(sub), role: "sub" }],
    // A plural or select is one token: its forms compare as a whole.
    plural: ({ plural }) => [
      { kind: "branch", display: code.choice(plural.pivot), key: JSON.stringify(plural) },
    ],
    select: ({ select }) => [
      { kind: "branch", display: code.choice(select.pivot), key: JSON.stringify(select) },
    ],
    fallback: (kind) => [{ kind: "branch", display: code.unknown(), key: kind }],
  };
}

/** The tokens of a run sequence, in document order. */
export function runTokens(runs: readonly Run[]): DiffToken[] {
  return projectRuns(runs, tokenSpec(runs)).flat();
}

function splitWords(text: string): string[] {
  return text.split(/(\s+)/).filter((s) => s !== "");
}

function tokenKey(t: DiffToken): string {
  switch (t.kind) {
    case "text":
      return `t:${t.text}`;
    case "code":
      return `c:${t.role}:${t.id}`;
    case "branch":
      return `b:${t.key}`;
  }
}

const isSpace = (t: DiffToken) => t.kind === "text" && t.text.trim() === "";

/**
 * Diff two run sequences by longest common subsequence over their tokens. Changed
 * words with nothing but space between them are one change, which reads as what was
 * there followed by what is there now.
 */
export function diffRuns(before: readonly Run[], after: readonly Run[]): DiffSpan[] {
  const a = runTokens(before);
  const b = runTokens(after);
  const out: DiffSpan[] = [];
  let del: DiffToken[] = [];
  let add: DiffToken[] = [];
  // The space after a change, part of it when another change follows.
  let space: DiffToken[] = [];
  let i = 0;
  let j = 0;
  const changed = (toA: number, toB: number) => {
    if (i === toA && j === toB) return;
    del.push(...space, ...a.slice(i, toA));
    add.push(...space, ...b.slice(j, toB));
    space = [];
    i = toA;
    j = toB;
  };
  const close = () => {
    out.push(...del.map((token): DiffSpan => ({ op: "del", token })));
    out.push(...add.map((token): DiffSpan => ({ op: "add", token })));
    out.push(...space.map((token): DiffSpan => ({ op: "same", token })));
    del = [];
    add = [];
    space = [];
  };
  for (const [atA, atB] of commonPairs(a.map(tokenKey), b.map(tokenKey))) {
    changed(atA, atB);
    if (del.length + add.length > 0 && space.length === 0 && isSpace(b[atB])) {
      space = [b[atB]];
    } else {
      close();
      out.push({ op: "same", token: b[atB] });
    }
    i++;
    j++;
  }
  changed(a.length, b.length);
  close();
  return out;
}

/** Whether two run sequences hold the same content. */
export function sameRuns(a: readonly Run[], b: readonly Run[]): boolean {
  return diffRuns(a, b).every((s) => s.op === "same");
}
