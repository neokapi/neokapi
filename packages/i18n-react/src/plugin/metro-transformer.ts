/**
 * The Babel transformer `withNeokapi` installs in a Metro config.
 *
 * Metro calls `transform` once per file, in a worker. A file of the
 * application's own (below the project root, outside node_modules) is
 * rewritten by the same transform the Vite and webpack adapters run, in
 * runtime mode: every JSX or TSX file, and a `.ts` or `.js` file that imports
 * `t` from the runtime. Then the transformer the config named before compiles
 * the result. Every other file goes to that transformer untouched.
 *
 * Metro keys its cache by `getCacheKey`, so the key covers the settings and
 * this package's own compiled sources: a changed option or a rebuilt
 * transform re-transforms every file rather than serving the previous output.
 */

import { createHash } from "node:crypto";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, isAbsolute, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

import { METRO_SETTINGS_ENV, type MetroSettings } from "./metro.ts";
import { transform as rewrite } from "./transform.ts";

/** The arguments Metro passes a Babel transformer, narrowed to what is read. */
export interface BabelTransformerArgs {
  filename: string;
  src: string;
  options: { projectRoot: string; [key: string]: unknown };
  [key: string]: unknown;
}

interface BabelTransformer {
  transform(args: BabelTransformerArgs): unknown;
  getCacheKey?(options: unknown): string;
}

const require = createRequire(import.meta.url);

function settings(): MetroSettings {
  const raw = process.env[METRO_SETTINGS_ENV];
  if (!raw) {
    throw new Error(
      `@neokapi/i18n-react/metro: ${METRO_SETTINGS_ENV} is not set. Install the ` +
        "transformer with withNeokapi(config) in metro.config.js rather than naming it directly.",
    );
  }
  return JSON.parse(raw) as MetroSettings;
}

let upstreamCache: { path: string; transformer: BabelTransformer } | null = null;

function upstream(path: string): BabelTransformer {
  if (upstreamCache?.path === path) return upstreamCache.transformer;
  const mod = require(path) as BabelTransformer & { default?: BabelTransformer };
  const transformer = mod.default && !mod.transform ? mod.default : mod;
  upstreamCache = { path, transformer };
  return transformer;
}

/** The module a `t()` call has to be imported from for the transform to rewrite it. */
const RUNTIME_MODULE = "@neokapi/i18n-react/runtime";

/**
 * Whether a file is the application's own source to rewrite. Metro passes
 * `filename` relative to the project root; a workspace package linked from
 * source sits outside it and is left to its own surface's catalog.
 *
 * A JSX or TSX file is always rewritten, since its JSX text is. A `.ts` or
 * `.js` file holds no JSX, so the only thing to rewrite in one is a `t()` call,
 * and the transform rewrites only calls bound to the runtime: a file that does
 * not name the runtime is passed on without being parsed. A declaration file
 * holds no code.
 */
export function rewritesFile(filename: string, projectRoot: string, src?: string): boolean {
  if (/\.d\.[cm]?ts$/.test(filename)) return false;
  if (!/\.[cm]?[jt]sx?$/.test(filename)) return false;
  if (!filename.endsWith("x") && !src?.includes(RUNTIME_MODULE)) return false;
  const rel = isAbsolute(filename) ? relative(projectRoot, filename) : filename;
  if (rel.startsWith("..") || isAbsolute(rel)) return false;
  return !rel.split(/[\\/]/).includes("node_modules");
}

export async function transform(args: BabelTransformerArgs): Promise<unknown> {
  const { upstream: upstreamPath, projectRoot, options } = settings();
  let src = args.src;
  if (rewritesFile(args.filename, projectRoot, src)) {
    const abs = isAbsolute(args.filename) ? args.filename : join(projectRoot, args.filename);
    const result = rewrite(src, abs, { ...options, mode: "runtime", projectRoot });
    if (result) src = result.code;
  }
  return upstream(upstreamPath).transform({ ...args, src });
}

let ownKey: string | null = null;

/** A digest of this package's compiled plugin and extract sources. */
function ownSourcesKey(): string {
  if (ownKey) return ownKey;
  const hash = createHash("sha1");
  const root = dirname(dirname(fileURLToPath(import.meta.url)));
  for (const dir of ["plugin", "extract"]) {
    const files = listFiles(join(root, dir)).sort();
    for (const file of files) {
      hash.update(file.slice(root.length));
      hash.update(readFileSync(file));
    }
  }
  ownKey = hash.digest("hex");
  return ownKey;
}

function listFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return listFiles(path);
    return /\.[jt]sx?$/.test(name) && !name.endsWith(".map") ? [path] : [];
  });
}

export function getCacheKey(options: unknown): string {
  const raw = process.env[METRO_SETTINGS_ENV] ?? "";
  const s = raw ? (JSON.parse(raw) as MetroSettings) : null;
  const upstreamKey = s ? (upstream(s.upstream).getCacheKey?.(options) ?? "") : "";
  return [upstreamKey, raw, ownSourcesKey()].join("$");
}
