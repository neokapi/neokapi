import React, { useCallback, useEffect, useImperativeHandle, useRef, useState } from "react";
import { FolderOpen, Maximize2, Minimize2 } from "lucide-react";
import KapiTerminal from "./KapiTerminal";
import type { KapiTerminalHandle } from "./KapiTerminal";
import FilesPanel from "./FilesPanel";
import StorageNotice from "./StorageNotice";
import { isBooted, onBootProgress } from "./runtime";
import type { BootProgress, KapiRuntime } from "./runtime";
// Boot is routed through the shared plugin manager so the navbar status widget
// reflects the embed's engine boot (one engine, many surfaces).
import { configurePlugins, bootEngine } from "./plugins";
import { getFixture } from "./fixtures";
import type { BinaryKapiFile, KapiFile, SessionState } from "./store";

/** Run parameters shared by the initial mount and later imperative opens. */
export interface KapiRunRequest {
  /** Fixture names to ensure exist in the session cwd before the command runs. */
  seed?: string[];
  /** Inline files (dynamic content) to write into the cwd before the command runs. */
  files?: KapiFile[];
  /** Inline binary files (e.g. a sample .docx) to write into the cwd. */
  binaryFiles?: BinaryKapiFile[];
  /** A command to type/run once booted and seeded. */
  cmd?: string;
  /** Additional commands to run in sequence after `cmd`. */
  steps?: string[];
  /**
   * Run `cmd`/`steps` automatically (vs. leaving them staged at the prompt for
   * the reader to execute). Defaults to `false` so nothing runs without an
   * explicit user action.
   */
  autoRun?: boolean;
  /**
   * Boot the wasm engine as soon as the embed mounts. Defaults to `false` so a
   * page that renders <KapiEmbed> directly fetches no wasm on load — the embed
   * shows a Start gate until the reader presses Run. Set `true` when the embed
   * is itself only mounted by an explicit user action (a modal open, a "Run it
   * now" launcher), where mounting is the gate. A warm engine boots immediately
   * regardless (no fetch on a re-open).
   */
  bootOnMount?: boolean;
}

export interface KapiEmbedHandle {
  /** Seed new fixtures and run a command against the warm session. */
  openWith(req: KapiRunRequest): void;
  /** Reset the session: wipe the cwd, reseed, and clear the terminal. */
  reset(seed?: string[]): void;
  /**
   * Capture the reproducible session state: the files currently in the cwd
   * (as inline files, so reader edits and command outputs are preserved) and
   * the commands run so far. Returns null if the runtime is not ready yet.
   */
  snapshot(): SessionState | null;
}

export interface KapiEmbedProps extends KapiRunRequest {
  /** URL of the Go `wasm_exec.js` glue (must be loadable as a <script>). */
  wasmExecUrl: string;
  /**
   * URL of the kapi-cli wasm. The runtime also probes `${wasmUrl}.gz` and
   * inflates it via DecompressionStream when available.
   */
  wasmUrl: string;
  /** The key the engine keeps its workspace under (KapiPlaygroundConfig.storageKey). */
  storageKey?: string;
  /** Show the maximize toggle (the modal supplies its own chrome). */
  showToolbar?: boolean;
  /**
   * Whether the files pane is open to begin with (default true). A host
   * whose width the terminal needs, such as the guided modal, starts it
   * folded; the toolbar's Files control opens it.
   */
  filesDefaultOpen?: boolean;
  /** Render to fill its container (used inside the modal). */
  fill?: boolean;
  ref?: React.Ref<KapiEmbedHandle>;
}

/**
 * Write the named fixtures into the session cwd if they are not already
 * present. Existing files (including ones the reader edited) are preserved —
 * we only fill gaps. Returns the cwd-relative names that now exist.
 */
function ensureSeed(runtime: KapiRuntime, names: string[] | undefined): void {
  if (!names || names.length === 0) return;
  const cwd = runtime.cwd();
  const enc = new TextEncoder();
  for (const name of names) {
    const fx = getFixture(name);
    if (!fx) continue;
    const path = cwd.replace(/\/$/, "") + "/" + fx.name;
    if (!runtime.vol.exists(path)) {
      runtime.vol.writeFile(path, enc.encode(fx.content));
    }
  }
}

/** Format a byte count as a compact MB string for the boot progress readout. */
function fmtMB(bytes: number): string {
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// Max files / bytes we will pack into a shareable ?s= token. A demo session is
// a handful of small files; this cap keeps the URL from ballooning if a command
// emitted something large.
const SNAPSHOT_MAX_FILES = 24;
const SNAPSHOT_MAX_BYTES = 256 * 1024;

/**
 * Collect the files under `dir` (recursively, relative to the session cwd) as
 * inline KapiFiles for a shareable snapshot. Binary-ish files that don't decode
 * as UTF-8 are skipped — the demo fixtures and their outputs are all text.
 */
function collectFiles(runtime: KapiRuntime): KapiFile[] {
  const cwd = runtime.cwd().replace(/\/$/, "");
  const dec = new TextDecoder("utf-8", { fatal: true });
  const out: KapiFile[] = [];
  let bytes = 0;

  const walk = (rel: string) => {
    const abs = rel ? cwd + "/" + rel : cwd;
    let names: string[];
    try {
      names = runtime.vol.readdir(abs);
    } catch {
      return;
    }
    for (const name of names) {
      if (out.length >= SNAPSHOT_MAX_FILES) return;
      const childRel = rel ? rel + "/" + name : name;
      const childAbs = cwd + "/" + childRel;
      if (runtime.vol.isDir(childAbs)) {
        walk(childRel);
        continue;
      }
      try {
        const raw = runtime.vol.readFile(childAbs);
        if (bytes + raw.length > SNAPSHOT_MAX_BYTES) continue;
        const content = dec.decode(raw);
        out.push({ path: childRel, content });
        bytes += raw.length;
      } catch {
        /* skip unreadable / non-UTF-8 files */
      }
    }
  };

  walk("");
  return out;
}

/**
 * Write inline files into the session cwd, filling gaps (never clobbering an
 * existing/edited file). `path` may be relative (resolved against cwd) or
 * absolute.
 */
function ensureFiles(runtime: KapiRuntime, files: KapiFile[] | undefined): void {
  if (!files || files.length === 0) return;
  const cwd = runtime.cwd().replace(/\/$/, "");
  const enc = new TextEncoder();
  for (const f of files) {
    const path = f.path.startsWith("/") ? f.path : cwd + "/" + f.path;
    if (!runtime.vol.exists(path)) {
      // Create parent directories for nested paths (e.g. a restored "out/foo")
      // before writing — writeFile requires the parent dir to exist.
      const slash = path.lastIndexOf("/");
      if (slash > 0) runtime.vol.mkdirp(path.slice(0, slash));
      runtime.vol.writeFile(path, enc.encode(f.content));
    }
  }
}

/**
 * Write inline binary files into the session cwd, filling gaps (never clobbering
 * an existing/edited file). `path` may be relative (resolved against cwd) or
 * absolute.
 */
function ensureBinaryFiles(runtime: KapiRuntime, files: BinaryKapiFile[] | undefined): void {
  if (!files || files.length === 0) return;
  const cwd = runtime.cwd().replace(/\/$/, "");
  for (const f of files) {
    const path = f.path.startsWith("/") ? f.path : cwd + "/" + f.path;
    if (!runtime.vol.exists(path)) {
      const slash = path.lastIndexOf("/");
      if (slash > 0) runtime.vol.mkdirp(path.slice(0, slash));
      runtime.vol.writeFile(path, f.bytes);
    }
  }
}

/**
 * The shared two-pane embed: the xterm terminal beside the files panel, backed
 * by the singleton KapiRuntime. This is the heavy, browser-only payload — it
 * is dynamically imported by the modal and rendered directly on the full-bleed
 * playground page.
 */
export default function KapiEmbed({
  wasmExecUrl,
  wasmUrl,
  storageKey,
  seed,
  files,
  binaryFiles,
  cmd,
  steps,
  autoRun = false,
  bootOnMount = false,
  showToolbar = true,
  fill = false,
  filesDefaultOpen = true,
  ref,
}: KapiEmbedProps): React.ReactElement {
  const [runtime, setRuntime] = useState<KapiRuntime | null>(null);
  // Whether boot has been requested. We boot on mount only when the host opts in
  // (bootOnMount) or the engine is already warm (a re-open pays no fetch); other-
  // wise the embed shows a Start gate and boots on the reader's press.
  const [started, setStarted] = useState<boolean>(() => bootOnMount || isBooted());
  const [error, setError] = useState<string>("");
  const [bootAttempt, setBootAttempt] = useState(0);
  const [refreshKey, setRefreshKey] = useState(0);
  const [maximized, setMaximized] = useState(false);
  const [filesOpen, setFilesOpen] = useState(filesDefaultOpen);
  const termRef = useRef<KapiTerminalHandle>(null);
  const pendingRequest = useRef<KapiRunRequest | null>(null);
  const bump = useCallback(() => setRefreshKey((k) => k + 1), []);
  // Was the runtime already warm when this embed mounted? If so, skip the
  // download copy — there is no fetch on a re-open.
  const wasWarm = useRef(isBooted());
  // Live engine-boot download progress (bytes), so we render a real bar instead
  // of an indeterminate spinner while the engine downloads.
  const [bootProgress, setBootProgress] = useState<BootProgress | null>(null);

  // Drive a run request against a ready terminal: seed fixtures, then type/run
  // the command(s). For autoRun, submit them with a small stagger so each
  // command's output settles; otherwise leave the first at the prompt.
  const drive = useCallback(
    async (rt: KapiRuntime, req: KapiRunRequest) => {
      const h = termRef.current;
      if (!h) return;
      ensureSeed(rt, req.seed);
      ensureFiles(rt, req.files);
      ensureBinaryFiles(rt, req.binaryFiles);
      bump();
      const queue: string[] = [];
      if (req.cmd) queue.push(req.cmd);
      if (req.steps) queue.push(...req.steps);
      if (queue.length === 0) {
        h.focus();
        return;
      }
      if (req.autoRun === false) {
        // Leave the (single) command at the prompt for the reader to run.
        await h.runCommand(queue[0], false);
        return;
      }
      // Run each command in sequence: await so the next one only begins after
      // the previous has finished typing out and executing.
      for (const c of queue) {
        await h.runCommand(c, true);
      }
      h.focus();
    },
    [bump],
  );

  useImperativeHandle(
    ref,
    () => ({
      openWith: (req: KapiRunRequest) => {
        if (runtime) void drive(runtime, req);
        else pendingRequest.current = req;
      },
      reset: (resetSeed?: string[]) => {
        if (!runtime) return;
        // The projects in the directory, their stores and the databases there
        // go with the files, so a reseeded walkthrough starts as a fresh page.
        void runtime
          .reset(runtime.cwd())
          .catch((e: unknown) => console.warn("kapi: reset:", e))
          .finally(() => {
            ensureSeed(runtime, resetSeed);
            bump();
          });
      },
      snapshot: (): SessionState | null => {
        if (!runtime) return null;
        return {
          files: collectFiles(runtime),
          steps: termRef.current?.history() ?? [],
        };
      },
    }),
    [runtime, drive, bump],
  );

  useEffect(() => {
    if (!started) return;
    let cancelled = false;
    // Mirror the shared engine-boot download progress into local state so the
    // loading view can render a determinate bar (bytes received / total).
    const unsubscribe = onBootProgress((p) => {
      if (!cancelled) setBootProgress(p);
    });
    configurePlugins({ wasmExecUrl, wasmUrl, storageKey });
    bootEngine()
      .then((rt) => {
        if (cancelled) return;
        const runtime = rt as KapiRuntime;
        ensureSeed(runtime, seed);
        ensureFiles(runtime, files);
        ensureBinaryFiles(runtime, binaryFiles);
        setRuntime(runtime);
      })
      .catch((e) => {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      });
    return () => {
      cancelled = true;
      unsubscribe();
    };
    // Boot once started; the initial seed is applied above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [started, wasmExecUrl, wasmUrl, storageKey, bootAttempt]);

  // Once the terminal is mounted and the runtime is ready, drive the initial
  // command (the one supplied at mount time).
  useEffect(() => {
    if (!runtime) return;
    const pending = pendingRequest.current;
    pendingRequest.current = null;
    void drive(
      runtime,
      pending ?? {
        cmd,
        steps,
        autoRun,
        seed: undefined,
        files: undefined,
        binaryFiles: undefined,
      },
    );
    // Run the initial command once per (runtime) — seed already applied above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [runtime]);

  if (error) {
    return (
      <div className="kapi-pg-notice">
        <strong>Could not load the kapi CLI.</strong>
        <p>{error}</p>
        <button
          type="button"
          className="kapi-pg-btn"
          onClick={() => {
            setError("");
            setBootProgress(null);
            setBootAttempt((attempt) => attempt + 1);
          }}
        >
          Retry loading
        </button>
      </div>
    );
  }

  // Not yet started: show an explicit Run gate (no wasm fetched on page load).
  if (!runtime && !started) {
    return (
      <div className="kapi-pg-loading">
        <button
          type="button"
          className="kapi-pg-start-btn"
          onClick={() => setStarted(true)}
          aria-label="Run in your browser — start the kapi terminal"
        >
          ▶ Run in your browser
        </button>
        <span className="kapi-pg-loading-sub">
          The engine loads when you press Run. Files stay in this browser session. Download any
          results you want to keep.
        </span>
      </div>
    );
  }

  if (!runtime) {
    // Boot has three visible phases: downloading the wasm (determinate bar with
    // bytes), compiling/starting it (download complete but engine not yet up —
    // indeterminate), and a warm re-open (no fetch at all). A warm re-open pays
    // no download, so keep the light spinner for it.
    const bp = bootProgress;
    const downloading =
      !wasWarm.current && bp && !bp.done && bp.total !== null && bp.loaded < bp.total;
    const frac = downloading ? Math.min(1, bp!.loaded / bp!.total!) : null;
    return (
      <div className="kapi-pg-loading" role="status" aria-live="polite">
        {frac !== null ? (
          <>
            <div className="kapi-pg-progress" aria-hidden="true">
              <div
                className="kapi-pg-progress-fill"
                style={{ width: `${Math.round(frac * 100)}%` }}
              />
            </div>
            <span className="kapi-pg-loading-title">Downloading the kapi engine…</span>
            <span className="kapi-pg-loading-sub">
              {fmtMB(bp!.loaded)} of {fmtMB(bp!.total!)} · {Math.round(frac * 100)}%
            </span>
          </>
        ) : (
          <>
            <span className="kapi-pg-spinner" aria-hidden="true" />
            <span className="kapi-pg-loading-title">
              {wasWarm.current ? "Getting things ready…" : "Starting the kapi engine…"}
            </span>
            <span className="kapi-pg-loading-sub">
              {wasWarm.current
                ? "Just a moment…"
                : "Compiling kapi for the first time — just a moment."}
            </span>
          </>
        )}
      </div>
    );
  }

  return (
    <div
      className={`kapi-pg-wrapper${maximized ? " kapi-pg-wrapper--maximized" : ""}${fill ? " kapi-pg-wrapper--fill" : ""}`}
    >
      {showToolbar && (
        <div className="kapi-pg-toolbar">
          <span className="kapi-pg-toolbar-title">kapi terminal</span>
          <button
            type="button"
            className="kapi-pg-icon-btn"
            onClick={() => setFilesOpen((v) => !v)}
            aria-pressed={filesOpen}
            aria-label={filesOpen ? "Hide the files pane" : "Show the files pane"}
            title={filesOpen ? "Hide files" : "Show files"}
          >
            <FolderOpen size={16} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="kapi-pg-icon-btn"
            onClick={() => setMaximized((m) => !m)}
            aria-label={maximized ? "Restore size" : "Maximize"}
            title={maximized ? "Restore" : "Maximize"}
          >
            {maximized ? (
              <Minimize2 size={16} aria-hidden="true" />
            ) : (
              <Maximize2 size={16} aria-hidden="true" />
            )}
          </button>
        </div>
      )}
      {/* The files pane says it too, when it is open. */}
      {!filesOpen && <StorageNotice storage={runtime.storage} className="kapi-pg-files-help" />}
      <div className={`kapi-pg-layout${filesOpen ? "" : " kapi-pg-layout--nofiles"}`}>
        <div className="kapi-pg-term-pane">
          <KapiTerminal ref={termRef} runtime={runtime} onFsChange={bump} />
        </div>
        {filesOpen && (
          <div className="kapi-pg-files-pane">
            <FilesPanel runtime={runtime} refreshKey={refreshKey} onChange={bump} />
          </div>
        )}
      </div>
    </div>
  );
}
