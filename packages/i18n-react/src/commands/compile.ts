/**
 * neokapi-i18n compile — flatten translated blocks into runtime dicts.
 *
 * Accepts any of three input shapes:
 *
 *   1. A single `.kbf.json` file.
 *   2. A directory of `.kbf.json` files (the default output of
 *      `neokapi-i18n extract`).
 *   3. NDJSON block records on stdin (pass `-` as input) — for
 *      one-shot pipelines.
 *
 * Output: one `<locale>.json` dictionary per target locale, shape
 * `{ "<block.hash>": "<flattened target>" }`.
 *
 * A target that does not carry its source's placeholders is left out. The
 * runtime falls back to source for a key it cannot find, so omitting one costs
 * a sentence its translation; shipping one costs the sentence its count, its
 * name or its link, and says nothing about having done so. Pending target-language
 * work is the ordinary state of this loop — a missing entry reads as exactly
 * that, and the next convergence fills it once the translation is sound.
 */

import { readFileSync, writeFileSync, mkdirSync, readdirSync, statSync } from "node:fs";
import { dirname, join } from "node:path";

import type { Block, BlockV1, Run } from "@neokapi/kapi-format";
import {
  editionRuns,
  flattenRuns,
  isKbfPath,
  isLanguageKey,
  parseFile,
  pluralCategoriesOf,
  projectRuns,
  sourceRuns,
  targetKeys,
  upgradeBlock,
} from "@neokapi/kapi-format";

import { buildReviewManifest } from "../review/manifest.ts";
import { formatICU, hasICUSyntax } from "../runtime/icu.ts";

interface BlockRecord {
  block: Block;
}

/**
 * The placeholder tokens a flattened string carries.
 *
 * Read off the flattened form rather than the runs so the comparison is made
 * in the shape that actually ships: `flattenRuns` is the runtime's own
 * projection, and this asks whether what a reader will be handed still has the
 * holes their values go into.
 *
 * The same expression `scripts/check-derived-content.mjs` gates on, so the
 * writer and the gate cannot disagree about what a placeholder is — the shape
 * of bug this exists to stop is one side quietly meaning something else.
 */
const TOKEN = /\{\/?=?[A-Za-z_][A-Za-z0-9_.-]*\}|%[-+ #0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%]/g;

function tokenCounts(text: string): Map<string, number> {
  const counts = new Map<string, number>();
  for (const [tok] of text.matchAll(TOKEN)) {
    counts.set(tok, (counts.get(tok) ?? 0) + 1);
  }
  return counts;
}

/**
 * The head of every picker a message opens: the argument name and the keyword,
 * as `{judged.length, plural`. A plural or select carries its value inside the
 * picker rather than as a token, so this is the only part of it a target owes.
 *
 * The same expression `scripts/check-derived-content.mjs` compares picker
 * messages on, for the same reason the token above is shared with it.
 */
const PICKER_HEAD = /\{\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*,\s*(?:plural|select|selectordinal)\b/g;

/**
 * The plural categories a locale's language has, and other, or null when
 * CLDR, as the runtime's Intl carries it, does not describe the language.
 */
function languageForms(locale: string): Set<string> | null {
  let known: string[] = [];
  try {
    known = Intl.PluralRules.supportedLocalesOf([locale.replaceAll("_", "-")]);
  } catch {
    return null;
  }
  if (known.length === 0) return null;
  return new Set([...pluralCategoriesOf(known[0]), "other"]);
}

/**
 * The source as a target in `locale` is held to it. Each plural is cut to
 * the categories the target's language has, and other: Japanese has other
 * alone, so an element the source's `one` holds is not Japanese's to carry,
 * while Norwegian owes what the source's `one` says whether or not its
 * translation writes `one`. A locale CLDR does not describe owes every form.
 * The change service's code guard holds a translation to the same forms.
 */
function heldTo(source: Run[], locale: string): Run[] {
  const keep = languageForms(locale);
  return keep ? cutTo(source, keep) : source;
}

function cutTo(runs: readonly Run[], keep: Set<string>): Run[] {
  const same = (r: Run) => r;
  return projectRuns(runs, {
    text: same,
    ph: same,
    pcOpen: same,
    pcClose: same,
    sub: same,
    plural: (r) => ({
      plural: {
        ...r.plural,
        forms: Object.fromEntries(
          Object.entries(r.plural.forms)
            .filter(([f]) => keep.has(f))
            .map(([f, rs]) => [f, cutTo(rs ?? [], keep)]),
        ),
      },
    }),
    select: (r) => ({
      select: {
        ...r.select,
        cases: Object.fromEntries(
          Object.entries(r.select.cases).map(([c, rs]) => [c, cutTo(rs, keep)]),
        ),
      },
    }),
    fallback: (kind, why) => {
      throw new Error(`a "${kind}" run cannot be compared: ${why}`);
    },
  });
}

const ARGUMENT = /^\s*(\/?=?[A-Za-z_][A-Za-z0-9_.-]*)\s*(?:,\s*([A-Za-z]+)\s*)?(?:,|$)/;
const PRINTF = /%[-+ #0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%]/g;

/**
 * The tokens of a message that opens a picker, read as ICU reads it: each
 * argument and marker the message or a branch of one of its pickers mentions,
 * and the printf verbs of its text. A branch body is a sub-message, not a
 * token, so a one-word branch such as `other {Gjestevisning}` is read as the
 * word it holds, though it is spelled like an argument.
 */
function messageTokens(text: string): Set<string> {
  const out = new Set<string>(text.match(PRINTF) ?? []);
  readMessage(text, 0, out);
  return out;
}

/** Reads a message from start to its closing brace or the end, and returns where it stopped. */
function readMessage(text: string, start: number, out: Set<string>): number {
  let i = start;
  while (i < text.length && text[i] !== "}") {
    if (text[i] !== "{") {
      i++;
      continue;
    }
    const end = closingBrace(text, i);
    const inner = text.slice(i + 1, end);
    const arg = ARGUMENT.exec(inner);
    if (arg && /^(?:plural|select|selectordinal)$/.test(arg[2] ?? "")) {
      readBranches(text, i + 1 + arg[0].length, end, out);
    } else if (arg && arg[2] === undefined && !inner.includes(",")) {
      out.add(`{${arg[1]}}`);
    }
    i = end + 1;
  }
  return i;
}

/** Reads the `key {message}` pairs of a picker between start and end. */
function readBranches(text: string, start: number, end: number, out: Set<string>): void {
  let i = start;
  while (i < end) {
    const open = text.indexOf("{", i);
    if (open === -1 || open >= end) return;
    i = readMessage(text, open + 1, out) + 1;
  }
}

/** The index of the brace that closes the one at start, or the end of the text. */
function closingBrace(text: string, start: number): number {
  let depth = 0;
  for (let i = start; i < text.length; i++) {
    if (text[i] === "{") depth++;
    else if (text[i] === "}" && --depth === 0) return i;
  }
  return text.length;
}

function matchSet(re: RegExp, text: string): Set<string> {
  return new Set([...text.matchAll(re)].map((m) => m[0]));
}

/** The argument a picker head opens on: `{count, plural` names `count`. */
function argOf(head: string): string {
  return head.slice(1).split(",")[0].trim();
}

/**
 * The picker heads a target opened on an argument its flat source has as a
 * plain placeholder. A flat `{count} files` may ship as `{count, plural, one {#
 * fil} other {# filer}}`: the editor's Make plural writes that when the
 * target's language needs categories the source's did not. Only a flat source
 * makes one, so a source picker's head is still owed as it stands.
 *
 * The same rule `scripts/check-derived-content.mjs` applies.
 */
function madePickers(wantHeads: Set<string>, gotHeads: Set<string>, want: Set<string>): string[] {
  if (wantHeads.size > 0) return [];
  return [...gotHeads].filter((head) => want.has(`{${argOf(head)}}`));
}

function sameSet(want: Set<string>, got: Set<string>): boolean {
  if (want.size !== got.size) return false;
  for (const value of want) {
    if (!got.has(value)) return false;
  }
  return true;
}

/**
 * Whether a target may ship: it carries its source's placeholders, each the
 * same number of times.
 *
 * Counted, not just present: a plural whose target reuses one token where the
 * source had two still loses a value. Extra tokens fail too: a token the
 * source never had renders as a literal brace to a reader, which is how a
 * translator's typo reaches production looking like markup.
 *
 * A message that opens a picker is compared differently, because counting is
 * the wrong question there. How many categories a language needs is a property
 * of that language, so Norwegian writes two branches where Polish writes four
 * and Japanese writes one, and a target with fewer is correct rather than
 * lossy. What such a target owes is the picker's head and every argument
 * inside it, both by presence: a flattened plural loses the head, and a renamed
 * argument resolves against nothing at render time. Branch bodies are not
 * tokens, and `messageTokens` reads them as ICU does, so the text a translator
 * writes inside a branch is theirs to change, a single word included.
 */
function carriesItsPlaceholders(sourceText: string, targetText: string): boolean {
  if (hasICUSyntax(sourceText) || hasICUSyntax(targetText)) {
    const wantHeads = matchSet(PICKER_HEAD, sourceText);
    const gotHeads = matchSet(PICKER_HEAD, targetText);
    if (wantHeads.size > 0 || gotHeads.size > 0) {
      const want = messageTokens(sourceText);
      const got = messageTokens(targetText);
      // The argument a picker is made on is carried as the picker's head.
      const picked = new Set<string>();
      for (const head of madePickers(wantHeads, gotHeads, want)) {
        gotHeads.delete(head);
        picked.add(`{${argOf(head)}}`);
      }
      const carried = [...want].every((tok) => got.has(tok) || picked.has(tok));
      const known = [...got].every((tok) => want.has(tok));
      return sameSet(wantHeads, gotHeads) && carried && known;
    }
  }

  const want = tokenCounts(sourceText);
  const got = tokenCounts(targetText);
  if (want.size !== got.size) return false;
  for (const [tok, n] of want) {
    if (got.get(tok) !== n) return false;
  }
  return true;
}

export async function runCompile(args: string[]) {
  const inputs: string[] = [];
  const locales: string[] = [];
  let outDir = "public/translations";
  let review = false;

  for (let i = 0; i < args.length; i++) {
    const flag = args[i];
    const value = args[i + 1];
    if (flag === "--help" || flag === "-h") {
      console.log(usage);
      return;
    }
    if (flag === "--out" && value) outDir = args[++i];
    else if (flag === "--locale" && value) locales.push(args[++i]);
    else if (flag === "--review") review = true;
    else if (!flag.startsWith("--")) inputs.push(flag);
  }

  if (inputs.length === 0) {
    console.error("error: missing input (.kbf.json file, .kbf.json directory, or - for stdin)\n");
    console.log(usage);
    process.exit(1);
  }

  // Accumulate blocks across every input so one invocation can span the source
  // catalog (i18n/src/) and each per-locale target tree (i18n/{lang}/) — a single
  // recursive i18n/ dir covers them all (needed for a complete review manifest).
  const blocks: BlockRecord[] = [];
  const declaredSet = new Set<string>();
  for (const input of inputs) {
    const res = await loadBlocks(input);
    blocks.push(...res.blocks);
    for (const l of res.declaredTargets) declaredSet.add(l);
  }
  const declaredTargets = Array.from(declaredSet);

  // Infer the set of target locales when --locale wasn't passed: every
  // language a block holds an edition in. A tone or channel edition is not a
  // language a runtime looks a catalog up by, so only --locale names one.
  const targetLocales = new Set<string>(locales);
  if (targetLocales.size === 0) {
    for (const l of declaredTargets) targetLocales.add(l);
    for (const { block } of blocks) {
      for (const key of targetKeys(block)) if (isLanguageKey(key)) targetLocales.add(key);
    }
  }

  if (targetLocales.size === 0) {
    console.error("error: input has no target locales; pass --locale explicitly");
    process.exit(1);
  }

  mkdirSync(outDir, { recursive: true });

  let totalCompiled = 0;
  for (const locale of targetLocales) {
    const dict: Record<string, string> = {};
    const holes: string[] = [];
    for (const { block } of blocks) {
      const runs = editionRuns(block, locale);
      if (!runs || runs.length === 0) continue;
      const text = flattenRuns(runs);
      if (!carriesItsPlaceholders(flattenRuns(heldTo(sourceRuns(block), locale)), text)) {
        holes.push(block.hash);
        continue;
      }
      dict[block.hash] = text;
    }
    const outPath = join(outDir, `${locale}.json`);
    mkdirSync(dirname(outPath), { recursive: true });
    writeFileSync(outPath, `${JSON.stringify(dict, null, 2)}\n`);
    console.log(
      formatICU("Compiled {count, plural, one {# entry} other {# entries}} → {out}", {
        count: Object.keys(dict).length,
        out: outPath,
      }),
    );
    if (holes.length > 0) {
      // Named, not merely counted: this is a translation that exists and was
      // not shipped, which is a different thing from one nobody has written
      // yet, and the difference is only actionable if the keys are sayable.
      console.warn(
        formatICU(
          "  {count, plural, one {# target left out of {locale}: it does not carry its source's placeholders} other {# targets left out of {locale}: they do not carry their source's placeholders}}",
          { count: holes.length, locale },
        ),
      );
      console.warn(`  ${holes.slice(0, 10).join(" ")}${holes.length > 10 ? " …" : ""}`);
    }
    totalCompiled += Object.keys(dict).length;
  }

  if (totalCompiled === 0) {
    console.warn("warning: no translated blocks found for any target locale");
  }

  // Read-only in-context review manifest (source + all targets + annotations),
  // consumed by @neokapi/i18n-react/review/hosted on the deployed site.
  if (review) {
    const manifest = buildReviewManifest(inputs);
    const reviewPath = join(outDir, "review.json");
    mkdirSync(dirname(reviewPath), { recursive: true });
    writeFileSync(reviewPath, `${JSON.stringify(manifest, null, 2)}\n`);
    console.log(
      formatICU("Review manifest: {count, plural, one {# block} other {# blocks}} → {out}", {
        count: Object.keys(manifest).length,
        out: reviewPath,
      }),
    );
  }
}

async function loadBlocks(input: string): Promise<{
  blocks: BlockRecord[];
  declaredTargets: string[];
}> {
  if (input === "-") return loadBlocksFromStdin();
  const stat = statSync(input);
  if (stat.isDirectory()) return loadBlocksFromKBFDir(input);
  return loadBlocksFromKBF(input);
}

function loadBlocksFromKBF(path: string): {
  blocks: BlockRecord[];
  declaredTargets: string[];
} {
  // parseFile reads a catalog in either schema, so one an earlier kapi wrote
  // in schema 1.0 compiles the same as one written today.
  const file = parseFile(readFileSync(path, "utf-8"));
  const blocks: BlockRecord[] = [];
  for (const doc of file.documents ?? []) {
    for (const block of doc.blocks ?? []) blocks.push({ block });
  }
  // KBF's Project doesn't declare target locales explicitly — infer
  // from the editions each block holds below.
  return { blocks, declaredTargets: [] };
}

function loadBlocksFromKBFDir(dir: string): {
  blocks: BlockRecord[];
  declaredTargets: string[];
} {
  const blocks: BlockRecord[] = [];
  const declared = new Set<string>();
  walkKBFs(dir, (path) => {
    const res = loadBlocksFromKBF(path);
    blocks.push(...res.blocks);
    for (const l of res.declaredTargets) declared.add(l);
  });
  return { blocks, declaredTargets: Array.from(declared) };
}

// Depth-first in byte order at every level, so the order blocks enter a
// dictionary (and so the key order of the file written) is a function of the
// catalog paths alone and never of the order a filesystem lists them in.
function walkKBFs(dir: string, visit: (path: string) => void) {
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) =>
    Buffer.compare(Buffer.from(a.name), Buffer.from(b.name)),
  );
  for (const entry of entries) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) walkKBFs(path, visit);
    else if (entry.isFile() && isKbfPath(path)) visit(path);
  }
}

async function loadBlocksFromStdin(): Promise<{
  blocks: BlockRecord[];
  declaredTargets: string[];
}> {
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) {
    if (Buffer.isBuffer(chunk)) chunks.push(chunk);
    else if (typeof chunk === "string") chunks.push(Buffer.from(chunk, "utf8"));
    else chunks.push(Buffer.from(chunk as unknown as ArrayBuffer));
  }
  const text = Buffer.concat(chunks).toString("utf8");
  const blocks: BlockRecord[] = [];
  for (const line of text.split("\n")) {
    const trimmed = line.trim();
    if (!trimmed.startsWith("{")) continue;
    const rec = JSON.parse(trimmed) as { type: string; block?: Block | BlockV1 };
    if (rec.type === "block" && rec.block) blocks.push({ block: upgradeBlock(rec.block) });
  }
  return { blocks, declaredTargets: [] };
}

const usage = `
neokapi-i18n compile: flatten translated blocks into runtime dictionaries.

Usage:
  neokapi-i18n compile <input>... [--locale <lang>]... [--out <dir>] [--review]

<input> can be (one or more):
  <dir/>               a directory of .kbf.json files (recursive)
  <file.kbf.json>      a single .kbf.json file
  -                    NDJSON block records on stdin

Options:
  --locale <lang>   Emit a dictionary for this locale (repeat for multiple).
                    If omitted, every language a block holds an edition in
                    is emitted.
  --out <dir>       Output directory (default: public/translations)
  --review          Also emit review.json, a read-only in-context review
                    manifest (source + all targets + annotations, merged by
                    hash) for @neokapi/i18n-react/review/hosted. Point it at the
                    i18n/ tree, which is walked recursively so it picks up the
                    source catalog (i18n/src/) and every per-locale target
                    (i18n/{lang}/) in one pass, e.g.
                    neokapi-i18n compile i18n --out public/translations --review
`;
