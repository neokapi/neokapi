/**
 * @neokapi/kapi-format — deterministic .kbf.json serialization.
 *
 * Produces the same bytes `core/kbf.Marshal` produces in Go: 2-space
 * indent, no HTML escaping, trailing newline, fields emitted in the
 * struct-definition order the spec pins down. The byte output is
 * stable for hashing and git diffing across runs, machines, and
 * language implementations.
 */

import type {
  Block,
  BlockPreviewHints,
  BlockV1,
  Document,
  Edition,
  File,
  Generator,
  Origin,
  Placeholder,
  Project,
  Run,
  Skeleton,
  Vocabulary,
} from "./block.ts";
import { Kind, SchemaVersion, SourceEdition } from "./block.ts";
import { upgradeBlock } from "./editions.ts";

/**
 * Serialize a .kbf.json File to UTF-8 bytes. Deterministic: identical
 * input yields identical bytes across runs, machines, and language
 * implementations.
 */
export function marshalFile(file: File): Uint8Array {
  const canon = canonicalFile(file);
  return jsonBytes(canon);
}

/**
 * Serialize a single Block deterministically. Used for manifest
 * computation and for tests that assert byte-level parity against
 * Go goldens without wrapping in a File envelope.
 */
export function marshalBlock(block: Block): Uint8Array {
  return jsonBytes(canonicalBlock(block));
}

/**
 * Build a minimal File envelope around one or more documents.
 * Convenience for extractors that produce documents but don't want
 * to hand-assemble the envelope fields.
 */
export function newFile(opts: {
  generator: Generator;
  project: Project;
  documents: Document[];
  created?: string;
  vocabulary?: Vocabulary;
}): File {
  return {
    schemaVersion: SchemaVersion,
    kind: Kind,
    ...(opts.created != null ? { created: opts.created } : {}),
    generator: opts.generator,
    project: opts.project,
    ...(opts.vocabulary ? { vocabulary: opts.vocabulary } : {}),
    documents: opts.documents,
  };
}

// ─── Canonical ordering helpers ──────────────────────────────────

// canonicalFile writes the blocks in the current schema, so a file whose version
// is not a minor of the current major (absent, schema 1.0, or not a version) is
// stamped SchemaVersion, as Go core/kbf.Marshal stamps it.
function canonicalFile(f: File): unknown {
  return omitUndefined({
    schemaVersion: isCurrentSchema(f.schemaVersion) ? f.schemaVersion : SchemaVersion,
    kind: f.kind ?? Kind,
    created: f.created,
    generator: canonicalGenerator(f.generator),
    project: canonicalProject(f.project),
    vocabulary: f.vocabulary ? canonicalVocabulary(f.vocabulary) : undefined,
    documents: f.documents.map(canonicalDocument),
  });
}

function canonicalGenerator(g: Generator): unknown {
  return omitUndefined({
    id: g.id,
    version: g.version,
    capabilities: nonEmpty(g.capabilities),
  });
}

function canonicalProject(p: Project): unknown {
  return { id: p.id, sourceLocale: p.sourceLocale };
}

function canonicalVocabulary(v: Vocabulary): unknown {
  return omitUndefined({ extends: nonEmpty(v.extends) });
}

function canonicalDocument(d: Document): unknown {
  return omitUndefined({
    id: d.id,
    documentType: d.documentType,
    path: d.path,
    sourceHash: d.sourceHash,
    skeleton: d.skeleton ? canonicalSkeleton(d.skeleton) : undefined,
    blocks: d.blocks.map(canonicalBlock),
  });
}

function canonicalSkeleton(s: Skeleton): unknown {
  // Field order mirrors Go core/kbf.Skeleton: ref then inline.
  return omitUndefined({ ref: s.ref, inline: s.inline });
}

// canonicalBlock writes a block in the current schema. A block still in the
// schema 1.0 shape is read as its editions first (upgradeBlock), so a caller
// holding one writes what Go core/kbf writes after reading it.
function canonicalBlock(input: Block | BlockV1): unknown {
  const b = upgradeBlock(input);
  return omitUndefined({
    id: b.id,
    hash: b.hash,
    translatable: b.translatable,
    type: b.type,
    editions: canonicalEditions(b.editions),
    unlabelled: b.unlabelled ? canonicalEdition(b.unlabelled) : undefined,
    // placeholders is a required field: emitted always, even as `[]`, to match
    // Go (core/kbf.Block.MarshalJSON writes an empty list for none).
    placeholders: (b.placeholders ?? []).map(canonicalPlaceholder),
    properties: b.properties,
    preview: b.preview ? canonicalPreview(b.preview) : undefined,
  });
}

// canonicalEditions writes every edition under its key in sorted order, with
// the source present (empty) even when the block holds none, as Go
// core/kbf.Block.MarshalJSON does.
function canonicalEditions(editions: Block["editions"] | undefined): Record<string, unknown> {
  const all: Record<string, Edition> = { [SourceEdition]: { runs: [] }, ...editions };
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(all).sort()) {
    out[key] = canonicalEdition(all[key] ?? { runs: [] });
  }
  return out;
}

// canonicalEdition emits an edition in Go struct-field order (runs, status,
// origin, score, derived), leaving out what Go's omitempty and omitzero leave
// out: an empty status, a zero score, an origin that records nothing.
function canonicalEdition(e: Edition): unknown {
  return omitUndefined({
    runs: (e.runs ?? []).map(canonicalRun),
    status: e.status ? e.status : undefined,
    origin: canonicalOrigin(e.origin),
    score: e.score ? e.score : undefined,
    derived: e.derived ? { from: e.derived.from ?? "", rev: e.derived.rev ?? "" } : undefined,
  });
}

// canonicalOrigin emits an origin in Go struct-field order (core/model.Origin),
// each empty field left out, and no origin at all when every field is empty.
function canonicalOrigin(o: Origin | undefined): unknown {
  if (!o) return undefined;
  const out = omitUndefined({
    kind: o.kind || undefined,
    engine: o.engine || undefined,
    tool: o.tool || undefined,
    reference: o.reference || undefined,
    timestamp: o.timestamp || undefined,
    confidence: o.confidence ? o.confidence : undefined,
    profile: o.profile || undefined,
    profile_version: o.profile_version || undefined,
    context_fingerprint: o.context_fingerprint || undefined,
    prompt_contract: o.prompt_contract ? o.prompt_contract : undefined,
    voice_locale: o.voice_locale || undefined,
  });
  return Object.keys(out).length > 0 ? out : undefined;
}

// canonicalPreview emits the preview hints in Go struct-field order and
// deep-sorts sampleValues keys to match Go's encoding/json map-key sorting.
function canonicalPreview(p: BlockPreviewHints): unknown {
  return omitUndefined({
    storyId: p.storyId,
    snapshotPath: p.snapshotPath,
    sampleValues: p.sampleValues
      ? (sortKeysDeep(p.sampleValues) as Record<string, unknown>)
      : undefined,
    screens: p.screens && p.screens.length > 0 ? p.screens : undefined,
  });
}

// sortKeysDeep recursively sorts object keys so a JSON.stringify of the result
// matches Go's encoding/json, which sorts every map's keys.
function sortKeysDeep(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(sortKeysDeep);
  if (v && typeof v === "object") {
    const out: Record<string, unknown> = {};
    for (const k of Object.keys(v as Record<string, unknown>).sort()) {
      out[k] = sortKeysDeep((v as Record<string, unknown>)[k]);
    }
    return out;
  }
  return v;
}

function canonicalRun(r: Run): unknown {
  // `noTranslate` is a sibling of `text`, not a nested payload, so it has to be
  // copied across explicitly — rebuilding the run as `{ text }` alone silently
  // unprotects a code span, and the canonical form is what gets written back.
  if ("text" in r) {
    return r.noTranslate ? { text: r.text, noTranslate: true } : { text: r.text };
  }
  if ("ph" in r) return { ph: omitUndefined({ ...r.ph }) };
  if ("pcOpen" in r) return { pcOpen: omitUndefined({ ...r.pcOpen }) };
  if ("pcClose" in r) return { pcClose: omitUndefined({ ...r.pcClose }) };
  if ("sub" in r) return { sub: omitUndefined({ ...r.sub }) };
  if ("plural" in r) {
    const formsIn = r.plural.forms;
    const keys = Object.keys(formsIn).sort();
    const forms: Record<string, unknown> = {};
    for (const k of keys) forms[k] = formsIn[k as keyof typeof formsIn]?.map(canonicalRun);
    return {
      plural: omitUndefined({
        pivot: r.plural.pivot,
        forms,
      }),
    };
  }
  if ("select" in r) {
    const casesIn = r.select.cases;
    const keys = Object.keys(casesIn).sort();
    const cases: Record<string, unknown> = {};
    for (const k of keys) cases[k] = casesIn[k]?.map(canonicalRun);
    return {
      select: omitUndefined({ pivot: r.select.pivot, cases }),
    };
  }
  throw new Error("kbf: run has no recognized discriminator");
}

function canonicalPlaceholder(p: Placeholder): unknown {
  return omitUndefined({
    name: p.name,
    kind: p.kind,
    jsType: p.jsType,
    sourceExpr: p.sourceExpr,
    optional: p.optional,
  });
}

// isCurrentSchema reports whether version is a minor of the current major.
function isCurrentSchema(version: string | undefined): version is string {
  const major = /^(\d+)\.(\d+)$/.exec(version ?? "")?.[1];
  return major !== undefined && major === SchemaVersion.split(".")[0];
}

// ─── Marshal plumbing ────────────────────────────────────────────

function jsonBytes(value: unknown): Uint8Array {
  const text = `${JSON.stringify(value, null, 2)}\n`;
  return new TextEncoder().encode(text);
}

function omitUndefined<T extends object>(obj: T): T {
  for (const key of Object.keys(obj) as Array<keyof T>) {
    if (obj[key] === undefined) delete obj[key];
  }
  return obj;
}

function nonEmpty<T>(arr: T[] | undefined): T[] | undefined {
  return arr && arr.length > 0 ? arr : undefined;
}
