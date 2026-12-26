/**
 * Change sets (kapi.change/v1) a review client sends: a decision on a
 * translation, and a correction approved in the same set. Every operation names
 * the revision the reviewer read in `if_match`, so the server refuses it when
 * the translation moved after the card was loaded.
 */

import {
  CHANGE_SCHEMA_ID,
  type ChangeError,
  type ChangeOp,
  type ChangeRef,
  type ChangeResult,
  type ChangeRun,
  type ChangeSet,
  type CurrentEdition,
  type DecideOp,
  type DecideOutcome,
  type OpResult,
  type SetContentOp,
} from "@neokapi/contract-types";
import {
  joinTagged,
  projectRuns,
  type ModelRunSpec,
  type Run,
  type TaggedPiece,
} from "@neokapi/kapi-format";

import type { DeckCard, DeckCopy, FixReason } from "./types.ts";

/** The translation a card shows: its block's edition in the card's locale. */
export function cardRef(card: Pick<DeckCard, "item" | "blockId" | "locale">): ChangeRef {
  return { doc: card.item, block: card.blockId, edition: card.locale };
}

/**
 * Runs as a change set carries them: each code by its id, type and attributes,
 * without its native data, which the format keeps. Every kind maps one to one.
 */
export function toChangeRuns(runs: readonly Run[]): ChangeRun[] {
  return projectRuns(runs, CHANGE_RUNS);
}

const CHANGE_RUNS: ModelRunSpec<ChangeRun> = {
  text: (r) => (r.noTranslate ? { text: r.text, noTranslate: true } : { text: r.text }),
  ph: ({ ph }) => ({
    ph: {
      id: ph.id,
      type: ph.type,
      subType: ph.subType,
      equiv: ph.equiv,
      disp: ph.disp,
      attrs: ph.attrs,
      constraints: ph.constraints,
    },
  }),
  pcOpen: ({ pcOpen }) => ({
    pcOpen: {
      id: pcOpen.id,
      type: pcOpen.type,
      subType: pcOpen.subType,
      equiv: pcOpen.equiv,
      disp: pcOpen.disp,
      attrs: pcOpen.attrs,
      constraints: pcOpen.constraints,
    },
  }),
  pcClose: ({ pcClose }) => ({
    pcClose: { id: pcClose.id, type: pcClose.type, subType: pcClose.subType, equiv: pcClose.equiv },
  }),
  sub: ({ sub }) => ({ sub: { id: sub.id, ref: sub.ref, equiv: sub.equiv } }),
  plural: ({ plural }) => ({
    plural: {
      pivot: plural.pivot,
      forms: Object.fromEntries(
        Object.entries(plural.forms).map(([form, runs]) => [form, toChangeRuns(runs ?? [])]),
      ),
    },
  }),
  select: ({ select }) => ({
    select: {
      pivot: select.pivot,
      cases: Object.fromEntries(
        Object.entries(select.cases).map(([key, runs]) => [key, toChangeRuns(runs)]),
      ),
    },
  }),
  fallback: (kind, why) => {
    // A run the client cannot name would leave the correction short, so the
    // change is not built at all.
    throw new Error(`a "${kind}" run cannot be sent in a change: ${why}`);
  },
};

/** What a decision addresses: the card's translation, or one of its copies. */
export type Decided = Pick<
  DeckCard,
  "item" | "blockId" | "locale" | "targetRevision" | "sourceRevision"
>;

/** The card's translation and each copy it stands for, in that order. */
export function decidedOf(card: DeckCard): Decided[] {
  const copies = (card.copies ?? []).map((c: DeckCopy): Decided => ({
    item: c.item,
    blockId: c.blockId,
    locale: card.locale,
    targetRevision: c.targetRevision,
    sourceRevision: c.sourceRevision,
  }));
  return [card, ...copies];
}

/** A decision on the translation a card shows. */
export function decideOp(
  card: Decided,
  outcome: DecideOutcome,
  reasons?: readonly string[],
): DecideOp {
  const op: DecideOp = {
    op: "decide",
    at: cardRef(card),
    if_match: card.targetRevision,
    outcome,
  };
  if (card.sourceRevision) op.basis = card.sourceRevision;
  if (reasons && reasons.length > 0) op.reasons = [...reasons];
  return op;
}

/** Replace the translation a card shows with corrected runs. */
export function setContentOp(card: Decided, runs: readonly Run[]): SetContentOp {
  const op: SetContentOp = {
    op: "set_content",
    at: cardRef(card),
    if_match: card.targetRevision,
    runs: toChangeRuns(runs),
  };
  if (card.sourceRevision) op.basis = card.sourceRevision;
  return op;
}

/**
 * A change set of ops. When the cards carry the source revision, the set asks
 * the server to check each operation's `basis`, so a decision on a source that
 * moved after the card was read is refused as stale.
 */
function changeSet(ops: ChangeOp[], card: DeckCard, note?: string): ChangeSet {
  const set: ChangeSet = { schema: CHANGE_SCHEMA_ID, ops };
  if (card.sourceRevision) set.require_basis = true;
  if (note) set.note = note;
  return set;
}

/**
 * Approve each block whose translation already is a correction's content,
 * each at the revision the server holds for it, with the correction's reasons
 * and note. The server records the decision under this person with their
 * reasons and note. It answers unchanged when their own decision with the
 * same reasons and note already stands (the first attempt landed), and
 * applied otherwise.
 */
export function confirmSet(
  card: DeckCard,
  blocks: readonly Decided[],
  reasons: readonly FixReason[],
  note?: string,
): ChangeSet {
  return changeSet(
    blocks.map((d) => decideOp(d, "establish", reasons)),
    card,
    note,
  );
}

/** Approve the translation as the card shows it, and each copy. */
export function approveSet(card: DeckCard): ChangeSet {
  return changeSet(
    decidedOf(card).map((d) => decideOp(d, "establish")),
    card,
  );
}

/**
 * Reject the translation and each copy, with the reasons and an optional
 * note the next draft reads.
 */
export function rejectSet(card: DeckCard, reasons: readonly FixReason[], note?: string): ChangeSet {
  return changeSet(
    decidedOf(card).map((d) => decideOp(d, "reject", reasons)),
    card,
    note,
  );
}

/**
 * Correct the translation and approve the correction in one set. Both
 * operations name the revision the card showed: the server checks each against
 * the edition as the set found it.
 */
export function fixSet(
  card: DeckCard,
  runs: readonly Run[],
  reasons: readonly FixReason[],
  note?: string,
): ChangeSet {
  return changeSet(
    decidedOf(card).flatMap((d) => [setContentOp(d, runs), decideOp(d, "establish", reasons)]),
    card,
    note,
  );
}

/**
 * Withdraw a decision that already landed, on the revision the decision left:
 * the undo of a sent approval or rejection. The translation returns to review.
 * `copies` maps each copy's block the decision reached to the revision it
 * left there.
 */
export function withdrawSet(
  card: DeckCard,
  revision: string,
  copies: Readonly<Record<string, string>> = {},
): ChangeSet {
  const ops: DecideOp[] = [
    { op: "decide", at: cardRef(card), if_match: revision, outcome: "withdraw" },
  ];
  for (const c of card.copies ?? []) {
    const rev = copies[c.blockId];
    if (!rev) continue;
    ops.push({
      op: "decide",
      at: { doc: c.item, block: c.blockId, edition: card.locale },
      if_match: rev,
      outcome: "withdraw",
    });
  }
  return { schema: CHANGE_SCHEMA_ID, ops };
}

/**
 * The revision each block's last operation left in a change set's result,
 * keyed by block: what a later withdrawal names.
 */
export function revisionsOf(set: ChangeSet, result: ChangeResult): Record<string, string> {
  const out: Record<string, string> = {};
  for (const r of result.ops) {
    const op = set.ops[r.i];
    const block = op && "at" in op ? op.at.block : undefined;
    if (block && r.after) out[block] = r.after;
  }
  return out;
}

/** What became of a change set. */
export type ChangeOutcome =
  /** It landed. `revision` is the revision the last operation left. */
  | { status: "applied"; result: ChangeResult; revision?: string }
  /**
   * Part of it landed: under a `block` separation-of-duties policy a
   * correction is kept and its approval refused, so the block waits for a
   * second reviewer.
   */
  | { status: "held"; result: ChangeResult; error?: ChangeError }
  /**
   * An approval of work the sender directed, in a team under a warn or block
   * separation-of-duties policy: the server recorded it as their self-review,
   * and another member's approval decides.
   */
  | { status: "self_reviewed"; result: ChangeResult; error: ChangeError }
  /** The translation or its source moved after the card was read. */
  | {
      status: "stale";
      result: ChangeResult;
      op: OpResult;
      current?: CurrentEdition;
      field?: string;
    }
  | { status: "refused"; result: ChangeResult; error: ChangeError };

// A plural or select is a structure, not a run of text, so no edition text
// equals it: a correction that holds one is never taken as already landed.
const NO_MATCH = "\u0000";

/**
 * Runs in the placeholder form a read shows: an inline code is an
 * `<x id="…"/>` token, as core/change writes it in a stale refusal's
 * `current.text`.
 */
const PLACEHOLDER_FORM: ModelRunSpec<TaggedPiece> = {
  text: (r) => ({ text: r.text }),
  ph: ({ ph }) => ({ tag: `<x id="${ph.id}/"/>` }),
  pcOpen: ({ pcOpen }) => ({ tag: `<x id="${pcOpen.id}"/>` }),
  pcClose: ({ pcClose }) => ({ tag: `<x id="/${pcClose.id}"/>` }),
  sub: ({ sub }) => ({ tag: `<x id="sub:${sub.id}"/>` }),
  plural: () => ({ tag: NO_MATCH }),
  select: () => ({ tag: NO_MATCH }),
  fallback: () => ({ tag: NO_MATCH }),
};

/**
 * Runs in the placeholder form a read shows, with tag syntax the text holds as
 * prose escaped as the read escapes it (joinTagged).
 */
export function placeholderForm(runs: readonly Run[]): string {
  return joinTagged(projectRuns(runs, PLACEHOLDER_FORM));
}

/**
 * Whether two run sequences are the same content: every run of every kind
 * equal, codes by id, type and attributes, plural forms and select cases
 * included. Both sides go through the declared change-run projection
 * (toChangeRuns), so no kind is compared by its text alone.
 */
export function sameContent(a: readonly Run[], b: readonly Run[]): boolean {
  return canonicalJSON(toChangeRuns(a)) === canonicalJSON(toChangeRuns(b));
}

/** JSON with object keys sorted and absent fields left out. */
function canonicalJSON(v: unknown): string {
  return JSON.stringify(v, (_key, value: unknown) => {
    if (value && typeof value === "object" && !Array.isArray(value)) {
      const sorted: Record<string, unknown> = {};
      for (const k of Object.keys(value as object).sort()) {
        const field = (value as Record<string, unknown>)[k];
        if (field !== undefined) sorted[k] = field;
      }
      return sorted;
    }
    return value;
  });
}

/** Read a change set's result into the outcome a review surface acts on. */
export function readOutcome(result: ChangeResult): ChangeOutcome {
  const refused = result.ops.filter((op) => op.status === "refused");
  if (result.status === "partial") {
    return { status: "held", result, error: refused.find((op) => op.error)?.error };
  }
  if (result.status !== "refused") {
    const last = result.ops.length > 0 ? result.ops[result.ops.length - 1] : undefined;
    return { status: "applied", result, revision: last?.after };
  }
  const self = refused.find((op) => op.error?.code === "self_reviewed");
  if (self?.error && refused.every((op) => op.error?.code === "self_reviewed")) {
    return { status: "self_reviewed", result, error: self.error };
  }
  const stale = refused.find((op) => op.error?.code === "stale");
  if (stale) {
    return {
      status: "stale",
      result,
      op: stale,
      current: stale.current,
      field: stale.error?.field,
    };
  }
  const error = result.error ??
    refused.find((op) => op.error)?.error ?? {
      code: "invalid",
      message: "the change was rejected",
    };
  return { status: "refused", result, error };
}
