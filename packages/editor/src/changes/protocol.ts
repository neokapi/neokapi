/**
 * The change protocol as an editor surface uses it: the four calls a host
 * answers (read, apply, describe, history), typed with
 * @neokapi/contract-types, and the helpers that build operations and read
 * results.
 *
 * Every edit is a change set sent with the revision the surface rendered. A
 * surface reads the block it shows, copies the read's `ref` into an
 * operation's `at` and its `rev` into `if_match`, and reads the result:
 * applied, or refused with a reason. A refusal for a revision that moved
 * (`stale`) carries the edition as it now stands, so the surface can show it
 * and ask before applying again.
 */

import type {
  BlockRead,
  ChangeFinding,
  ChangeGate,
  ChangeOp,
  ChangeRef,
  ChangeRun,
  ChangeResult,
  ChangeSet,
  CurrentEdition,
  DescribeRequest,
  EditionHistory,
  FormatDescription,
  HistoryRequest,
  OpResult,
  Passage,
  PersonReason,
  ReadPage,
  ReadRequest,
  RunPath,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { editTextToSegments } from "@neokapi/ui-primitives";

/**
 * The protocol half of the editor's port: what a surface calls to read and
 * change content. Each host answers it over its own transport; Storybook and
 * tests pass a fake. A call answers null where the host has nothing to reach
 * (a story, a test outside the app).
 */
export interface ChangePort {
  read(request: ReadRequest): Promise<ReadPage | null>;
  apply(set: ChangeSet): Promise<ChangeResult | null>;
  describe(request: DescribeRequest): Promise<FormatDescription | null>;
  history(request: HistoryRequest): Promise<EditionHistory | null>;
}

/** A path as the change service names a document: project-relative, forward slashes. */
export function docPath(path: string): string {
  return path.replace(/\\/g, "/");
}

/**
 * Read one block of a document. `doc` may be the file of one edition, whose
 * read names that edition (a translation's file reads its translation).
 * `editions` names editions in files of their own to show beside it, and
 * `file_keys` says that `block` is the key a surface showing `doc` has for it.
 */
export async function readBlock(
  client: ChangePort,
  doc: string,
  block: string,
  options?: Pick<ReadRequest, "editions" | "file_keys">,
): Promise<BlockRead | null> {
  const page = await client.read({ doc: docPath(doc), blocks: [block], ...options });
  return page?.blocks[0] ?? null;
}

/** The content of one edition as a surface edits it: its text in placeholder form, its codes, its plurals. */
export interface EditionContent {
  /** The edition, canonical, to copy into an operation's `at`. */
  ref: ChangeRef;
  /** The revision the surface rendered, to send as `if_match`. */
  rev: string;
  text: string;
  codes: BlockRead["codes"];
  structures: BlockRead["structures"];
}

/**
 * The content of an edition from a read: the edition the read was opened on,
 * or, named by `edition`, another edition the block holds, with its own
 * plurals and selects, and its own codes where the read lists them (a
 * translation otherwise keeps the codes of what it translates).
 */
export function editionContent(read: BlockRead, edition?: string): EditionContent | null {
  if (!edition || edition === read.ref.edition) {
    return {
      ref: read.ref,
      rev: read.rev,
      text: read.text,
      codes: read.codes,
      structures: read.structures,
    };
  }
  const other = read.editions?.[edition];
  if (!other) return null;
  return {
    ref: { ...read.ref, edition },
    rev: other.rev,
    text: other.text,
    codes: other.codes ?? read.codes,
    structures: other.structures,
  };
}

/**
 * One change a person made in an editor: the whole edition, or one branch of a
 * plural or select, as text in placeholder form; or the whole edition as runs.
 * A change to the edition's structure (a translation made plural, the first
 * translation of a plural message) travels as runs, because placeholder text
 * shows one branch only.
 */
export type EditionEdit =
  | {
      /** The plural form or select case, by path; absent for the whole edition. */
      path?: RunPath;
      /** The new content in placeholder form. */
      text: string;
      runs?: never;
    }
  | {
      path?: never;
      text?: never;
      /** The whole edition as runs: codes named by id and type, never data. */
      runs: ChangeRun[];
    };

/** Whether two lists of edits say the same thing. */
export function sameEdits(a: readonly EditionEdit[], b: readonly EditionEdit[]): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** The set_content operations that write edits to an edition read at `rev`. */
export function setContentOps(
  content: Pick<EditionContent, "ref" | "rev">,
  edits: EditionEdit[],
): ChangeOp[] {
  return edits.map((e) => ({
    op: "set_content" as const,
    at: content.ref,
    if_match: content.rev,
    ...(e.runs ? { runs: e.runs } : { text: e.text }),
    ...(e.path ? { path: e.path } : {}),
  }));
}

/** The revisions of a text as a screen shows it, which a decision on it names. */
export interface ShownText {
  /** The revision of the text decided on. */
  rev: string;
  /**
   * The revision of the original shown beside a translation. A screen that
   * shows no original leaves it out.
   */
  basis?: string;
}

/** The text a passage was read for, as the passage shows it. */
export function shownText({ ref, units }: Passage): ShownText | undefined {
  const unit = units.find((u) => u.ref.block === ref.block);
  if (!ref.edition) return unit && { rev: unit.source.rev };
  return unit?.edition && { rev: unit.edition.rev, basis: unit.source.rev };
}

/**
 * A decide operation on the edition read at `rev`. It binds to the original
 * read beside it too, so it is refused as stale once either has moved. An
 * edition read with no content in its home (a held-back draft the project
 * store holds) is named `absent`: the decision binds to the draft while the
 * home still holds nothing for it, and is refused as stale, with the text,
 * once it does.
 */
export function decideOp(
  ref: ChangeRef,
  { rev, basis }: ShownText,
  outcome: "establish" | "reject",
  /** What a person says is wrong with a text they reject. */
  reasons?: readonly PersonReason[],
): ChangeOp {
  return {
    op: "decide",
    at: ref,
    if_match: rev,
    ...(basis && { basis }),
    outcome,
    ...(reasons?.length && { reasons: [...reasons] }),
  };
}

/** How a change set is sent beyond its operations. */
export interface ChangeSetOptions {
  /** One line a person reads in history. */
  note?: string;
  /**
   * `report` lands the change with the check findings it introduces: a
   * person's deliberate override of a failing check. The default refuses it.
   */
  gate?: ChangeGate;
}

/**
 * A change set of ops. A decision that names the original its person read is
 * held to it (require_basis).
 */
export function changeSet(ops: ChangeOp[], { note, gate }: ChangeSetOptions = {}): ChangeSet {
  const bound = ops.some((op) => op.op === "decide" && op.basis);
  return {
    ops,
    ...(note && { note }),
    ...(gate && { gate }),
    ...(bound && { require_basis: true }),
  };
}

/** The operation results of a change set that did not land. */
export function refusals(res: ChangeResult): OpResult[] {
  return res.ops.filter((o) => o.status === "refused");
}

/** The first refusal for a revision that moved, with the edition as it now stands. */
export function staleRefusal(res: ChangeResult): { op: OpResult; current: CurrentEdition } | null {
  for (const o of res.ops) {
    if (o.status === "refused" && o.error?.code === "stale" && o.current) {
      return { op: o, current: o.current };
    }
  }
  return null;
}

/**
 * Whether a stale refusal is about the original a decision was made beside,
 * and not about the text decided on. Its `current` is the original as it now
 * stands.
 */
export function originalMoved(op: OpResult): boolean {
  return op.error?.code === "stale" && op.error.field === "basis";
}

/**
 * The failing findings of a change set a rule in force refused (gate_failed),
 * or null when nothing refused it so. The findings are the documents': what
 * the commit check found on the edit. A person may save such a change anyway,
 * sending it again with gate report; the change service refuses that to an
 * agent.
 */
export function gateFindings(res: ChangeResult): ChangeFinding[] | null {
  const gated = res.ops.some((o) => o.status === "refused" && o.error?.code === "gate_failed");
  if (!gated) return null;
  const out: ChangeFinding[] = [];
  const seen = new Set<string>();
  for (const d of res.docs) {
    for (const f of d.findings ?? []) {
      if (!f.fails) continue;
      const key = `${f.rule}\u0000${f.message}`;
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(f);
    }
  }
  return out;
}

/** Why a change set did not land, in a sentence a person reads. */
export function refusalMessage(res: ChangeResult): string {
  if (res.error) return res.error.message;
  const first = refusals(res)[0];
  if (first?.error) {
    switch (first.error.code) {
      case "gate_failed":
        return t("This wording fails a project rule: {message}", {
          message: first.error.message,
        });
      case "busy":
        return res.status === "refused"
          ? t("Not saved: a push is being applied to this project. Try again in a moment.")
          : first.error.message;
      default:
        if (first.error.subcode === "newer_edition") {
          return t(
            "A newer translation is ready, and the file does not have it yet. Write it to the file with `kapi merge`, then review it.",
          );
        }
        return first.error.message;
    }
  }
  if (res.status === "partial") return t("Only part of the change was written.");
  return t("The change was not applied.");
}

/** A change set that did not land. */
export class ChangeRefused extends Error {
  readonly result: ChangeResult;
  constructor(result: ChangeResult) {
    super(refusalMessage(result));
    this.name = "ChangeRefused";
    this.result = result;
  }
}

/**
 * Apply a change set and return its result. A result that applied (or changed
 * nothing because the content already said it) resolves; anything else throws
 * ChangeRefused, carrying the result for a caller that reads a stale refusal.
 * Outside the app the client answers nothing and the call resolves to null.
 */
export async function applyOrThrow(
  client: ChangePort,
  set: ChangeSet,
): Promise<ChangeResult | null> {
  const res = await client.apply(set);
  if (!res) return null;
  if (res.status !== "applied") throw new ChangeRefused(res);
  return res;
}

/**
 * The same operations sent again over the edition as it now stands: each
 * operation on the edition the stale refusal names takes the current revision,
 * and `rebase` may rewrite an operation further (a check's fix finds its words
 * again rather than trusting a run range in text that moved).
 */
export function rebaseOps(
  ops: ChangeOp[],
  stale: { op: OpResult; current: CurrentEdition },
  rebase?: (op: ChangeOp) => ChangeOp,
): ChangeOp[] {
  const at = stale.op.at;
  return ops.map((op, i) => {
    if (!("at" in op) || !at) return op;
    // A host may answer with the block under another of its names (a
    // server names it by its source id), so the refused operation is also
    // found by its place in the set, on the same document and edition.
    const same =
      sameEdition(op.at, at) ||
      (i === stale.op.i && sameEdition({ ...op.at, block: at.block }, at));
    if (!same) return op;
    const next = { ...op, if_match: stale.current.rev } as ChangeOp;
    return rebase ? rebase(next) : next;
  });
}

function sameEdition(
  a: { doc: string; block?: string; edition?: string },
  b: { doc: string; block?: string; edition?: string },
): boolean {
  return a.doc === b.doc && a.block === b.block && (a.edition ?? "") === (b.edition ?? "");
}

/** How many times words occur in text, matches not overlapping. */
function occurrences(text: string, words: string): number {
  let n = 0;
  for (let at = text.indexOf(words); at >= 0; at = text.indexOf(words, at + words.length)) n++;
  return n;
}

/**
 * Whether words occur in an edit text with no inline code among them, every
 * time they occur, as the change service finds them (codes have no width). A
 * check's fix replaces its words with plain text, which keeps a code only at
 * either end of them; words found again across a link or a bold span would
 * take it with them.
 */
export function wordsInPlainText(text: string, words: string): boolean {
  if (!words) return false;
  const segments = editTextToSegments(text);
  let flat = "";
  let inText = 0;
  for (const seg of segments) {
    if (seg.type !== "text") continue;
    flat += seg.value;
    inText += occurrences(seg.value, words);
  }
  return inText > 0 && inText === occurrences(flat, words);
}

/** The editions a source edit left on an older basis, as their keys. */
export function invalidatedEditions(res: ChangeResult): string[] {
  const out = new Set<string>();
  for (const o of res.ops) for (const inv of o.invalidates ?? []) out.add(inv.edition);
  return [...out].sort();
}
