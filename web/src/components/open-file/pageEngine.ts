import type { BootProgress, KapiRuntime } from "@neokapi/kapi-playground/runtime";

// The engine the front page reads files with. It is the page's own: it runs in
// memory, so nothing of a visitor's file reaches the browser's storage, and it
// stops when the visitor leaves the page. The labs and the playground share
// another, which keeps the reader's workspace in the browser.

/** Where the engine's assets are served. */
export interface EngineUrls {
  wasmExecUrl: string;
  wasmUrl: string;
}

export interface PageEngine {
  /** The running engine. The first call starts it, and so does one after `stop`. */
  runtime: (urls: EngineUrls) => Promise<KapiRuntime>;
  /** How far the download is, and null before it starts and once the engine runs. */
  progress: () => BootProgress | null;
  subscribe: (changed: () => void) => () => void;
  stop: () => void;
}

export function createPageEngine(): PageEngine {
  let starting: Promise<KapiRuntime> | null = null;
  let end = new AbortController();
  let progress: BootProgress | null = null;
  const listeners = new Set<() => void>();
  const report = (p: BootProgress | null) => {
    progress = p;
    for (const fn of listeners) fn();
  };

  return {
    runtime({ wasmExecUrl, wasmUrl }) {
      if (starting) return starting;
      const { signal } = end;
      const mine = import("@neokapi/kapi-playground/runtime")
        .then(({ startKapiRuntime }) =>
          startKapiRuntime(wasmExecUrl, wasmUrl, { signal, onProgress: report }),
        )
        .finally(() => {
          if (starting === mine) report(null);
        });
      // An engine that failed to start gives way to another try.
      mine.catch(() => {
        if (starting === mine) starting = null;
      });
      starting = mine;
      return mine;
    },
    progress: () => progress,
    subscribe(changed) {
      listeners.add(changed);
      return () => listeners.delete(changed);
    },
    stop() {
      end.abort();
      end = new AbortController();
      starting = null;
      report(null);
    },
  };
}
