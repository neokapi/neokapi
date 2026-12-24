// The KBF conformance cases: each one runs an operation on the canonical Go
// engine (core/kbf, through the wasm `kbf` endpoint) and, where the TypeScript
// mirror (@neokapi/kapi-format) implements the same operation, on the mirror.
// kbf-smoke.ts runs them. A case with `expected` holds each engine to that
// value; a case without it holds the two engines to each other.
import {
  marshalFile,
  parseFile,
  renderBlockHtml,
  resolveAnchor,
  sourceEditions,
  validateAnchor,
  validateTargetAgainstSource,
} from "../../packages/kapi-format/src/index.ts";
import type {
  Annotation,
  AnnotationAnchor,
  Block,
  File,
  Run,
} from "../../packages/kapi-format/src/index.ts";
import {
  SCHEMA1_KBF,
  emailBody,
  filesHeading,
  kbfSampleById,
  kbfText,
  likeNotification,
  shoppingCart,
  tagChip,
} from "../../packages/kapi-lab/src/kbfFixtures.ts";

/** The wasm `kbf` endpoint: one request object in, one response object out. */
export interface KbfEndpoint {
  kbf(req: unknown): Promise<Record<string, unknown>>;
}

type Category = "serialization" | "preview" | "anchor" | "target" | "structure";

export interface ConfCase {
  id: string;
  name: string;
  description: string;
  category: Category;
  /** Expected normalized value; when set, each engine is checked against it. */
  expected?: string;
  /** Run against the canonical Go engine. */
  runGo: (rt: KbfEndpoint) => Promise<string> | string;
  /** Run against the TypeScript mirror; omit for canonical-engine-only cases. */
  runTs?: () => Promise<string> | string;
}

// A well-formed record about a block that is not the one it is validated
// against — the mismatch anchor resolution alone cannot see, because the anchor
// no longer carries a block id.
const blockMismatchAnnotation: Annotation = {
  type: "annotation",
  id: "block-mismatch",
  block: "nope",
  anchor: { kind: "block" },
  data: {},
};

// ─── normalization helpers ───────────────────────────────────────────────

async function sha256Hex(bytes: Uint8Array): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", bytes as unknown as ArrayBuffer);
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

async function goAnchor(rt: KbfEndpoint, block: Block, anchor: AnnotationAnchor): Promise<string> {
  const res = await rt.kbf({ op: "resolveAnchor", block, anchor });
  const r = (res.resolution as Record<string, unknown>) ?? {};
  if (!r.ok) return `fail:${String(r.reason)}`;
  switch (r.kind) {
    case "run":
      return `ok:run:${String(r.runId)}`;
    case "range":
      return `ok:range:${String(r.rangeText)}`;
    case "form":
      return `ok:form:${String(r.formRunCount)}`;
    default:
      return "ok:block";
  }
}

async function goValidateAnnotation(
  rt: KbfEndpoint,
  block: Block,
  annotation: Annotation,
): Promise<string> {
  const res = await rt.kbf({ op: "validateAnnotation", block, annotation });
  const v = (res.validation as Record<string, unknown>) ?? {};
  return v.valid ? "valid" : `fail:${String(v.reason)}`;
}

function tsValidateAnnotation(block: Block, annotation: Annotation): string {
  const err = validateAnchor(block, annotation);
  return err === null ? "valid" : `fail:${err.reason}`;
}

function tsAnchor(block: Block, anchor: AnnotationAnchor): string {
  const r = resolveAnchor(block, anchor);
  if (!r.ok) return `fail:${r.reason}`;
  switch (r.kind) {
    case "run": {
      // A run is an object with one key, its kind. Only the id is compared.
      const [payload] = Object.values(r.run) as { id?: string }[];
      return `ok:run:${payload?.id ?? ""}`;
    }
    case "range":
      return `ok:range:${r.text}`;
    case "form":
      return `ok:form:${r.runs.length}`;
    default:
      return "ok:block";
  }
}

async function goValidateTarget(rt: KbfEndpoint, source: Block, target: Run[]): Promise<string> {
  const res = await rt.kbf({ op: "validateTarget", source, target });
  const errs = (res.errors as Array<{ kind: string }>) ?? [];
  return normKinds(errs.map((e) => e.kind));
}

function tsValidateTarget(source: Block, target: Run[]): string {
  return normKinds(validateTargetAgainstSource(source, target).map((e) => e.kind));
}

async function goValidateBlock(rt: KbfEndpoint, block: unknown): Promise<string> {
  const res = await rt.kbf({ op: "validateBlock", block });
  if (!res.ok) return "decode-rejected";
  const errs = (res.errors as Array<{ kind: string }>) ?? [];
  return normKinds(errs.map((e) => e.kind));
}

async function goAccepts(rt: KbfEndpoint, kbf: string): Promise<string> {
  return (await rt.kbf({ op: "roundtrip", kbf })).ok ? "accepted" : "rejected";
}

function tsAccepts(kbf: string): string {
  try {
    parseFile(kbf);
    return "accepted";
  } catch {
    return "rejected";
  }
}

function normKinds(kinds: string[]): string {
  return kinds.length === 0 ? "valid" : [...kinds].sort().join(",");
}

// ─── fixtures derived for cases ──────────────────────────────────────────

const fullFile: File = kbfSampleById("full").file;
const selectFile: File = kbfSampleById("select").file;
const subFile: File = kbfSampleById("sub").file;
const pluralFile: File = kbfSampleById("plural").file;
const editionsFile: File = kbfSampleById("editions").file;

// A valid files-heading target: preserves the `muted` paired code and the
// `count` variable, only the literal text is translated.
const filesHeadingValidTarget: Run[] = [
  {
    pcOpen: {
      id: "1",
      type: "jsx:element",
      subType: "span",
      data: '<span className="muted">',
      equiv: "muted",
    },
  },
  { text: "(" },
  {
    ph: {
      id: "2",
      type: "jsx:var",
      subType: "number",
      data: "{count}",
      equiv: "count",
    },
  },
  { text: " trouvés)" },
  {
    pcClose: {
      id: "1",
      type: "jsx:element",
      subType: "span",
      data: "</span>",
      equiv: "muted",
    },
  },
];
// Drops the required `count` variable.
const filesHeadingMissingTarget: Run[] = [
  {
    pcOpen: {
      id: "1",
      type: "jsx:element",
      subType: "span",
      data: '<span className="muted">',
      equiv: "muted",
    },
  },
  { text: "(aucun)" },
  {
    pcClose: {
      id: "1",
      type: "jsx:element",
      subType: "span",
      data: "</span>",
      equiv: "muted",
    },
  },
];
// Introduces a placeholder the source never declared.
const filesHeadingExtraTarget: Run[] = [
  ...filesHeadingValidTarget,
  { ph: { id: "9", type: "jsx:var", data: "{stray}", equiv: "stray" } },
];
// A tag-chip target that keeps only the required `label`, dropping both
// optional nodes — legitimate.
const tagChipOptionalTarget: Run[] = [
  {
    ph: {
      id: "2",
      type: "jsx:var",
      subType: "string",
      data: "{label}",
      equiv: "label",
    },
  },
];

// A block with a run carrying two discriminators — the wire decoder must
// reject it (validated structurally only when assembled in memory).
const malformedBlock = {
  id: "bad",
  hash: "x",
  translatable: true,
  type: "jsx:element",
  editions: {
    "": { runs: [{ text: "a", ph: { id: "1", type: "jsx:var", data: "{x}", equiv: "x" } }] },
  },
  placeholders: [],
  properties: {
    file: "x",
    line: 1,
    component: "X",
    jsxPath: "X",
    element: "p",
  },
};

// An unclosed paired code (pcOpen with no pcClose).
const unclosedBlock: Block = {
  id: "unclosed",
  hash: "x",
  translatable: true,
  type: "jsx:element",
  editions: sourceEditions([
    {
      pcOpen: {
        id: "1",
        type: "jsx:element",
        subType: "b",
        data: "<b>",
        equiv: "b",
      },
    },
    { text: "bold" },
  ]),
  placeholders: [{ name: "b", kind: "element", sourceExpr: "<b>" }],
  properties: {
    file: "x",
    line: 1,
    component: "X",
    jsxPath: "X",
    element: "p",
  },
};
const unmatchedCloseBlock: Block = {
  id: "unmatched",
  hash: "x",
  translatable: true,
  type: "jsx:element",
  editions: sourceEditions([
    { pcClose: { id: "1", type: "jsx:element", subType: "b", data: "</b>" } },
  ]),
  placeholders: [],
  properties: {
    file: "x",
    line: 1,
    component: "X",
    jsxPath: "X",
    element: "p",
  },
};
const unknownPlaceholderBlock: Block = {
  id: "unknown-ph",
  hash: "x",
  translatable: true,
  type: "jsx:element",
  editions: sourceEditions([
    { ph: { id: "1", type: "jsx:var", data: "{x}", equiv: "undeclared" } },
  ]),
  placeholders: [],
  properties: {
    file: "x",
    line: 1,
    component: "X",
    jsxPath: "X",
    element: "p",
  },
};

function badEnvelope(mutate: (f: File) => void): string {
  const clone = JSON.parse(kbfText(kbfSampleById("files-heading").file)) as File;
  mutate(clone);
  return kbfText(clone);
}

export const CASES: ConfCase[] = [
  // ── Serialization (deterministic byte parity) ──
  {
    id: "ser-full",
    name: "Round-trip the complete document",
    description: "Decode → re-marshal; both engines emit identical canonical bytes.",
    category: "serialization",
    runGo: async (rt) =>
      (await rt.kbf({ op: "roundtrip", kbf: kbfText(fullFile) })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(fullFile)),
  },
  {
    id: "ser-plural",
    name: "Round-trip a plural block",
    description: "Plural form keys serialize in the same (sorted) order in both engines.",
    category: "serialization",
    runGo: async (rt) =>
      (await rt.kbf({ op: "roundtrip", kbf: kbfText(pluralFile) })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(pluralFile)),
  },
  {
    id: "ser-select",
    name: "Round-trip a select block",
    description: "Select case keys serialize identically across implementations.",
    category: "serialization",
    runGo: async (rt) =>
      (await rt.kbf({ op: "roundtrip", kbf: kbfText(selectFile) })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(selectFile)),
  },
  {
    id: "ser-sub",
    name: "Round-trip a subblock reference",
    description: "A document with a sub run and its referenced block round-trips byte-identically.",
    category: "serialization",
    runGo: async (rt) =>
      (await rt.kbf({ op: "roundtrip", kbf: kbfText(subFile) })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(subFile)),
  },
  {
    id: "ser-editions",
    name: "Round-trip a block's editions",
    description:
      "A translation and a channel edition, with status, origin and derivation, serialize identically in both engines.",
    category: "serialization",
    runGo: async (rt) =>
      (await rt.kbf({ op: "roundtrip", kbf: kbfText(editionsFile) })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(editionsFile)),
  },
  {
    id: "ser-schema1",
    name: "Read a schema 1.0 file as editions",
    description:
      "A file whose blocks carry source beside targets keyed by locale reads as editions and is written in the current schema, byte-identically in both engines.",
    category: "serialization",
    runGo: async (rt) => (await rt.kbf({ op: "roundtrip", kbf: SCHEMA1_KBF })).sha256 as string,
    runTs: () => sha256Hex(marshalFile(parseFile(SCHEMA1_KBF))),
  },

  // ── Preview (Level-1 HTML parity) ──
  {
    id: "prev-files",
    name: "Render files-heading to HTML",
    description: "Paired code + variable render to the same <kat-block> HTML.",
    category: "preview",
    runGo: async (rt) => (await rt.kbf({ op: "renderHtml", block: filesHeading })).html as string,
    runTs: () => renderBlockHtml(filesHeading),
  },
  {
    id: "prev-tag",
    name: "Render tag-chip to HTML",
    description: "Conditional jsx:node placeholders render identically.",
    category: "preview",
    runGo: async (rt) => (await rt.kbf({ op: "renderHtml", block: tagChip })).html as string,
    runTs: () => renderBlockHtml(tagChip),
  },
  {
    id: "prev-plural",
    name: "Render a plural block to HTML",
    description: "Plural forms render in the same order with the same labels.",
    category: "preview",
    runGo: async (rt) => (await rt.kbf({ op: "renderHtml", block: shoppingCart })).html as string,
    runTs: () => renderBlockHtml(shoppingCart),
  },
  {
    id: "prev-select",
    name: "Render a select block to HTML",
    description: "Select cases render identically (other sorts last).",
    category: "preview",
    runGo: async (rt) =>
      (await rt.kbf({ op: "renderHtml", block: likeNotification })).html as string,
    runTs: () => renderBlockHtml(likeNotification),
  },
  {
    id: "prev-sub",
    name: "Render a sub run to HTML",
    description: "A subblock reference renders to the same neokapi-sub span.",
    category: "preview",
    runGo: async (rt) => (await rt.kbf({ op: "renderHtml", block: emailBody })).html as string,
    runTs: () => renderBlockHtml(emailBody),
  },

  // ── Anchor resolution ──
  {
    id: "anc-block",
    name: "Resolve a block anchor",
    description: "A block-kind anchor resolves to the whole block.",
    category: "anchor",
    expected: "ok:block",
    runGo: (rt) => goAnchor(rt, filesHeading, { kind: "block" }),
    runTs: () => tsAnchor(filesHeading, { kind: "block" }),
  },
  {
    id: "anc-run",
    name: "Resolve a run anchor",
    description: "A run anchor resolves to the run at the path with the matching id.",
    category: "anchor",
    expected: "ok:run:2",
    runGo: (rt) => goAnchor(rt, tagChip, { kind: "run", path: [2], runId: "2" }),
    runTs: () => tsAnchor(tagChip, { kind: "run", path: [2], runId: "2" }),
  },
  {
    id: "anc-range",
    name: "Resolve a range anchor",
    description: "A span within one text run resolves to the characters it covers.",
    category: "anchor",
    expected: "ok:range:matched",
    runGo: (rt) =>
      goAnchor(rt, filesHeading, {
        kind: "range",
        path: [],
        start: { run: 4, offset: 1 },
        end: { run: 4, offset: 8 },
      }),
    runTs: () =>
      tsAnchor(filesHeading, {
        kind: "range",
        path: [],
        start: { run: 4, offset: 1 },
        end: { run: 4, offset: 8 },
      }),
  },
  {
    id: "anc-form",
    name: "Resolve a form anchor",
    description: "A plural-form anchor resolves to the runs of that form.",
    category: "anchor",
    expected: "ok:form:1",
    runGo: (rt) => goAnchor(rt, shoppingCart, { kind: "form", path: [0], key: "one" }),
    runTs: () => tsAnchor(shoppingCart, { kind: "form", path: [0], key: "one" }),
  },
  {
    id: "anc-runid",
    name: "Detect a stale run id",
    description: "A run anchor whose recorded id no longer matches fails as run-id-mismatch.",
    category: "anchor",
    expected: "fail:run-id-mismatch",
    runGo: (rt) => goAnchor(rt, tagChip, { kind: "run", path: [2], runId: "99" }),
    runTs: () => tsAnchor(tagChip, { kind: "run", path: [2], runId: "99" }),
  },
  {
    id: "anc-oob",
    name: "Detect an out-of-bounds path",
    description: "A path step past the end of the runs fails as path-out-of-bounds.",
    category: "anchor",
    expected: "fail:path-out-of-bounds",
    runGo: (rt) => goAnchor(rt, filesHeading, { kind: "run", path: [99], runId: "1" }),
    runTs: () => tsAnchor(filesHeading, { kind: "run", path: [99], runId: "1" }),
  },
  {
    id: "anc-block-nf",
    name: "Detect a block mismatch",
    description: "A record naming a different block fails as block-not-found.",
    category: "anchor",
    expected: "fail:block-not-found",
    runGo: (rt) => goValidateAnnotation(rt, filesHeading, blockMismatchAnnotation),
    runTs: () => tsValidateAnnotation(filesHeading, blockMismatchAnnotation),
  },
  {
    id: "anc-form-nf",
    name: "Detect a missing plural form",
    description: "A form anchor for a non-existent form fails as form-not-found.",
    category: "anchor",
    expected: "fail:form-not-found",
    runGo: (rt) => goAnchor(rt, shoppingCart, { kind: "form", path: [0], key: "many" }),
    runTs: () => tsAnchor(shoppingCart, { kind: "form", path: [0], key: "many" }),
  },

  // ── Target validation (required-placeholder preservation) ──
  {
    id: "tgt-valid",
    name: "Accept a faithful target",
    description: "A target preserving every required placeholder is valid in both engines.",
    category: "target",
    expected: "valid",
    runGo: (rt) => goValidateTarget(rt, filesHeading, filesHeadingValidTarget),
    runTs: () => tsValidateTarget(filesHeading, filesHeadingValidTarget),
  },
  {
    id: "tgt-missing",
    name: "Flag a dropped required placeholder",
    description: "Dropping a required placeholder is missing-placeholder in both engines.",
    category: "target",
    expected: "missing-placeholder",
    runGo: (rt) => goValidateTarget(rt, filesHeading, filesHeadingMissingTarget),
    runTs: () => tsValidateTarget(filesHeading, filesHeadingMissingTarget),
  },
  {
    id: "tgt-optional",
    name: "Allow dropping optional placeholders",
    description: "Optional jsx:node placeholders may be dropped, and stay valid in both engines.",
    category: "target",
    expected: "valid",
    runGo: (rt) => goValidateTarget(rt, tagChip, tagChipOptionalTarget),
    runTs: () => tsValidateTarget(tagChip, tagChipOptionalTarget),
  },
  {
    id: "tgt-extra",
    name: "Flag an invented placeholder",
    description:
      "The canonical Go engine also flags a placeholder the source never declared (extra-placeholder); the TypeScript mirror checks only required-placeholder preservation.",
    category: "target",
    expected: "extra-placeholder",
    runGo: (rt) => goValidateTarget(rt, filesHeading, filesHeadingExtraTarget),
    // No runTs — the mirror does not implement the extra-placeholder check.
  },

  // ── Structure & envelope (canonical Go engine) ──
  {
    id: "str-valid",
    name: "Accept a well-formed block",
    description: "A balanced block with declared placeholders validates clean.",
    category: "structure",
    expected: "valid",
    runGo: (rt) => goValidateBlock(rt, filesHeading),
  },
  {
    id: "str-unclosed",
    name: "Flag an unclosed paired code",
    description: "A pcOpen with no matching pcClose is unclosed-paired-code.",
    category: "structure",
    expected: "unclosed-paired-code",
    runGo: (rt) => goValidateBlock(rt, unclosedBlock),
  },
  {
    id: "str-unmatched",
    name: "Flag an unmatched close code",
    description: "A pcClose with no matching pcOpen is unmatched-close-code.",
    category: "structure",
    expected: "unmatched-close-code",
    runGo: (rt) => goValidateBlock(rt, unmatchedCloseBlock),
  },
  {
    id: "str-unknown-ph",
    name: "Flag an undeclared placeholder",
    description: "A run referencing a placeholder absent from the list is unknown-placeholder.",
    category: "structure",
    expected: "unknown-placeholder",
    runGo: (rt) => goValidateBlock(rt, unknownPlaceholderBlock),
  },
  {
    id: "str-malformed",
    name: "Reject a malformed run on the wire",
    description: "A run object with two discriminators is rejected by the decoder.",
    category: "structure",
    expected: "decode-rejected",
    runGo: (rt) => goValidateBlock(rt, malformedBlock),
  },
  {
    id: "env-kind",
    name: "Reject an unknown envelope kind",
    description: "A file whose kind is not kapi-bundle is rejected.",
    category: "structure",
    expected: "rejected",
    runGo: (rt) =>
      goAccepts(
        rt,
        badEnvelope((f) => ((f as { kind: string }).kind = "something-else")),
      ),
  },
  {
    id: "env-major",
    name: "Reject an unknown major version",
    description: "A file with an unrecognized major schemaVersion is rejected.",
    category: "structure",
    expected: "rejected",
    runGo: (rt) =>
      goAccepts(
        rt,
        badEnvelope((f) => ((f as { schemaVersion: string }).schemaVersion = "3.0")),
      ),
    runTs: () =>
      tsAccepts(badEnvelope((f) => ((f as { schemaVersion: string }).schemaVersion = "3.0"))),
  },
  {
    id: "env-schema1",
    name: "Accept a schema 1.0 file",
    description: "A file in the first schema is read, not refused.",
    category: "structure",
    expected: "accepted",
    runGo: (rt) => goAccepts(rt, SCHEMA1_KBF),
    runTs: () => tsAccepts(SCHEMA1_KBF),
  },
];
