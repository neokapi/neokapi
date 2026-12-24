#!/usr/bin/env node
// Headless parity smoke for the KBF wasm endpoint: boots kapi-cli.wasm in Node,
// then for the core spec operations compares the canonical Go engine (via the
// `kbf` endpoint) against the TypeScript mirror (@neokapi/kapi-format imported
// from source), and runs the conformance cases of kbf-cases.ts.
// Run: node --experimental-strip-types scripts/verify-snippets/kbf-smoke.ts
import { readFileSync } from "node:fs";
import { resolve as pathResolve, join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { runInThisContext } from "node:vm";
import { createHash } from "node:crypto";
import { createMemFS } from "./memfs.ts";
import { installSQLiteBridge, loadSQLite } from "../../packages/engine/src/sqlite.ts";
// Relative source imports (not the bare specifier) so --experimental-strip-types
// doesn't have to process the package under node_modules.
import {
  SchemaVersion,
  SchemaVersionV1,
  marshalFile,
  parseFile,
  sourceEditions,
  sourceRuns,
} from "../../packages/kapi-format/src/index.ts";
import type { Block, File } from "../../packages/kapi-format/src/block.ts";
import { CASES } from "./kbf-cases.ts";

const __dirname = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = pathResolve(__dirname, "../..");
const wasmDir = join(REPO_ROOT, "web/static/wasm");

const dec = new TextDecoder();
const mem = createMemFS({
  onStdout: (c: Uint8Array) => process.stderr.write(dec.decode(c)),
  onStderr: (c: Uint8Array) => process.stderr.write(dec.decode(c)),
});
(globalThis as any).fs = mem.fs;
(globalThis as any).process = Object.assign({}, process, mem.process, { env: process.env });

runInThisContext(readFileSync(join(wasmDir, "wasm_exec.js"), "utf8"));
// The engine's stores run on SQLite through the bridge @neokapi/engine
// installs on a page before Go starts.
installSQLiteBridge(await loadSQLite());
const Go = (globalThis as any).Go;
const go = new Go();
go.env = { CLICOLOR_FORCE: "0" };
const ready = new Promise<void>((res) => ((globalThis as any).__kapiCliReady = res));
const { instance } = await WebAssembly.instantiate(
  readFileSync(join(wasmDir, "kapi-cli.wasm")),
  go.importObject,
);
void go.run(instance);
await ready;

const kbf = (req: unknown): any => JSON.parse((globalThis as any).kbf(JSON.stringify(req)) as string);
const sha = (b: Uint8Array): string => createHash("sha256").update(b).digest("hex");

let failures = 0;
const ok = (label: string, cond: boolean, detail = "") => {
  console.log(`${cond ? "✓" : "✗"} ${label}${detail ? "  " + detail : ""}`);
  if (!cond) failures++;
};

// ── fixtures ──────────────────────────────────────────────────────────────
const filesHeading: Block = {
  id: "files-heading",
  hash: "2xykvb",
  translatable: true,
  type: "jsx:element",
  editions: sourceEditions([
    { text: "Files " },
    { pcOpen: { id: "1", type: "jsx:element", subType: "span", data: '<span className="muted">', equiv: "muted", disp: "span" } },
    { text: "(" },
    { ph: { id: "2", type: "jsx:var", subType: "number", data: "{count}", equiv: "count", disp: "count" } },
    { text: " matched)" },
    { pcClose: { id: "1", type: "jsx:element", subType: "span", data: "</span>", equiv: "muted" } },
  ]),
  placeholders: [
    { name: "muted", kind: "element", jsType: "ReactNode", sourceExpr: '<span className="muted">...</span>' },
    { name: "count", kind: "variable", jsType: "number", sourceExpr: "count" },
  ],
  properties: { file: "src/FilesHeading.tsx", line: 4, component: "FilesHeading", jsxPath: "FilesHeading > h2", element: "h2" },
};
const shoppingCart: Block = {
  id: "shopping-cart-plural",
  hash: "9QpZ11",
  translatable: true,
  type: "jsx:element",
  editions: sourceEditions([
    {
      plural: {
        pivot: "count",
        forms: {
          one: [{ text: "1 item in your cart" }],
          other: [
            { ph: { id: "1", type: "jsx:var", subType: "number", data: "{count}", equiv: "count", disp: "count" } },
            { text: " items in your cart" },
          ],
          zero: [{ text: "Your cart is empty" }],
        },
      },
    },
  ]),
  placeholders: [{ name: "count", kind: "icu-pivot", jsType: "number", sourceExpr: "items" }],
  properties: { file: "src/ShoppingCart.tsx", line: 4, component: "ShoppingCart", jsxPath: "ShoppingCart > p > Plural", element: "Plural" },
};
const file: File = {
  schemaVersion: SchemaVersion,
  kind: "kapi-bundle",
  created: "2026-04-15T10:00:00Z",
  generator: { id: "@neokapi/kapi-format-examples", version: "0.0.1", capabilities: ["extract", "preview"] },
  project: { id: "neokapi-kapi-format-examples", sourceLocale: "en" },
  documents: [{ id: "examples", documentType: "jsx", path: "examples/all.tsx", blocks: [filesHeading, shoppingCart] }],
};

// ── 1. Serialization parity (Go sha == TS sha) ─────────────────────────────
const goRound = kbf({ op: "roundtrip", kbf: `${JSON.stringify(file, null, 2)}\n` });
ok("roundtrip ok", goRound.ok === true, goRound.error ?? "");
const tsSha = sha(marshalFile(file));
ok("Go canonical sha == TS canonical sha", goRound.sha256 === tsSha, `go=${String(goRound.sha256).slice(0, 12)} ts=${tsSha.slice(0, 12)}`);

// Edge cases where the two engines can diverge:
// an empty placeholders array (must serialize as `[]`, not be omitted) and a
// multi-key preview.sampleValues (keys must sort to match Go map ordering),
// plus a sub run.
const edge: File = {
  schemaVersion: SchemaVersion,
  kind: "kapi-bundle",
  generator: { id: "edge", version: "1" },
  project: { id: "edge", sourceLocale: "en" },
  documents: [
    {
      id: "d",
      documentType: "jsx",
      path: "edge.tsx",
      blocks: [
        {
          id: "outer",
          hash: "h",
          translatable: true,
          type: "jsx:element",
          editions: sourceEditions([{ text: "Hi " }, { sub: { id: "1", ref: "inner", equiv: "cta" } }]),
          placeholders: [{ name: "cta", kind: "node", sourceExpr: "<X/>" }],
          properties: { file: "edge.tsx", line: 1, component: "E", jsxPath: "p", element: "p" },
          preview: { storyId: "e--default", sampleValues: { label: "react", index: 3, deletable: true } },
        },
        {
          id: "inner",
          hash: "h2",
          translatable: true,
          type: "jsx:element",
          editions: sourceEditions([{ text: "Confirm" }]),
          placeholders: [],
          properties: { file: "edge.tsx", line: 2, component: "E", jsxPath: "a", element: "a" },
        },
      ],
    },
  ],
};
const goEdge = kbf({ op: "roundtrip", kbf: `${JSON.stringify(edge, null, 2)}\n` });
ok("edge roundtrip ok", goEdge.ok === true, goEdge.error ?? "");
const tsEdge = sha(marshalFile(edge));
ok("Go sha == TS sha (empty placeholders + sampleValues order + sub)", goEdge.sha256 === tsEdge, `go=${String(goEdge.sha256).slice(0, 12)} ts=${tsEdge.slice(0, 12)}`);

// Every edition kind with what it records: a translation with status, origin,
// score and derivation, a channel edition, and a translation filed under no
// language.
const editions: File = {
  ...file,
  documents: [
    {
      id: "examples",
      documentType: "jsx",
      path: "examples/all.tsx",
      blocks: [
        {
          ...filesHeading,
          editions: {
            ...filesHeading.editions,
            fr: {
              runs: [{ text: "Fichiers trouvés" }],
              status: "translated",
              origin: { kind: "ai", engine: "claude", context_fingerprint: "cfp-1" },
              score: 0.75,
              derived: { from: "", rev: "r:0123456789abcdef" },
            },
            "en;channel=short": { runs: [{ text: "Files" }], derived: { from: "", rev: "r:0123456789abcdef" } },
          },
          unlabelled: { runs: [{ text: "EMPTYLOC" }], origin: { kind: "human" } },
        },
      ],
    },
  ],
};
const goEditions = kbf({ op: "roundtrip", kbf: `${JSON.stringify(editions, null, 2)}\n` });
ok("editions roundtrip ok", goEditions.ok === true, goEditions.error ?? "");
const tsEditions = sha(marshalFile(editions));
ok("Go sha == TS sha (editions with status, origin, score, derived; unlabelled)", goEditions.sha256 === tsEditions, `go=${String(goEditions.sha256).slice(0, 12)} ts=${tsEditions.slice(0, 12)}`);

// A file in schema 1.0: both engines read it as editions and write the same
// current-schema bytes.
const schema1 = `${JSON.stringify(
  {
    schemaVersion: SchemaVersionV1,
    kind: "kapi-bundle",
    generator: file.generator,
    project: file.project,
    documents: [
      {
        id: "examples",
        documentType: "jsx",
        path: "examples/all.tsx",
        blocks: [
          {
            id: filesHeading.id,
            hash: filesHeading.hash,
            translatable: true,
            type: filesHeading.type,
            source: sourceRuns(filesHeading),
            targets: { fr: [{ text: "Fichiers trouvés" }], "": [{ text: "EMPTYLOC" }] },
            targetOrigins: { fr: { kind: "ai" }, de: { kind: "mt" } },
            placeholders: filesHeading.placeholders,
            properties: filesHeading.properties,
          },
        ],
      },
    ],
  },
  null,
  2,
)}\n`;
const goSchema1 = kbf({ op: "roundtrip", kbf: schema1 });
ok("schema 1.0 roundtrip ok", goSchema1.ok === true, goSchema1.error ?? "");
const tsSchema1 = marshalFile(parseFile(schema1));
ok("Go sha == TS sha (schema 1.0 read as editions)", goSchema1.sha256 === sha(tsSchema1), `go=${String(goSchema1.sha256).slice(0, 12)} ts=${sha(tsSchema1).slice(0, 12)}`);
ok("schema 1.0 is written as schema 2.0", dec.decode(tsSchema1).includes(`"schemaVersion": "${SchemaVersion}"`) && !dec.decode(tsSchema1).includes('"targets"'));

// ── 2. The conformance cases ───────────────────────────────────────────────
// Preview, anchor resolution, target validation, structure and the envelope,
// with the serialization of every fixture shape.
const engine = { kbf: async (req: unknown) => kbf(req) };
for (const c of CASES) {
  const goValue = await c.runGo(engine);
  const tsValue = c.runTs ? await c.runTs() : null;
  const want = c.expected ?? tsValue;
  const holds = want !== null && goValue === want && (tsValue === null || tsValue === want);
  ok(`${c.category}: ${c.name}`, holds, holds ? "" : `go=${goValue} ts=${tsValue ?? "n/a"} want=${want}`);
}

console.log(failures === 0 ? "\nALL KBF PARITY CHECKS PASSED" : `\n${failures} KBF CHECK(S) FAILED`);
process.exit(failures === 0 ? 0 : 1);
