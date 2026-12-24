import React, { useEffect, useRef, useState } from "react";
import {
  describeStorage,
  probePluginCaches,
  usePluginManager,
} from "@neokapi/kapi-playground/plugins";
import type {
  PluginDescriptor,
  PluginState,
  EngineState,
  LabState,
  ModelDescriptor,
  ModelState,
} from "@neokapi/kapi-playground/plugins";
import styles from "./styles.module.css";

// What kapi has running in this browser tab, in the navbar: whether it is ready,
// where its files are kept, and the plugins and models with their downloads. It
// appears once the shared engine or a plugin has started, so a page nobody runs
// kapi on shows nothing. It reads the single shared plugin store, so a download
// started here or from any lab updates both.

/** Whether anything of kapi has started in this tab. */
export function hasStarted({ engine, plugins, models }: LabState): boolean {
  return (
    engine.phase !== "idle" ||
    [...Object.values(plugins), ...Object.values(models)].some(({ phase }) =>
      ["downloading", "ready", "error"].includes(phase),
    )
  );
}

const PHASES: Record<EngineState["phase"], string> = {
  idle: "not started",
  booting: "starting",
  ready: "ready",
  error: "did not start",
};

function formatSize(bytes?: number): string {
  if (!bytes) return "";
  if (bytes >= 1_000_000_000) return `${(bytes / 1_000_000_000).toFixed(1)} gb`;
  if (bytes >= 1_000_000) return `${(bytes / 1_000_000).toFixed(1)} mb`;
  return `${Math.round(bytes / 1000)} kb`;
}

function engineDotClass(engine: EngineState): string {
  switch (engine.phase) {
    case "ready":
      return styles.dotReady;
    case "booting":
      return styles.dotBusy;
    case "error":
      return styles.dotError;
    default:
      return styles.dotIdle;
  }
}

function DownloadIcon(): React.ReactElement {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
      <polyline points="7 10 12 15 17 10" />
      <line x1="12" y1="15" x2="12" y2="3" />
    </svg>
  );
}

function PluginRow({
  d,
  st,
  onDownload,
}: {
  d: PluginDescriptor;
  st: PluginState;
  onDownload: () => void;
}): React.ReactElement {
  const unavailable = st.phase === "unavailable";
  return (
    <div className={`${styles.row} ${unavailable ? styles.rowMuted : ""}`}>
      <div className={styles.rowMain}>
        <div className={styles.rowTitle}>
          <span className={styles.rowLabel}>{d.label}</span>
          {d.sizeBytes ? <span className={styles.rowSize}>{formatSize(d.sizeBytes)}</span> : null}
        </div>
        <div className={styles.rowDesc}>{d.description}</div>
      </div>
      <div className={styles.rowControl}>
        {(st.phase === "ready" || st.phase === "cached") && (
          <span
            className={`${styles.dot} ${styles.dotReady}`}
            aria-label={st.phase === "cached" ? "downloaded (cached)" : "loaded"}
            title={st.phase === "cached" ? "Downloaded" : "Loaded"}
          />
        )}
        {unavailable && <span className={styles.naLabel}>Not available</span>}
        {st.phase === "idle" && (
          <button
            type="button"
            className={styles.downloadBtn}
            onClick={onDownload}
            aria-label={`Download ${d.label}`}
            title="Download"
          >
            <DownloadIcon />
          </button>
        )}
        {st.phase === "error" && (
          <button
            type="button"
            className={`${styles.downloadBtn} ${styles.retryBtn}`}
            onClick={onDownload}
          >
            Retry
          </button>
        )}
        {st.phase === "downloading" && (
          <div className={styles.progressWrap} aria-label="downloading">
            <div className={styles.progressBar}>
              <div
                className={styles.progressFill}
                style={{ width: `${Math.round((st.progress?.frac ?? progressFrac(st)) * 100)}%` }}
              />
              <span className={styles.progressPct}>
                {Math.round((st.progress?.frac ?? progressFrac(st)) * 100)}%
              </span>
            </div>
            {st.progress?.total ? (
              <div className={styles.progressBytes}>
                {formatSize(st.progress.loaded)} of {formatSize(st.progress.total)}
              </div>
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}

function progressFrac(st: PluginState): number {
  const p = st.progress;
  if (!p) return 0;
  if (typeof p.frac === "number") return p.frac;
  if (p.total) return (p.loaded ?? 0) / p.total;
  return 0;
}

// engineFrac reads the download's progress as the plugin rows do, so the panel
// shows a real bar while the engine downloads.
function engineFrac(engine: EngineState): number {
  const p = engine.progress;
  if (!p) return 0;
  if (typeof p.frac === "number") return p.frac;
  if (p.total) return (p.loaded ?? 0) / p.total;
  return 0;
}

// ModelRow renders one on-device LLM model as a child of the "Local LLM" provider
// group — same controls/markup as a plugin row, plus an engine tag and a default
// marker. Wired to ensureModel (download via WebLLM/transformers).
function ModelRow({
  d,
  st,
  onDownload,
}: {
  d: ModelDescriptor;
  st: ModelState;
  onDownload: () => void;
}): React.ReactElement {
  const frac = st.progress?.frac ?? 0;
  return (
    <div className={styles.row}>
      <div className={styles.rowMain}>
        <div className={styles.rowTitle}>
          <span className={styles.rowLabel}>{d.label}</span>
          <span className={styles.rowSize}>{d.size}</span>
        </div>
        <div className={styles.rowDesc}>
          {d.engine}
          {d.isDefault ? " · default" : ""}
          {d.note ? ` · ${d.note}` : ""}
        </div>
      </div>
      <div className={styles.rowControl}>
        {(st.phase === "ready" || st.phase === "cached") && (
          <span
            className={`${styles.dot} ${styles.dotReady}`}
            aria-label={st.phase === "cached" ? "downloaded (cached)" : "loaded"}
            title={st.phase === "cached" ? "Downloaded" : "Loaded"}
          />
        )}
        {st.phase === "idle" && (
          <button
            type="button"
            className={styles.downloadBtn}
            onClick={onDownload}
            aria-label={`Download ${d.label}`}
            title="Download"
          >
            <DownloadIcon />
          </button>
        )}
        {st.phase === "error" && (
          <button
            type="button"
            className={`${styles.downloadBtn} ${styles.retryBtn}`}
            onClick={onDownload}
          >
            Retry
          </button>
        )}
        {st.phase === "downloading" && (
          <div className={styles.progressWrap} aria-label="downloading">
            <div className={styles.progressBar}>
              <div
                className={styles.progressFill}
                style={{ width: `${Math.round(frac * 100)}%` }}
              />
              <span className={styles.progressPct}>{Math.round(frac * 100)}%</span>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

export default function KapiStatus({ logo }: { logo: string }): React.ReactElement | null {
  const mgr = usePluginManager();
  const [open, setOpen] = useState(false);
  const [panelStyle, setPanelStyle] = useState<React.CSSProperties | undefined>(undefined);
  const rootRef = useRef<HTMLDivElement>(null);

  // Reflect models already in the browser cache from a previous session as
  // "downloaded" (rather than offering a fresh download). Runs once.
  const started = hasStarted(mgr.state);
  useEffect(() => {
    if (started) void probePluginCaches();
  }, [started]);

  // On mobile the pill sits left of the viewport's right edge (the locale and
  // GitHub items follow it), so a pill-anchored `right: 0` panel overflows
  // off-screen. Pin it to the viewport instead — just below the navbar, inset
  // from both edges — and recompute on scroll/resize while open. Desktop keeps
  // the CSS-driven absolute placement (panelStyle stays undefined).
  useEffect(() => {
    if (!open) {
      setPanelStyle(undefined);
      return;
    }
    const place = () => {
      if (window.innerWidth > 996) {
        setPanelStyle(undefined);
        return;
      }
      const rect = rootRef.current?.getBoundingClientRect();
      if (!rect) return;
      setPanelStyle({
        position: "fixed",
        top: Math.round(rect.bottom + 8),
        left: 8,
        right: 8,
        width: "auto",
        maxHeight: `calc(100vh - ${Math.round(rect.bottom + 24)}px)`,
      });
    };
    place();
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [open]);

  // Close the popover on an outside click or Escape.
  useEffect(() => {
    if (!open) return;
    const onDoc = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", onDoc);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDoc);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const { engine } = mgr.state;
  const { ready, total } = mgr.counts;
  if (!started) return null;

  return (
    <div className={styles.root} ref={rootRef}>
      <button
        type="button"
        className={styles.pill}
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        aria-label={`kapi in this browser: ${PHASES[engine.phase]}`}
      >
        <img src={logo} alt="" className={styles.pillLogo} />
        <span className={styles.pillTitle}>kapi</span>
        <span className={`${styles.dot} ${engineDotClass(engine)}`} />
        {total > 0 && ready > 0 && (
          <span className={styles.count}>
            {ready}/{total}
          </span>
        )}
        <span className={`${styles.chevron} ${open ? styles.chevronOpen : ""}`} aria-hidden>
          ⌄
        </span>
      </button>

      {open && (
        <div
          className={styles.panel}
          style={panelStyle}
          role="dialog"
          aria-label="kapi in this browser"
        >
          <div className={styles.panelHeader}>
            <img src={logo} alt="" className={styles.panelLogo} />
            <div className={styles.panelHeaderText}>
              <div className={styles.panelTitle}>kapi in this browser</div>
            </div>
            <span className={`${styles.dot} ${engineDotClass(engine)}`} aria-hidden="true" />
          </div>

          <div className={styles.engineLine}>
            {engine.phase === "ready" && <span>Ready</span>}
            {engine.phase === "booting" &&
              (engine.progress ? (
                <div className={styles.progressWrap} aria-label="downloading kapi">
                  <span>Downloading kapi…</span>
                  <div className={styles.progressBar}>
                    <div
                      className={styles.progressFill}
                      style={{ width: `${Math.round(engineFrac(engine) * 100)}%` }}
                    />
                    <span className={styles.progressPct}>
                      {Math.round(engineFrac(engine) * 100)}%
                    </span>
                  </div>
                  {engine.progress.total ? (
                    <div className={styles.progressBytes}>
                      {formatSize(engine.progress.loaded)} of {formatSize(engine.progress.total)}
                    </div>
                  ) : null}
                </div>
              ) : (
                <span>Starting kapi…</span>
              ))}
            {engine.phase === "error" && (
              <>
                <span className={styles.engineErr}>kapi did not start: {engine.error}</span>
                <button
                  type="button"
                  className={styles.bootBtn}
                  onClick={() => void mgr.bootEngine().catch(() => undefined)}
                >
                  Try again
                </button>
              </>
            )}
          </div>
          {engine.phase === "ready" && engine.storage && (
            <p className={styles.storage}>{describeStorage(engine.storage)}</p>
          )}

          <div className={styles.plugins}>
            <div className={styles.pluginsHeading}>Plugins</div>
            {mgr.descriptors.map((d) => (
              <PluginRow
                key={d.id}
                d={d}
                st={mgr.state.plugins[d.id]}
                onDownload={() => void mgr.ensure(d.id).catch(() => undefined)}
              />
            ))}
          </div>

          {/* Local LLM provider group — the in-browser local-inference provider
              (NOT the retired native llm plugin). Its on-device models are listed
              as nested children, each downloadable via the WebLLM/transformers
              bridge. Mirrors how `kapi models` lists models under their provider. */}
          <div className={styles.plugins}>
            <div className={styles.pluginsHeading}>Local models</div>
            <div className={styles.rowDesc} style={{ margin: "-2px 0 8px" }}>
              They run on this device. <code>kapi models ollama</code> lists the same ones.
            </div>
            <div
              style={{
                marginLeft: 8,
                paddingLeft: 8,
                borderLeft: "2px solid var(--ifm-color-emphasis-200, #e3e8ee)",
              }}
            >
              {mgr.modelDescriptors.map((d) => (
                <ModelRow
                  key={d.id}
                  d={d}
                  st={mgr.state.models[d.id]}
                  onDownload={() => void mgr.ensureModel(d.id).catch(() => undefined)}
                />
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
