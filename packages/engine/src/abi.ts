// The engine ABI — the versioned, feature-detectable contract between the kapi
// WASM binary (kapi/cmd/kapi-wasm-cli) and this package.
//
// The Go side registers every entry point from a single table (`engineExports`
// in main.go) and additionally installs `kapiEngineABI()`, which returns the
// descriptor typed here. Within one `abi` value the contract is strictly
// additive: new functions may appear in `functions`, but existing names,
// signatures, and payload shapes never change or disappear. A wasm build
// without `kapiEngineABI` predates the descriptor and should be treated as
// abi 0 (probe the individual globals instead).
//
// The raw wire shapes below are exactly what the Go entry points return
// (converted JS objects or JSON strings) — the `KapiRuntime` facade in
// runtime.ts is the ergonomic layer on top.

/** Descriptor returned by the engine's `kapiEngineABI()` global. */
export interface EngineABI {
  /** ABI major version. Bumped only on a breaking change to an entry point. */
  abi: number;
  /** The kapi build version (ldflags-stamped; "dev" for source builds). */
  version: string;
  /** Names of the globals registered by this build, for feature detection. */
  functions: string[];
}

/** The newest engine ABI version this package understands. */
export const SUPPORTED_ENGINE_ABI = 1;

/** Wire shape of `kapiPreview(path)` (a converted JS object). */
export interface RawPreviewResponse {
  ok: boolean;
  error?: string;
  format?: string;
  blocks?: { id: string; text: string }[];
  total?: number;
  bytes?: number;
}

/**
 * Wire shape of `labInspect(path)` / `labInspectAnnotated(path, optsJSON?)`.
 * `json` carries the serialized ContentTree; the facade parses it.
 */
export interface RawInspectResponse {
  ok: boolean;
  error?: string;
  format?: string;
  json?: string;
  bytes?: number;
  /** Sent when the options ask for `fix`. */
  writable?: boolean;
  /** Sent when the options ask for `pictures`: DocumentPictures, as JSON. */
  pictures?: string;
}

/** Wire shape of `labPicture(path, id)` (a converted JS object). */
export interface RawPictureResponse {
  ok: boolean;
  /** The media type its bytes say. */
  type?: string;
  data?: Uint8Array;
  error?: string;
  /** The change contract's code of a refusal. */
  code?: string;
}

/** Wire shape of `labSegment(text, engine, locale)` (a converted JS object). */
export interface RawSegmentResponse {
  ok: boolean;
  error?: string;
  engine?: string;
  segments?: { text: string }[];
}

/** One project a workspace export carries the context of. */
export interface WorkspaceProjectExport {
  /** The project's root in the engine's file system. */
  root: string;
  /** The context operations its log holds. */
  operations: number;
}

/** Wire shape of `kapiExportWorkspace()` (a converted JS object). */
export interface RawWorkspaceExport {
  /** The workspace package (`kapi-workspace` .kpz) bytes. */
  data: Uint8Array;
  /** Files it carries. */
  files: number;
  projects: WorkspaceProjectExport[];
  /** Terms stores outside every project it carries. Absent from older engines. */
  termStores?: WorkspaceTermStore[];
  /** Projects whose context could not be read, with the reason. */
  skipped?: { root: string; reason: string }[];
}

/** A terms store outside every project, as a workspace export or import reports it. */
export interface WorkspaceTermStore {
  /** The store's database path in the engine's file system. */
  store: string;
  /** The concepts it holds (export) or the concepts written to it (import). */
  concepts: number;
}

/**
 * Read the engine's ABI descriptor, or null when this wasm build predates
 * `kapiEngineABI` (or no engine has booted on this page yet). For an engine in
 * a Worker, the facade installs the descriptor the Worker reported at boot.
 */
export function engineABI(): EngineABI | null {
  const fn = globalThis.kapiEngineABI;
  if (typeof fn !== "function") return null;
  const raw = fn();
  return {
    abi: raw.abi,
    version: raw.version,
    functions: Array.from(raw.functions ?? []),
  };
}

/**
 * Whether the booted engine registered a global entry point of this name.
 * Uses the ABI descriptor when available and falls back to probing the global
 * directly on pre-ABI builds.
 */
export function hasEngineFunction(name: string): boolean {
  const abi = engineABI();
  if (abi) return abi.functions.includes(name);
  return typeof (globalThis as Record<string, unknown>)[name] === "function";
}
