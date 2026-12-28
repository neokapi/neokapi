import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { type Answer, type Page, type PageText, readResults, SHOWN, titleResults } from "./results";
import { savesData, type SearchIndex, whenIdle } from "./searchIndex";
import { searchWords } from "./searchWords";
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

/**
 * How long the words stay as they are before the pages are searched, in
 * milliseconds. A letter typed in this time starts the wait again, so the texts
 * for half a word are not loaded. The results from the titles do not wait.
 */
const WAIT = 120;
/** How many rows the window has while it waits for the first results. */
const PLACES = 4;

const NONE: Answer = { query: "", rows: [], complete: true };

/** Other parts of a site, such as its 404 page, open the search with this event. */
const OPEN = "docs-search:open";
export function openDocsSearch(): void {
  window.dispatchEvent(new Event(OPEN));
}

/**
 * The button of the search and the window it opens. ⌘K, Ctrl K and / open the
 * window too.
 *
 * The first results are the pages whose title begins with the words. They are
 * there as the reader types, because the list of pages is enough for them. The
 * pages with the words in their text come below. A row that is on view keeps
 * its place and its height until the words change.
 */
export default function Search({
  labels,
  index,
}: {
  labels: DocsSearchLabels;
  index: SearchIndex;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const list = useId();

  const [words, setWords] = useState("");
  const query = searchWords(words);
  const [pages, setPages] = useState<Page[]>([]);
  const [answer, setAnswer] = useState(NONE);
  /** The text of each page a search has read, for the words of the last one. */
  const [texts, setTexts] = useState<ReadonlyMap<string, PageText>>(new Map());
  const [active, setActive] = useState(0);
  const [failed, setFailed] = useState(false);
  /** Counts the times the window was opened after a search that failed. */
  const [retries, setRetries] = useState(0);
  /** Enter was pressed before the first result was there. */
  const goToFirst = useRef(false);

  const loadPages = useCallback(async () => {
    const all = await index.pages();
    setPages(all);
    return all;
  }, [index]);
  const load = useCallback(() => {
    const both = Promise.all([loadPages(), index.engine()]);
    both.catch(() => setFailed(true));
    return both;
  }, [index, loadPages]);

  // The list of pages is small and gives the first results, so it is loaded at
  // once. Pagefind waits for the page itself.
  useEffect(() => {
    if (savesData()) return;
    loadPages().catch(() => {});
    return whenIdle(load);
  }, [load, loadPages]);

  const open = useCallback(() => {
    if (!dialog.current || dialog.current.open) return;
    if (failed) {
      setFailed(false);
      setRetries((count) => count + 1);
    }
    dialog.current.showModal();
    input.current?.select();
    void load();
  }, [load, failed]);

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
    if (!query) return;
    let current = true;
    void (async () => {
      try {
        // The wait runs beside the loading, so it adds nothing to a slow one.
        const typed = new Promise((resolve) => setTimeout(resolve, WAIT));
        const [all, engine] = await load();
        if (!current) return;
        engine.preload(query).catch(() => {});
        await typed;
        if (!current) return;
        const { results } = await engine.search(query);
        if (!current) return;
        await readResults(
          query,
          all,
          results,
          (id, text) => current && setTexts((known) => new Map(known).set(id, text)),
          (next) => current && setAnswer((known) => (isWhole(known, query) ? known : next)),
        );
        if (current) setFailed(false);
      } catch {
        if (current) setFailed(true);
      }
    })();
    return () => {
      current = false;
    };
  }, [query, load, retries]);

  const titled = useMemo(() => titleResults(pages, query), [pages, query]);
  const answered = answer.query === query;
  const complete = !query || isWhole(answer, query);
  const below = query && answered ? answer.rows : [];
  const rows = [...titled, ...below];
  // The results of the last words stay until the first new one from the text of
  // the pages is there.
  const titledBefore = useMemo(() => titleResults(pages, answer.query), [pages, answer]);
  const previous =
    query && !answered && !failed
      ? [...titledBefore, ...answer.rows]
          .filter((row) => !titled.includes(row))
          .slice(0, SHOWN - rows.length)
      : [];
  const places =
    complete || failed || previous.length > 0 || rows.length >= SHOWN
      ? 0
      : Math.max(1, PLACES - rows.length);

  const first = rows[0]?.href;
  useEffect(() => {
    if (goToFirst.current && first) window.location.assign(first);
  }, [first]);

  const type = (typed: string) => {
    goToFirst.current = false;
    setActive(0);
    setWords(typed);
    if (!searchWords(typed)) setAnswer(NONE);
    if (scroller.current) scroller.current.scrollTop = 0;
  };

  const onInputKey = (event: React.KeyboardEvent) => {
    if (event.key === "Enter") {
      event.preventDefault();
      if (rows.length > 0) {
        document.getElementById(`${list}-${active}`)?.querySelector("a")?.click();
      } else {
        goToFirst.current = !complete;
      }
      return;
    }
    if (rows.length === 0) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : rows.length - 1;
      const next = (active + step) % rows.length;
      setActive(next);
      document.getElementById(`${list}-${next}`)?.scrollIntoView({ block: "nearest" });
    }
  };

  return (
    <>
      <button
        type="button"
        className="docs-search-button"
        onClick={open}
        onPointerEnter={load}
        onFocus={load}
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
              aria-expanded={rows.length > 0}
              aria-controls={list}
              aria-activedescendant={rows.length > 0 ? `${list}-${active}` : undefined}
              onChange={(event) => type(event.target.value)}
              onKeyDown={onInputKey}
            />
            <button type="button" onClick={close}>
              {labels.close}
            </button>
          </div>
          <div ref={scroller} className="docs-search__results">
            <ul id={list} role="listbox" aria-label={labels.search}>
              {rows.map((row, i) => (
                <li
                  key={row.id}
                  id={`${list}-${i}`}
                  role="option"
                  aria-selected={i === active}
                  className={titledRow(i < titled.length)}
                  onMouseMove={() => setActive(i)}
                >
                  <Row
                    page={row}
                    text={texts.get(row.id)}
                    waits={!complete && !failed}
                    keepsPlace={i < titled.length}
                    close={close}
                  />
                </li>
              ))}
            </ul>
            {previous.length > 0 ? (
              <ul className="docs-search__previous" aria-hidden="true">
                {previous.map((row) => (
                  <li key={row.id} className={titledRow(titledBefore.includes(row))}>
                    <Row
                      page={row}
                      text={texts.get(row.id)}
                      keepsPlace={titledBefore.includes(row)}
                      close={close}
                    />
                  </li>
                ))}
              </ul>
            ) : null}
            {places > 0 ? (
              <div className="docs-search__skeleton" aria-hidden="true">
                {Array.from({ length: places }, (_, i) => (
                  <div key={i}>
                    <span className="docs-search__bar" />
                    <span className="docs-search__excerpt">
                      <Bars />
                    </span>
                  </div>
                ))}
              </div>
            ) : null}
          </div>
          <p className="docs-search__message" role="status">
            {failed
              ? labels.unavailable
              : complete && query && rows.length === 0
                ? labels.nothing
                : null}
          </p>
        </div>
      </dialog>
    </>
  );
}

function Row({
  page,
  text,
  waits,
  keepsPlace,
  close,
}: {
  page: Page;
  text: PageText | undefined;
  /** The text is on its way. */
  waits?: boolean;
  /** The row has the height it has with its text, before the text is there. */
  keepsPlace?: boolean;
  close: () => void;
}) {
  const parts = text?.parts ?? [];
  return (
    <>
      <a href={page.href} tabIndex={-1} onClick={close}>
        <span className="docs-search__title">{page.title}</span>
        {page.section ? <span className="docs-search__section">{page.section}</span> : null}
        {text ? (
          <span
            className="docs-search__excerpt"
            // Pagefind escapes the text of the page and adds only <mark>.
            dangerouslySetInnerHTML={{ __html: text.excerpt }}
          />
        ) : (
          <span className="docs-search__excerpt">{waits ? <Bars /> : null}</span>
        )}
      </a>
      {parts.length > 0 || (keepsPlace && page.headings) ? (
        <span className="docs-search__parts" tabIndex={-1}>
          {parts.map((part) => (
            <a key={part.href} href={part.href} tabIndex={-1} onClick={close}>
              {part.title}
            </a>
          ))}
        </span>
      ) : null}
    </>
  );
}

/** The class that gives a result from the titles its height. */
function titledRow(titled: boolean): string | undefined {
  return titled ? "docs-search__row--titled" : undefined;
}

/** The place of a text that is on its way. It ends where the lines of a text end. */
function Bars() {
  return (
    <>
      <span className="docs-search__bar" />
      <span className="docs-search__bar" />
      <span className="docs-search__bar" />
    </>
  );
}

/** Whether an answer has all the rows for the words. A second search for them changes nothing. */
function isWhole(answer: Answer, query: string): boolean {
  return answer.query === query && answer.complete;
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
