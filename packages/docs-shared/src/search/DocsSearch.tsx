import { useCallback, useEffect, useId, useRef, useState } from "react";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import { usePluginData } from "@docusaurus/useGlobalData";
import { hasWord, searchWords, titleFirst } from "./searchWords";
import "./DocsSearch.css";

/** The texts of the search. Each site passes its own, so that its build translates them. */
export interface DocsSearchLabels {
  /** The button in the menu, and the name of the window. */
  search: string;
  placeholder: string;
  close: string;
  /** Shown when no page has the words. */
  nothing: string;
  /** Shown when the index did not load, as on a development server. */
  unavailable: string;
}

interface Result {
  title: string;
  section?: string;
  href: string;
  /** Text of the page around the words, with the words in <mark>. */
  excerpt: string;
  parts: Part[];
  /** The page is about how the product is built. */
  internal: boolean;
}
interface Part {
  title: string;
  href: string;
}

/** The parts of Pagefind's browser module this component uses. */
interface Pagefind {
  options(options: { baseUrl: string; excerptLength: number }): Promise<void>;
  init(): Promise<void>;
  debouncedSearch(words: string): Promise<{ results: { data(): Promise<PageData> }[] } | null>;
}
interface PageData {
  url: string;
  excerpt: string;
  meta: { title?: string; section?: string; internal?: string };
  sub_results: { title: string; url: string; locations: number[] }[];
}

/** How many pages a search reads, and how many of them it shows. */
const READ = 24;
const SHOWN = 12;
const PARTS = 3;

/** Other parts of a site, such as its 404 page, open the search with this event. */
const OPEN = "docs-search:open";
export function openDocsSearch(): void {
  window.dispatchEvent(new Event(OPEN));
}

/**
 * The search of a docs site: a button for the menu, and the window it opens.
 * ⌘K, Ctrl K and / open the window too. The search reads the index that
 * ./plugin.mjs writes into the build, and loads it when the window opens for the
 * first time.
 */
export default function DocsSearch({ labels }: { labels: DocsSearchLabels }) {
  const { siteConfig } = useDocusaurusContext();
  const { directory } = usePluginData("docs-search") as { directory: string };
  const baseUrl = siteConfig.baseUrl as string;

  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const pagefind = useRef<Promise<Pagefind> | null>(null);
  const list = useId();

  const [words, setWords] = useState("");
  const [results, setResults] = useState<Result[] | null>(null);
  const [active, setActive] = useState(0);
  const [failed, setFailed] = useState(false);
  /** The words the results on view belong to. */
  const answered = useRef("");
  /** Enter was pressed before the results of the words as typed were there. */
  const goToFirst = useRef(false);

  const load = useCallback(() => {
    pagefind.current ??= loadPagefind(`${baseUrl}${directory}/pagefind.js`, baseUrl);
    pagefind.current.catch(() => {
      pagefind.current = null;
      setFailed(true);
    });
    return pagefind.current;
  }, [baseUrl, directory]);

  const open = useCallback(() => {
    if (!dialog.current || dialog.current.open) return;
    setFailed(false);
    dialog.current.showModal();
    input.current?.select();
    void load().catch(() => {});
  }, [load]);

  const close = useCallback(() => dialog.current?.close(), []);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const key = event.key.toLowerCase();
      const typing = isTyping(event.target);
      const shortcut =
        (event.metaKey && key === "k") ||
        (event.ctrlKey && key === "k" && !typing) ||
        (key === "/" && !typing && !event.metaKey && !event.ctrlKey && !event.altKey);
      if (!shortcut || event.defaultPrevented) return;
      event.preventDefault();
      open();
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener(OPEN, open);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener(OPEN, open);
    };
  }, [open]);

  useEffect(() => {
    goToFirst.current = false;
    const query = searchWords(words);
    if (!query) {
      setResults(null);
      return;
    }
    let current = true;
    void (async () => {
      try {
        const found = await (await load()).debouncedSearch(query);
        // Null: another search started while this one waited.
        if (!found || !current) return;
        const pages = await Promise.all(found.results.slice(0, READ).map((r) => r.data()));
        if (!current) return;
        const matching = pages.filter((page) => hasWord(page.excerpt, query));
        const ordered = inOrder(matching.map(toResult), query).slice(0, SHOWN);
        answered.current = words;
        setResults(ordered);
        setActive(0);
        setFailed(false);
        if (goToFirst.current && ordered.length > 0) window.location.assign(ordered[0].href);
      } catch {
        if (current) setFailed(true);
      }
    })();
    return () => {
      current = false;
    };
  }, [words, load]);

  const onInputKey = (event: React.KeyboardEvent) => {
    if (event.key === "Enter" && answered.current !== words) {
      event.preventDefault();
      goToFirst.current = true;
      return;
    }
    if (!results?.length) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : results.length - 1;
      const next = (active + step) % results.length;
      setActive(next);
      document.getElementById(`${list}-${next}`)?.scrollIntoView({ block: "nearest" });
    } else if (event.key === "Enter") {
      event.preventDefault();
      document.getElementById(`${list}-${active}`)?.querySelector("a")?.click();
    }
  };

  const shown = words.trim() ? results : null;
  return (
    <>
      <button
        type="button"
        className="docs-search-button"
        onClick={open}
        aria-label={labels.search}
      >
        <SearchIcon />
        <span className="docs-search-button__label" aria-hidden="true">
          {labels.search}
        </span>
        <kbd className="docs-search-button__key" aria-hidden="true">
          /
        </kbd>
      </button>
      <dialog
        ref={dialog}
        className="docs-search"
        aria-label={labels.search}
        onClick={(event) => {
          // A click on the dialog itself is a click beside the panel inside it.
          if (event.target === dialog.current) close();
        }}
      >
        <div className="docs-search__panel">
          <div className="docs-search__field">
            <SearchIcon />
            <input
              ref={input}
              type="text"
              inputMode="search"
              value={words}
              placeholder={labels.placeholder}
              autoComplete="off"
              autoCorrect="off"
              spellCheck={false}
              enterKeyHint="go"
              role="combobox"
              aria-label={labels.search}
              aria-autocomplete="list"
              aria-expanded={Boolean(shown?.length)}
              aria-controls={list}
              aria-activedescendant={shown?.length ? `${list}-${active}` : undefined}
              onChange={(event) => setWords(event.target.value)}
              onKeyDown={onInputKey}
            />
            <button type="button" onClick={close}>
              {labels.close}
            </button>
          </div>
          <p className="docs-search__message" role="status">
            {failed ? labels.unavailable : shown?.length === 0 ? labels.nothing : null}
          </p>
          <ul id={list} role="listbox" aria-label={labels.search} className="docs-search__results">
            {(!failed && shown ? shown : []).map((result, i) => (
              <li
                key={result.href}
                id={`${list}-${i}`}
                role="option"
                aria-selected={i === active}
                onMouseMove={() => setActive(i)}
              >
                <a href={result.href} tabIndex={-1} onClick={close}>
                  <span className="docs-search__title">{result.title}</span>
                  {result.section ? (
                    <span className="docs-search__section">{result.section}</span>
                  ) : null}
                  <span
                    className="docs-search__excerpt"
                    // Pagefind escapes the text of the page and adds only <mark>.
                    dangerouslySetInnerHTML={{ __html: result.excerpt }}
                  />
                </a>
                {result.parts.length > 0 ? (
                  <span className="docs-search__parts">
                    {result.parts.map((part) => (
                      <a key={part.href} href={part.href} tabIndex={-1} onClick={close}>
                        {part.title}
                      </a>
                    ))}
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        </div>
      </dialog>
    </>
  );
}

async function loadPagefind(src: string, baseUrl: string): Promise<Pagefind> {
  // The module is written after the bundle, so the bundler must leave the
  // import to the browser.
  const module = (await import(/* webpackIgnore: true */ src)) as Pagefind;
  await module.options({ baseUrl, excerptLength: 22 });
  await module.init();
  return module;
}

/** The results by title and then as Pagefind ranks them, with the pages about the internals last. */
function inOrder(results: Result[], query: string): Result[] {
  return [
    ...titleFirst(
      results.filter((r) => !r.internal),
      query,
    ),
    ...titleFirst(
      results.filter((r) => r.internal),
      query,
    ),
  ];
}

function toResult(page: PageData): Result {
  return {
    title: page.meta.title ?? page.url,
    section: page.meta.section,
    href: page.url,
    excerpt: page.excerpt,
    internal: page.meta.internal !== undefined,
    // The parts with the most matches. The first part can be the page itself,
    // which the title links to.
    parts: page.sub_results
      .filter((part) => part.url.includes("#"))
      .sort((a, b) => b.locations.length - a.locations.length)
      .slice(0, PARTS)
      .map((part) => ({ title: part.title, href: part.url })),
  };
}

function isTyping(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName))
  );
}

function SearchIcon() {
  return (
    <svg viewBox="0 0 20 20" width="16" height="16" aria-hidden="true">
      <circle cx="8.5" cy="8.5" r="5.5" fill="none" stroke="currentColor" strokeWidth="1.75" />
      <path d="m13 13 4.5 4.5" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" />
    </svg>
  );
}
