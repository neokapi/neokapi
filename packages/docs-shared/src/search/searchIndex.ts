import type { Match, Page } from "./results";

/**
 * The index of a site, as plugin.mjs writes it into the build. Each part is
 * loaded once, and again only after it failed.
 */
export interface SearchIndex {
  /** Every page, for the results that the titles alone give. A small file. */
  pages(): Promise<Page[]>;
  /** Pagefind, for the results in the text of the pages. */
  engine(): Promise<SearchEngine>;
}

/** The parts of Pagefind's browser module the search uses. */
export interface SearchEngine {
  /** Loads the part of the index the words are in. */
  preload(words: string): Promise<void>;
  search(words: string): Promise<{ results: Match[] }>;
}
interface Pagefind extends SearchEngine {
  options(options: { baseUrl: string; excerptLength: number }): Promise<void>;
  init(): Promise<void>;
}

/** Where the index of a site is, as plugin.mjs puts it into the data of the site. */
export interface IndexData {
  /** The folder of the index, below the root of the site. */
  directory: string;
  /** The language of the index, by Pagefind's name for it. */
  language: string;
}

export function searchIndex({ directory, language }: IndexData, baseUrl: string): SearchIndex {
  const root = `${baseUrl}${directory}`;
  return {
    pages: once(() => loadPages(`${root}/pages.json`)),
    engine: once(() => {
      // Pagefind loads these two one after the other, and only when its module
      // is there. Loaded beside the module, they are in the browser's cache by
      // then.
      for (const file of ["pagefind-worker.js", `wasm.${language}.pagefind`]) {
        void loadAhead(`${root}/${file}`);
      }
      return loadPagefind(root, baseUrl);
    }),
  };
}

function once<T>(load: () => Promise<T>): () => Promise<T> {
  let loading: Promise<T> | null = null;
  return () => {
    loading ??= load().catch((error: unknown) => {
      loading = null;
      throw error;
    });
    return loading;
  };
}

async function loadAhead(src: string): Promise<void> {
  try {
    await (await fetch(src)).arrayBuffer();
  } catch {
    // Pagefind loads the file itself, and reports it when that fails.
  }
}

async function loadPages(src: string): Promise<Page[]> {
  // The names in the list belong to one build. So the browser checks with
  // the server that its copy is still the current one.
  const response = await fetch(src, { cache: "no-cache" });
  if (!response.ok) throw new Error(`docs search: ${response.status} for ${src}`);
  return (await response.json()) as Page[];
}

async function loadPagefind(root: string, baseUrl: string): Promise<SearchEngine> {
  // The module is written after the bundle, so the bundler must leave the
  // import to the browser.
  const module = (await import(/* webpackIgnore: true */ `${root}/pagefind.js`)) as Pagefind;
  await module.options({ baseUrl, excerptLength: 22 });
  await module.init();
  return module;
}

/** Whether the reader asked the browser to load no more than it needs. */
export function savesData(): boolean {
  const { connection } = navigator as { connection?: { saveData?: boolean } };
  return connection?.saveData === true;
}

/**
 * Runs `load` when the page is loaded and the browser has nothing else to do.
 * Returns a function that stops the wait.
 */
export function whenIdle(load: () => void): () => void {
  let stop = () => {};
  const wait = () => {
    if ("requestIdleCallback" in window) {
      const id = window.requestIdleCallback(load);
      stop = () => window.cancelIdleCallback(id);
    } else {
      // Safari has no idle callback.
      const id = setTimeout(load, 1000);
      stop = () => clearTimeout(id);
    }
  };
  if (document.readyState === "complete") {
    wait();
  } else {
    window.addEventListener("load", wait);
    stop = () => window.removeEventListener("load", wait);
  }
  return () => stop();
}
