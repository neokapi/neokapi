/**
 * Content changes: what an editor surface sends when a person saves a
 * translation, decides on one, writes a note or marks an entity. Each is an
 * operation of a change set (kapi.change/v1, typed by @neokapi/contract-types)
 * sent to the host. An operation on a translation names the
 * revision the surface rendered (`if_match`), so the host refuses it when
 * someone changed the translation in the meantime, and the refusal carries the
 * translation as it now stands.
 */

import {
  CHANGE_ERROR_HTTP_STATUS,
  CHANGE_SCHEMA_ID,
  type AnnotateOp,
  type ChangeAnchor,
  type ChangeError,
  type ChangeFinding,
  type ChangeGate,
  type ChangeOp,
  type ChangeRef,
  type ChangeResult,
  type ChangeSet,
  type CurrentEdition,
  type DecideOp,
  type DecideOutcome,
  type OpResult,
  type PersonReason,
  type RunPos,
  type UnannotateOp,
} from "@neokapi/contract-types";
import {
  otherBranch,
  projectRuns,
  joinTagged,
  runKindOf,
  type TaggedPiece,
  type ModelRunSpec,
  type Run,
} from "@neokapi/kapi-format";
import { targetRuns } from "../blockContent";
import type { EditorBlock } from "../model";

/** A change set of content operations (kapi.change/v1). */
export type ContentChangeSet = ChangeSet;
export type { ChangeResult };

/** The revision an edition holds when it does not exist. */
export const ABSENT_REVISION = "absent";

/**
 * The revision of a block's translation in one language as the surface rendered
 * it: what `if_match` names. A block served without its revisions has none to
 * name for a translation it holds, and an edit then has nothing to guard it, so
 * that is an error rather than a guess.
 */
export function renderedRevision(block: EditorBlock, locale: string): string {
  const rev = block.target_revisions?.[locale];
  if (rev) return rev;
  if (block.targets?.[locale] == null) return ABSENT_REVISION;
  throw new Error(
    `block ${block.id} was read without the revision of its ${locale} translation; reload it before changing it`,
  );
}

/** A block's translation in one language, in an item. */
export function translationRef(item: string, blockId: string, locale: string): ChangeRef {
  return { doc: item, block: blockId, edition: locale };
}

/** A block's source, in an item: the block's own edition. */
export function sourceRef(item: string, blockId: string): ChangeRef {
  return { doc: item, block: blockId };
}

/**
 * A block's translation in one language as runs, codes included: the typed runs
 * the server served, else its text as one run. Empty when the block holds no
 * translation there. An edit built on these keeps the translation's codes; one
 * built on its plain text would drop them.
 */
export function translationRuns(block: EditorBlock, locale: string): Run[] {
  return targetRuns(block, locale);
}

/**
 * A translation with text added at its end, codes kept: what inserting a term
 * into a translation no editor has open saves.
 */
export function appendText(runs: readonly Run[], text: string): Run[] {
  if (runs.length === 0) return [{ text }];
  const last = runs[runs.length - 1];
  const run = last as Extract<Run, { text: string }>;
  if (runKindOf(last) === "text" && !run.noTranslate) {
    // The words join the text they follow, as typing them would.
    return [...runs.slice(0, -1), { ...run, text: `${run.text} ${text}` }];
  }
  return [...runs, { text: ` ${text}` }];
}

/** A review decision on a translation, on the revision the reviewer read. */
export function decideTranslation(
  item: string,
  block: EditorBlock,
  locale: string,
  outcome: DecideOutcome,
  ifMatch: string = renderedRevision(block, locale),
  /** What a person says is wrong with a translation they reject. */
  reasons?: readonly PersonReason[],
): DecideOp {
  return {
    op: "decide",
    at: translationRef(item, block.id, locale),
    if_match: ifMatch,
    outcome,
    ...(reasons?.length && { reasons: [...reasons] }),
  };
}

/**
 * The decision a review control makes: an approval establishes the
 * translation; a clearing call withdraws it to translated, or rejects it to
 * draft (`rung` "draft"), so it re-enters the work queue.
 */
export function decisionOutcome(
  reviewed: boolean,
  rung?: "established" | "translated" | "draft",
): Exclude<DecideOutcome, "prereview"> {
  if (reviewed) return "establish";
  return rung === "draft" ? "reject" : "withdraw";
}

/** The annotation type a person's note on a block is. */
export const NOTE_ANNOTATION = "note";

/** A note on a block. Notes sit on the source; the server stamps the author. */
export function addNote(item: string, blockId: string, text: string): AnnotateOp {
  return { op: "annotate", at: sourceRef(item, blockId), type: NOTE_ANNOTATION, value: { text } };
}

/** Remove a note from a block. */
export function removeNote(item: string, blockId: string, noteId: string): UnannotateOp {
  return { op: "unannotate", at: sourceRef(item, blockId), type: NOTE_ANNOTATION, id: noteId };
}

/** The annotation type an entity marked on a block's source is. */
export const ENTITY_ANNOTATION = "entity";

/** An entity a person marks in a block's source. */
export interface MarkedEntity {
  text: string;
  type: string;
  /** Where the entity starts and ends in the block's source text (`block.source`). */
  start: number;
  end: number;
  dnt: boolean;
  source?: string;
  locale?: string;
}

/**
 * Mark an entity in a block's source. The value is the entity annotation the
 * engine registers, field for field, so the server stores it as one.
 */
export function markEntity(item: string, block: EditorBlock, entity: MarkedEntity): AnnotateOp {
  return {
    op: "annotate",
    at: sourceRef(item, block.id),
    type: ENTITY_ANNOTATION,
    anchor: textRangeAnchor(sourceRuns(block), block.source, entity.start, entity.end),
    value: {
      Text: entity.text,
      Type: entity.type,
      Locale: entity.locale ?? "",
      DNT: entity.dnt,
      Source: entity.source ?? "manual",
    },
  };
}

/** A block's source as runs: the typed runs, or its text as one run. */
function sourceRuns(block: EditorBlock): readonly Run[] {
  if (block.source_runs && block.source_runs.length > 0) return block.source_runs as Run[];
  return [{ text: block.source }];
}

/**
 * The anchor of a span of a block's source text, from offsets into the text a
 * surface shows (`block.source`, string indexes) to run positions. A position
 * is a run index and a code-point offset into that run, counted the way the
 * engine flattens a run sequence (model.RangeAnchor), so the anchor resolves to
 * the same words.
 */
export function textRangeAnchor(
  runs: readonly Run[],
  text: string,
  start: number,
  end: number,
): ChangeAnchor {
  const codePoints = (s: string) => Array.from(s).length;
  const lengths = projectRuns(runs, FLAT_LENGTH_SPEC);
  const position = (offset: number): RunPos => {
    if (offset <= 0) return { run: 0, offset: 0 };
    let pos = 0;
    for (let i = 0; i < lengths.length; i++) {
      const l = lengths[i];
      if (l === 0) continue;
      if (offset < pos + l) return { run: i, offset: offset - pos };
      if (offset === pos + l) return { run: i + 1, offset: 0 };
      pos += l;
    }
    return { run: lengths.length, offset: 0 };
  };
  return {
    kind: "range",
    start: position(codePoints(text.slice(0, start))),
    end: position(codePoints(text.slice(0, end))),
  };
}

const flatLength = (runs: readonly Run[]): number =>
  projectRuns(runs, FLAT_LENGTH_SPEC).reduce((a, b) => a + b, 0);

/**
 * How much of the flattened text each run is, in code points. A code holds no
 * text; a plural or select reads as its `other` branch, as the engine reads it.
 * Every kind answers with a number, so the lengths stay aligned with the runs.
 */
const FLAT_LENGTH_SPEC: ModelRunSpec<number> = {
  text: (r) => Array.from(r.text).length,
  ph: () => 0,
  pcOpen: () => 0,
  pcClose: () => 0,
  sub: () => 0,
  plural: ({ plural }) => flatLength(otherBranch(plural.forms as Record<string, Run[]>)),
  select: ({ select }) => flatLength(otherBranch(select.cases)),
  fallback: () => 0,
};

/**
 * Runs in the placeholder form a read shows (the form a stale refusal's
 * `current.text` comes in): text as it is, and each inline code as an
 * `<x id="…"/>` placeholder, with tag syntax the text holds as prose escaped
 * (joinTagged). A plural or select reads as its `other` branch.
 */
export function placeholderText(runs: readonly Run[]): string {
  return joinTagged(placeholderPieces(runs));
}

function placeholderPieces(runs: readonly Run[]): TaggedPiece[] {
  return projectRuns(runs, PLACEHOLDER_SPEC);
}

const PLACEHOLDER_SPEC: ModelRunSpec<TaggedPiece> = {
  text: (r) => ({ text: r.text }),
  ph: ({ ph }) => ({ tag: `<x id="${ph.id}/"/>` }),
  pcOpen: ({ pcOpen }) => ({ tag: `<x id="${pcOpen.id}"/>` }),
  pcClose: ({ pcClose }) => ({ tag: `<x id="/${pcClose.id}"/>` }),
  sub: ({ sub }) => ({ tag: `<x id="sub:${sub.id}"/>` }),
  plural: {
    expand: ({ plural }) => placeholderPieces(otherBranch(plural.forms as Record<string, Run[]>)),
  },
  select: { expand: ({ select }) => placeholderPieces(otherBranch(select.cases)) },
  fallback: () => ({ tag: "" }),
};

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

/** A change set of ops. */
export function contentChangeSet(ops: ChangeOp[], opts: ChangeSetOptions = {}): ContentChangeSet {
  const set: ContentChangeSet = { schema: CHANGE_SCHEMA_ID, ops };
  if (opts.note) set.note = opts.note;
  if (opts.gate) set.gate = opts.gate;
  return set;
}

/** What became of a change set, read from its result. */
export type ChangeOutcome =
  | { status: "applied"; result: ChangeResult }
  | { status: "stale"; result: ChangeResult; op: OpResult; current: CurrentEdition }
  | {
      status: "gate_failed";
      result: ChangeResult;
      error: ChangeError;
      /** The failing findings the change would introduce. */
      findings: ChangeFinding[];
    }
  | { status: "refused"; result: ChangeResult; error: ChangeError };

/**
 * Read a change set's result: applied (or previewed), stale on an operation
 * whose edition moved (with the edition as it stands), refused by a check of
 * the content alone (with the findings that failed it), or refused for any
 * other reason (with the first refusal).
 */
export function readOutcome(result: ChangeResult): ChangeOutcome {
  if (result.status !== "refused") return { status: "applied", result };
  if (result.error) return { status: "refused", result, error: result.error };
  const refused = result.ops.filter((op) => op.status === "refused");
  const stale = refused.find((op) => op.error?.code === "stale" && op.current);
  if (stale?.current) return { status: "stale", result, op: stale, current: stale.current };
  const gated = refused.filter((op) => op.error?.code === "gate_failed");
  if (gated.length > 0 && gated.length === refused.length) {
    return {
      status: "gate_failed",
      result,
      error: gated[0].error as ChangeError,
      findings: result.docs.flatMap((d) => (d.findings ?? []).filter((f) => f.fails)),
    };
  }
  const error = refused.find((op) => op.error)?.error ?? {
    code: "invalid",
    message: "the change was refused",
  };
  return { status: "refused", result, error };
}

/** The revision an operation left its edition at, when it says. */
export function revisionAfter(result: ChangeResult, index = 0): string | undefined {
  return result.ops.find((op) => op.i === index)?.after;
}

/**
 * A change set the server refused for a reason other than a stale revision. Its
 * message is the refusal's, which a surface shows as the error's cause, and its
 * status is the one the refusal's code is answered with.
 */
export class ChangeRefusedError extends Error {
  readonly result: ChangeResult;
  readonly error: ChangeError;
  readonly status: number;

  constructor(result: ChangeResult, error: ChangeError) {
    super(error.message);
    this.name = "ChangeRefusedError";
    this.result = result;
    this.error = error;
    this.status = CHANGE_ERROR_HTTP_STATUS[error.code];
  }
}

/**
 * Whether a refusal is the server recording an approval of work the sender
 * directed as their self-review: in a team under a warn or block
 * separation-of-duties policy, another member's approval decides it.
 */
export function isSelfReviewed(e: unknown): boolean {
  return e instanceof ChangeRefusedError && e.error.code === "self_reviewed";
}
