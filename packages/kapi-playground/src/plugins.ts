// Plugin manager — the single source of truth for "what is loaded in this
// browser tab", shared by the navbar status widget and every lab.
//
// It mirrors how kapi models plugins on desktop/CLI: a small registry of plugin
// descriptors plus live per-plugin state (idle → downloading → ready), with the
// wasm engine itself tracked as the core. Labs request a plugin on demand
// (ensure), the widget renders the same state, and a download triggered from
// either surface lights up both — there is exactly one store.
//
// This module stays SSR-clean and bundle-light: it has NO static import of a
// heavy bridge or of the wasm runtime. Everything that pulls onnxruntime-web /
// transformers.js / ffmpeg / the wasm boot path is loaded via dynamic import()
// the first time a plugin (or the engine) is actually ensured. So importing the
// manager (e.g. into the navbar) costs nothing until the user acts.

import { useSyncExternalStore } from "react";
import type { StorageInfo } from "@neokapi/engine/storage";

// The words for EngineState.storage, for a surface that does not load the runtime.
export { describeStorage } from "@neokapi/engine/storage";

// ---------------------------------------------------------------------------
// Model
// ---------------------------------------------------------------------------

export type PluginId = "okapi-bridge" | "pdfium" | "sat" | "vision" | "asr" | "av" | "bowrain";

/** Lifecycle of the shared wasm engine (drives the widget's top status dot). */
export type EnginePhase = "idle" | "booting" | "ready" | "error";

/**
 * Lifecycle of a single plugin. `unavailable` = not runnable in a browser;
 * `cached` = the model bytes are already in the browser cache from a previous
 * session (shown as downloaded; a later ensure loads them from cache instantly).
 */
export type PluginPhase = "unavailable" | "idle" | "cached" | "downloading" | "ready" | "error";

/** Download/progress, byte-accurate when known (loaded/total) or fractional. */
export interface Progress {
  loaded?: number;
  total?: number;
  /** 0..1 when bytes are unknown but the bridge reports a fraction. */
  frac?: number;
}

export interface EngineState {
  phase: EnginePhase;
  progress?: Progress;
  error?: string;
  /** Where the engine keeps its workspace, once it is ready. */
  storage?: StorageInfo;
}

export interface PluginState {
  phase: PluginPhase;
  progress?: Progress;
  error?: string;
}

/**
 * Lifecycle of a single on-device LLM model. No `unavailable` — every listed
 * model runs in the browser (WebGPU via WebLLM, or a transformers.js fallback).
 */
export type ModelPhase = "idle" | "cached" | "downloading" | "ready" | "error";

export interface ModelState {
  phase: ModelPhase;
  progress?: Progress;
  error?: string;
}

export interface LabState {
  engine: EngineState;
  plugins: Record<PluginId, PluginState>;
  models: Record<string, ModelState>;
}

export interface PluginDescriptor {
  id: PluginId;
  /** Short id-style label shown in the panel (e.g. "sat", "okapi-bridge"). */
  label: string;
  /** One-line human description (e.g. "Local LLM with Gemma 4"). */
  description: string;
  /** Approximate download size in bytes, for the panel; omit when trivial. */
  sizeBytes?: number;
  /**
   * False for plugins that cannot run in a browser at all (the cgo Java bridge,
   * the server-backed collaboration plugin). Rendered greyed/disabled.
   */
  browserSupported: boolean;
  /** True if the plugin's work runs through the wasm engine (so boot it first). */
  needsEngine: boolean;
}

// Registry. Order matches the desktop/CLI plugin list and the widget sketch.
export const PLUGIN_DESCRIPTORS: PluginDescriptor[] = [
  {
    id: "okapi-bridge",
    label: "okapi-bridge",
    description: "Okapi Java bridge",
    browserSupported: false, // cgo + JVM — native only
    needsEngine: true,
  },
  {
    id: "pdfium",
    label: "pdfium",
    description: "PDF format plugin",
    sizeBytes: 4_600_000,
    browserSupported: true,
    needsEngine: true,
  },
  {
    id: "sat",
    label: "sat",
    description: 'SaT "Segment any Text" ML model',
    sizeBytes: 428_000_000,
    browserSupported: true,
    needsEngine: false, // segmentation runs directly in JS (onnxruntime-web)
  },
  {
    id: "vision",
    label: "vision",
    description: "Document vision for Kapi — OCR",
    sizeBytes: 21_000_000,
    browserSupported: true,
    needsEngine: false,
  },
  {
    id: "asr",
    label: "asr",
    description: "Speech recognition (ASR) for kapi",
    sizeBytes: 39_000_000,
    browserSupported: true,
    needsEngine: false,
  },
  {
    id: "av",
    label: "av",
    description: "Extract audio and text from video",
    sizeBytes: 32_000_000,
    browserSupported: true,
    needsEngine: false,
  },
  {
    id: "bowrain",
    label: "bowrain",
    description: "Collaboration and governance",
    browserSupported: false, // server-backed; no browser-only mode
    needsEngine: false,
  },
];

const DESCRIPTOR_BY_ID = new Map(PLUGIN_DESCRIPTORS.map((d) => [d.id, d]));

/**
 * ModelDescriptor describes one in-browser local LLM model the lab can download.
 * Mirrors LOCAL_MODELS in localLlmBridge.ts — kept as plain data here so importing
 * the manager (e.g. into the navbar) doesn't pull the heavy WebLLM/transformers
 * bridge until a model is actually ensured. ids match the native `kapi models ollama` /
 * `--model` names, so the web and desktop model lineups read identically.
 */
export interface ModelDescriptor {
  id: string;
  label: string;
  /** Human download size, e.g. "~2.3 GB". */
  size: string;
  /** Browser engine: WebLLM (MLC/WebGPU) or ONNX (transformers.js). */
  engine: "WebLLM" | "ONNX";
  /** The default model (marked in the UI). */
  isDefault?: boolean;
  /** Short note, e.g. "fastest". */
  note?: string;
}

export const MODEL_DESCRIPTORS: ModelDescriptor[] = [
  {
    id: "llama3.2:3b",
    label: "Llama 3.2 3B",
    size: "~2.3 GB",
    engine: "WebLLM",
    isDefault: true,
    note: "reliable inline tags",
  },
  { id: "gemma4:e2b", label: "Gemma 4 E2B", size: "~3 GB", engine: "ONNX", note: "best quality" },
  { id: "qwen3:1.7b", label: "Qwen3 1.7B", size: "~1.4 GB", engine: "WebLLM", note: "fastest" },
];

const MODEL_BY_ID = new Map(MODEL_DESCRIPTORS.map((d) => [d.id, d]));

// ---------------------------------------------------------------------------
// Store
// ---------------------------------------------------------------------------

function initialPlugins(): Record<PluginId, PluginState> {
  const out = {} as Record<PluginId, PluginState>;
  for (const d of PLUGIN_DESCRIPTORS) {
    out[d.id] = { phase: d.browserSupported ? "idle" : "unavailable" };
  }
  return out;
}

function initialModels(): Record<string, ModelState> {
  const out: Record<string, ModelState> = {};
  for (const d of MODEL_DESCRIPTORS) out[d.id] = { phase: "idle" };
  return out;
}

let state: LabState = {
  engine: { phase: "idle" },
  plugins: initialPlugins(),
  models: initialModels(),
};

const listeners = new Set<() => void>();

function emit() {
  // Fresh top-level object so useSyncExternalStore's identity check fires.
  state = { engine: state.engine, plugins: state.plugins, models: state.models };
  for (const fn of listeners) fn();
}

function setEngine(patch: Partial<EngineState>) {
  state.engine = { ...state.engine, ...patch };
  emit();
}

function setPlugin(id: PluginId, patch: Partial<PluginState>) {
  state.plugins = { ...state.plugins, [id]: { ...state.plugins[id], ...patch } };
  emit();
}

function setModel(id: string, patch: Partial<ModelState>) {
  const prev = state.models[id] ?? { phase: "idle" };
  state.models = { ...state.models, [id]: { ...prev, ...patch } };
  emit();
}

/** Subscribe to store changes; returns an unsubscribe. */
export function subscribePlugins(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/** Current snapshot (stable identity until the next change). */
export function getPluginState(): LabState {
  return state;
}

/** Count of supported plugins already downloaded (ready or cached), and total. */
export function pluginCounts(): { ready: number; total: number } {
  let ready = 0;
  let total = 0;
  for (const d of PLUGIN_DESCRIPTORS) {
    if (!d.browserSupported) continue;
    total++;
    const phase = state.plugins[d.id].phase;
    if (phase === "ready" || phase === "cached") ready++;
  }
  return { ready, total };
}

// ---------------------------------------------------------------------------
// Cache probe — reflect previously-downloaded models after a page reload
// ---------------------------------------------------------------------------

// The manager state is per-page-load, but the model bytes persist in the browser
// Cache API across reloads (transformers.js caches under "transformers-cache";
// the SaT bridge under "kapi-sat-v1"). Probe those caches on first mount and mark
// hits as `cached` so the widget shows them as downloaded rather than offering a
// fresh download. A later ensure() still runs, loading from cache near-instantly.
async function cacheHasUrlSubstring(cacheName: string, substr: string): Promise<boolean> {
  try {
    if (typeof caches === "undefined") return false;
    const c = await caches.open(cacheName);
    const keys = await c.keys();
    return keys.some((req) => req.url.includes(substr));
  } catch {
    return false;
  }
}

// anyCacheHasSubstring scans EVERY Cache API cache for a key URL containing
// substr. Model weights are cached under engine-specific names that vary
// (transformers.js → "transformers-cache"; WebLLM names caches after the model),
// so for models we match the model id across all caches rather than guess a name.
async function anyCacheHasSubstring(substr: string): Promise<boolean> {
  try {
    if (typeof caches === "undefined") return false;
    for (const name of await caches.keys()) {
      const c = await caches.open(name);
      const keys = await c.keys();
      if (keys.some((req) => req.url.includes(substr))) return true;
    }
    return false;
  } catch {
    return false;
  }
}

// Repo/path fragments that identify each plugin's cached model, matched against
// the cache keys (robust to the exact cache-key URL format).
const CACHE_PROBES: Partial<Record<PluginId, { cache: string; substr: string }>> = {
  asr: { cache: "transformers-cache", substr: "whisper-tiny" },
  sat: { cache: "kapi-sat-v1", substr: "sat-3l-sm" },
};

// Model id → a cache-key substring that identifies its downloaded weights. The
// gemma (ONNX/transformers) model caches under the HF repo path; the WebLLM
// models cache under their MLC model id. Matched across all caches.
const MODEL_CACHE_PROBES: Record<string, string> = {
  "gemma4:e2b": "gemma-4-E2B",
  "llama3.2:3b": "Llama-3.2-3B-Instruct-q4f16_1-MLC",
  "qwen3:1.7b": "Qwen3-1.7B-q4f16_1-MLC",
};

let probed = false;

/**
 * probePluginCaches checks the browser cache for previously-downloaded plugin
 * AND model weights and marks them `cached`. Idempotent (runs once); only
 * upgrades entries still `idle`, so it never stomps a live download or a
 * freshly-ready one.
 */
export async function probePluginCaches(): Promise<void> {
  if (probed) return;
  probed = true;
  await Promise.all([
    ...(Object.entries(CACHE_PROBES) as Array<[PluginId, { cache: string; substr: string }]>).map(
      async ([id, p]) => {
        const hit = await cacheHasUrlSubstring(p.cache, p.substr);
        if (hit && state.plugins[id].phase === "idle") setPlugin(id, { phase: "cached" });
      },
    ),
    ...Object.entries(MODEL_CACHE_PROBES).map(async ([id, substr]) => {
      const hit = await anyCacheHasSubstring(substr);
      if (hit && state.models[id]?.phase === "idle") setModel(id, { phase: "cached" });
    }),
  ]);
}

// ---------------------------------------------------------------------------
// Asset URLs (injected by the host — same wasmExecUrl/wasmUrl as the runtime)
// ---------------------------------------------------------------------------

export interface PluginAssets {
  wasmExecUrl: string;
  wasmUrl: string;
  /**
   * Base URL for the vision (PP-OCRv5) ONNX models, e.g. same-origin
   * "/models/vision" or a CDN origin. The host must inject this — the default in
   * visionBridge is a GitHub release, which the browser CANNOT fetch (the asset
   * redirects to a no-CORS host), so the widget's vision download would fail.
   */
  visionModelBase?: string;
  /**
   * The key the engine keeps its workspace under in this browser (see
   * `BootOptions.persist`). Pages that serve different engines on one origin,
   * such as a stable and a preview build of a site, give each its own key.
   * Omitted is the engine's default.
   */
  storageKey?: string;
}

let assets: PluginAssets | null = null;

/**
 * configurePlugins injects the host-resolved asset URLs (wasm + model bases).
 * Idempotent and required before bootEngine/ensure. Safe to call from every lab
 * and from the navbar widget; later calls merge (so a lab that knows the vision
 * model base can fill it in even if the widget configured the wasm URLs first).
 */
export function configurePlugins(a: PluginAssets): void {
  // A field a caller leaves out (or undefined) keeps what another set.
  const given = Object.fromEntries(Object.entries(a).filter(([, v]) => v !== undefined));
  assets = { ...assets, ...given } as PluginAssets;
}

// ---------------------------------------------------------------------------
// Engine boot
// ---------------------------------------------------------------------------

let enginePromise: Promise<unknown> | null = null;

/**
 * bootEngine boots (once) the shared kapi wasm engine, reflecting download
 * progress into the store so the widget shows it. Returns the runtime. Throws
 * if the asset URLs were not configured.
 */
export function bootEngine(): Promise<unknown> {
  if (enginePromise) return enginePromise;
  if (!assets) {
    return Promise.reject(new Error("plugin manager not configured (call configurePlugins)"));
  }
  const { wasmExecUrl, wasmUrl } = assets;
  setEngine({ phase: "booting", progress: { loaded: 0 }, error: undefined });
  enginePromise = (async () => {
    const { bootKapiRuntime, onBootProgress } = await import("./runtime");
    const off = onBootProgress((p) => {
      if (p.done) return;
      setEngine({ progress: { loaded: p.loaded, total: p.total ?? undefined } });
    });
    try {
      const rt = await bootKapiRuntime(wasmExecUrl, wasmUrl, {
        persist: assets?.storageKey ?? true,
      });
      setEngine({ phase: "ready", progress: undefined, storage: rt.storage });
      rt.onStorageChange((storage) => setEngine({ storage }));
      return rt;
    } catch (e) {
      setEngine({ phase: "error", error: e instanceof Error ? e.message : String(e) });
      enginePromise = null; // allow retry
      throw e;
    } finally {
      off();
    }
  })();
  return enginePromise;
}

/** True once the engine boot has been started/succeeded. */
export function engineBooted(): boolean {
  return state.engine.phase === "ready";
}

// ---------------------------------------------------------------------------
// Per-plugin ensure adapters
// ---------------------------------------------------------------------------

// Each adapter loads its bridge lazily and reports progress through the store.
// Adapters are keyed by id; missing/native-only ids reject.
const adapters: Partial<Record<PluginId, (report: (p: Progress) => void) => Promise<void>>> = {
  pdfium: async () => {
    if (!assets) throw new Error("pdfium needs configured asset URLs");
    const { installPdfiumBridge } = await import("./pdfiumBridge");
    installPdfiumBridge(assets.wasmUrl.replace(/[^/]*$/, "pdfium.wasm"));
    const pdf = (globalThis as Record<string, unknown>).__kapiPdfium as
      | { ready?: Promise<void> }
      | undefined;
    await pdf?.ready;
  },
  sat: async (report) => {
    const { ensureSat } = await import("./satBridge");
    await ensureSat((frac) => report({ frac }));
  },
  vision: async (report) => {
    const { ensureOCR } = await import("./visionBridge");
    report({ frac: 0 });
    // Use the host-injected base (same-origin / CDN). The bridge's GitHub-release
    // default is unreachable from a browser (no CORS on the redirect target).
    await ensureOCR(assets?.visionModelBase);
    report({ frac: 1 });
  },
  asr: async (report) => {
    const { ensureASRModel } = await import("./asrBridge");
    await ensureASRModel((frac) => report({ frac }));
  },
  av: async (report) => {
    const { ensureAV } = await import("./avBridge");
    await ensureAV((frac) => report({ frac }));
  },
};

// In-flight ensure promises so concurrent callers (a lab + the widget) share one
// download rather than racing two.
const ensuring = new Map<PluginId, Promise<void>>();

/**
 * ensurePlugin downloads + loads a plugin on demand, booting the engine first
 * when the plugin needs it. Idempotent: a plugin already ready resolves
 * immediately; a concurrent call shares the in-flight download. Progress flows
 * into the store. Rejects for browser-unsupported plugins.
 */
export function ensurePlugin(id: PluginId): Promise<void> {
  const d = DESCRIPTOR_BY_ID.get(id);
  if (!d) return Promise.reject(new Error(`unknown plugin: ${id}`));
  if (!d.browserSupported) {
    return Promise.reject(new Error(`${id} is not available in the browser (native/server only)`));
  }
  if (state.plugins[id].phase === "ready") return Promise.resolve();
  const inflight = ensuring.get(id);
  if (inflight) return inflight;

  const run = (async () => {
    setPlugin(id, { phase: "downloading", progress: { frac: 0 }, error: undefined });
    try {
      if (d.needsEngine) await bootEngine();
      const adapter = adapters[id];
      if (!adapter) throw new Error(`no adapter for ${id}`);
      await adapter((p) => setPlugin(id, { progress: p }));
      setPlugin(id, { phase: "ready", progress: undefined });
    } catch (e) {
      // Surface the real failure in the console — the widget only shows "Retry",
      // and a swallowed plugin error is otherwise invisible to debugging.
      console.error(`[kapi plugin: ${id}] download/load failed:`, e);
      setPlugin(id, { phase: "error", error: e instanceof Error ? e.message : String(e) });
      throw e;
    } finally {
      ensuring.delete(id);
    }
  })();
  ensuring.set(id, run);
  return run;
}

// In-flight ensure promises for models, like `ensuring` for plugins.
const ensuringModels = new Map<string, Promise<void>>();

/**
 * ensureModel downloads + loads an in-browser LLM model on demand, reporting
 * progress into the store. It lazy-imports localLlmBridge (so the heavy WebLLM /
 * transformers stack only loads when a model is actually pulled). Idempotent: a
 * ready model resolves immediately; a concurrent call shares the download.
 */
export function ensureModel(id: string): Promise<void> {
  if (!MODEL_BY_ID.has(id)) return Promise.reject(new Error(`unknown model: ${id}`));
  if (state.models[id]?.phase === "ready") return Promise.resolve();
  const inflight = ensuringModels.get(id);
  if (inflight) return inflight;

  const run = (async () => {
    setModel(id, { phase: "downloading", progress: { frac: 0 }, error: undefined });
    try {
      const { ensureLocalLLM } = await import("./localLlmBridge");
      await ensureLocalLLM(id, {
        onProgress: (p) =>
          setModel(id, {
            phase: p.status === "ready" ? "ready" : "downloading",
            progress: { frac: (p.progress ?? 0) / 100 },
          }),
      });
      setModel(id, { phase: "ready", progress: undefined });
    } catch (e) {
      console.error(`[kapi model: ${id}] download/load failed:`, e);
      setModel(id, { phase: "error", error: e instanceof Error ? e.message : String(e) });
      throw e;
    } finally {
      ensuringModels.delete(id);
    }
  })();
  ensuringModels.set(id, run);
  return run;
}

// ---------------------------------------------------------------------------
// React hook
// ---------------------------------------------------------------------------

export interface UsePluginManager {
  state: LabState;
  descriptors: PluginDescriptor[];
  modelDescriptors: ModelDescriptor[];
  counts: { ready: number; total: number };
  ensure: (id: PluginId) => Promise<void>;
  ensureModel: (id: string) => Promise<void>;
  bootEngine: () => Promise<unknown>;
  configure: (a: PluginAssets) => void;
}

const SERVER_SNAPSHOT: LabState = {
  engine: { phase: "idle" },
  plugins: initialPlugins(),
  models: initialModels(),
};

/**
 * usePluginManager subscribes a component to the shared plugin store. The state
 * updates whenever the engine or any plugin changes, from this component or any
 * other surface (a lab or the navbar widget) — one store, many views.
 */
export function usePluginManager(): UsePluginManager {
  const snap = useSyncExternalStore(subscribePlugins, getPluginState, () => SERVER_SNAPSHOT);
  return {
    state: snap,
    descriptors: PLUGIN_DESCRIPTORS,
    modelDescriptors: MODEL_DESCRIPTORS,
    counts: pluginCounts(),
    ensure: ensurePlugin,
    ensureModel,
    bootEngine,
    configure: configurePlugins,
  };
}
