import type { Run } from "@neokapi/contract-types";

/**
 * The shapes the editor reads. A host maps what its backend serves onto these;
 * the components never see a backend type.
 */

/**
 * Per-locale lifecycle status of a committed translation: the framework's
 * `model.Edition.Status` ladder ("" = no committed status yet).
 */
export type TargetStatus = "" | "draft" | "translated" | "established";

/**
 * A per-locale committed target: the plain text plus its lifecycle status
 * (mirrors the per-locale `model.Edition`). Targets maps are keyed by
 * `EditionKey.MarshalText`; for tone- and channel-free editions that is the
 * plain locale string (e.g. "fr").
 */
export interface TargetInfo {
  text?: string;
  status?: TargetStatus;
}

/**
 * A `targets` map entry: a `TargetInfo`, or the target text as a bare string
 * (older payloads and plain optimistic writes). Read through `getTargetText`
 * and `getBlockStatus` in `blockStatus.ts` rather than indexing directly.
 */
export type TargetEntry = string | TargetInfo;

/** A block's per-locale progress bucket. */
export type BlockStatusBucket = "not-started" | "draft" | "translated" | "established";

/** An entity annotation on a block's source. */
export interface EditorEntity {
  key: string;
  text: string;
  type: string;
  /** UTF-8 byte offset into the block's plain source (`model.Anchor.ByteSpan`). */
  start: number;
  end: number;
  dnt: boolean;
  source?: string;
  locale?: string;
}

/**
 * One block as the editor reads it.
 *
 * `source_runs` / `targets_runs` are the RFC 0001 typed run sequences: the
 * content model itself, inline codes included. Run-anchored data (overlay
 * ranges, segment spans, check-finding positions) only means anything against
 * these, and every surface reads them through `blockContent.ts` and a declared
 * RunSpec projection. The plain `source` and `targets[locale].text` beside
 * them carry no codes; a block served without runs (an older payload, a
 * fixture) reads its text as one run.
 */
export interface EditorBlock {
  id: string;
  /**
   * The block's durable key inside its item (`convergence.BlockKey`): the key
   * an upload or a push resolved, else the reader's name, else the reader's
   * id. The rendered document marks each `<kat-block>` with it, while `id` is
   * the row id the store mints, so a message between a block and its document
   * names the block by this key. Absent for a block stored without an item.
   */
  source_id?: string;
  /**
   * The name the format reader gave this block. For a catalog format it is the
   * unit's key path ("errors.network.timeout" for JSON and YAML, the entry key
   * for properties), which is what the keyed preview shows beside the value.
   * Prose formats leave it empty.
   */
  name?: string;
  source: string;
  /**
   * RFC 0001 typed source runs: the content with its inline codes. A surface
   * reads them through `blockContent.ts` and projects them through a declared
   * RunSpec; a block served without them reads its `source` text as one run.
   */
  source_runs?: Run[];
  targets: Record<string, TargetEntry>;
  /** Per-locale typed target runs, keyed like `targets`. */
  targets_runs?: Record<string, Run[]>;
  translatable: boolean;
  /** Whether the source carries an inline code, as the host read it. */
  has_inline_codes?: boolean;
  properties: Record<string, string>;
  entities?: EditorEntity[];
  /**
   * Each served locale's translation revision, as the block was read: the
   * `if_match` an operation on that translation sends. `"absent"` names a
   * locale the block holds no translation for. A surface that saves or decides
   * names the revision it rendered, so a translation someone changed in the
   * meantime is refused rather than overwritten.
   */
  target_revisions?: Record<string, string>;
  /** The original's revision, which a decision on a translation beside it names. */
  source_revision?: string;
}

/** A place a collection's strings can be seen in situ. */
export interface PreviewHost {
  kind: string;
  url: string;
}

/** The preview kinds the editor knows how to resolve a view within. */
export const PREVIEW_KIND_STORYBOOK = "storybook";

/** A term from the terms store found in a block's source, by character offset. */
export interface EditorTermMatch {
  source_term: string;
  target_terms: string[];
  domain: string;
  status: string;
  start: number;
  end: number;
  project_id?: string;
  stream?: string;
}
