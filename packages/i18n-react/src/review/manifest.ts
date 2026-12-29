/**
 * Static review-manifest builder (Node side).
 *
 * Reads a KBF tree, the source catalog and the files of each language, and
 * produces one JSON manifest keyed by block hash: source text, per-locale
 * targets and translator properties. It is the read-only, deploy-time counterpart to the dev
 * review middleware (`review/store.ts`): the hosted overlay (`review/hosted.ts`)
 * fetches this manifest from the deployed site, so a reviewer can open the live
 * page in context with no dev server. Emitted by `neokapi-i18n compile --review`.
 */

import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { join } from "node:path";

import type { File as KBFFile } from "@neokapi/kapi-format";
import {
  editionRuns,
  flattenRuns,
  isKbfPath,
  parseFile,
  sourceRuns,
  targetKeys,
} from "@neokapi/kapi-format";

/** One block's review data, flattened to display-ready strings. */
export interface ReviewManifestEntry {
  /** Flattened source text. */
  source: string;
  /** edition key → flattened text of that edition (only editions with text). */
  targets: Record<string, string>;
  /** Translator-facing context. */
  properties: {
    file?: string;
    line?: number;
    component?: string;
    element?: string;
    locNote?: string;
  };
}

/** Block hash → review data. Serialized to `review.json`. */
export type ReviewManifest = Record<string, ReviewManifestEntry>;

/**
 * Build a review manifest from one or more `.kbf.json` files or directories.
 * Blocks are merged by hash across inputs, so passing the source catalog and
 * every `i18n-<locale>` directory yields a single entry per block carrying all
 * of its locales' targets.
 */
export function buildReviewManifest(paths: string[]): ReviewManifest {
  const manifest: ReviewManifest = {};
  const files: string[] = [];
  for (const p of paths) {
    if (!existsSync(p)) continue;
    if (statSync(p).isDirectory()) walkFiles(p, files);
    else files.push(p);
  }
  for (const path of files) {
    if (isKbfPath(path)) indexBlocks(path, manifest);
  }
  return manifest;
}

function entryFor(manifest: ReviewManifest, hash: string): ReviewManifestEntry {
  return (manifest[hash] ??= { source: "", targets: {}, properties: {} });
}

function indexBlocks(path: string, manifest: ReviewManifest): void {
  let file: KBFFile;
  try {
    file = parseFile(readFileSync(path, "utf-8"));
  } catch {
    return; // unparseable, or a bundle this build does not read; extract will rewrite it
  }
  for (const doc of file.documents ?? []) {
    for (const block of doc.blocks ?? []) {
      if (!block.hash) continue;
      const e = entryFor(manifest, block.hash);
      if (!e.source) e.source = flattenRuns(sourceRuns(block));
      const p = block.properties;
      if (p && !e.properties.file) {
        e.properties = {
          file: p.file,
          line: p.line,
          component: p.component,
          element: p.element,
          locNote: p.locNote,
        };
      }
      for (const key of targetKeys(block)) {
        const runs = editionRuns(block, key);
        if (runs && runs.length > 0) e.targets[key] = flattenRuns(runs);
      }
    }
  }
}

function walkFiles(dir: string, out: string[]): void {
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, ent.name);
    if (ent.isDirectory()) walkFiles(path, out);
    else if (ent.isFile() && isKbfPath(path)) out.push(path);
  }
}
