// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vite-plus/test";
import type { Page } from "./results";
import Search, { openDocsSearch } from "./Search";
import type { SearchEngine } from "./searchIndex";

const labels = {
  search: "Search",
  placeholder: "Search the docs",
  close: "Close",
  nothing: "No page has these words.",
  unavailable: "The search did not load.",
};
const page = (title: string, more: Partial<Page> = {}): Page => ({
  id: title,
  title,
  href: `#${title}`,
  ...more,
});
const pages = [
  page("Review", { headings: true }),
  page("Review on your phone"),
  page("Ship gates"),
  page("Terms"),
];

/** Something that arrives when the test says so. */
function later<T>() {
  let arrive = (_: T) => {};
  let fail = (_: Error) => {};
  const promise = new Promise<T>((resolve, reject) => {
    arrive = resolve;
    fail = reject;
  });
  promise.catch(() => {});
  return { promise, arrive, fail };
}

/** An index whose parts arrive one by one. */
function slowIndex() {
  const texts = later<void>();
  const searches: string[] = [];
  /** The pages whose text was read, in order. */
  const reads: string[] = [];
  /** What a test can hold back once everything has arrived. */
  const hold = { search: async () => {}, text: async (_: string) => {} };
  const engine: SearchEngine = {
    preload: async () => {},
    search: async (words) => {
      searches.push(words);
      await hold.search();
      const word = words.toLowerCase();
      const has = pages.filter(
        (p) =>
          p.title.toLowerCase().includes(word) ||
          (word === "review" && ["Ship gates", "Terms"].includes(p.title)),
      );
      return {
        results: has.map((p) => ({
          id: p.id,
          data: async () => {
            reads.push(p.id);
            await texts.promise;
            await hold.text(p.id);
            return {
              excerpt: `${p.title}: <mark>${words}</mark>`,
              sub_results: [{ title: "A part", url: `${p.href}#part`, locations: [1] }],
            };
          },
        })),
      };
    },
  };
  /** The loading of each part. `again` stands for a second loading after a failure. */
  const loading = { pages: later<Page[]>(), engine: later<SearchEngine>() };
  const again = () => {
    loading.pages = later<Page[]>();
    loading.engine = later<SearchEngine>();
  };
  const index = {
    pages: vi.fn(() => loading.pages.promise),
    engine: vi.fn(() => loading.engine.promise),
  };
  return {
    index,
    loading,
    again,
    texts,
    searches,
    reads,
    hold,
    listArrives: () => loading.pages.arrive(pages),
    engineArrives: () => loading.engine.arrive(engine),
  };
}
type Slow = ReturnType<typeof slowIndex>;
const everything = async (index: Slow) =>
  act(async () => {
    index.listArrives();
    index.engineArrives();
    index.texts.arrive();
  });

const field = () => screen.getByRole<HTMLInputElement>("combobox", { hidden: true });
const type = (words: string) => fireEvent.change(field(), { target: { value: words } });
const titles = () =>
  screen
    .queryAllByRole("option", { hidden: true })
    .map((row) => row.querySelector(".docs-search__title")?.textContent);
const skeleton = () => document.querySelector(".docs-search__skeleton");
const previous = () =>
  [...document.querySelectorAll(".docs-search__previous .docs-search__title")].map(
    (title) => title.textContent,
  );

beforeEach(() => {
  // jsdom has no modal dialogs.
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  Element.prototype.scrollIntoView = () => {};
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  window.location.hash = "";
});

function open(index: Slow) {
  render(<Search labels={labels} index={index.index} />);
  fireEvent.click(screen.getByRole("button", { name: "Search" }));
}

it("shows places for the results while nothing is loaded", () => {
  const index = slowIndex();
  open(index);
  expect(skeleton()).toBeNull();
  type("r");
  expect(skeleton()).not.toBeNull();
  expect(skeleton()?.getAttribute("aria-hidden")).toBe("true");
  expect(titles()).toEqual([]);
  expect(field().getAttribute("aria-expanded")).toBe("false");
});

it("shows the titles before Pagefind is loaded, and adds the other pages below", async () => {
  const index = slowIndex();
  open(index);
  await act(async () => index.listArrives());
  type("review");
  expect(titles()).toEqual(["Review", "Review on your phone"]);
  expect(field().getAttribute("aria-expanded")).toBe("true");
  expect(skeleton()).not.toBeNull();

  await act(async () => index.engineArrives());
  await waitFor(() => expect(index.searches).toEqual(["review"]));
  await act(async () => index.texts.arrive());
  await waitFor(() =>
    expect(titles()).toEqual(["Review", "Review on your phone", "Ship gates", "Terms"]),
  );
  await waitFor(() => expect(skeleton()).toBeNull());
  expect(screen.getAllByText("review", { selector: "mark" })).toHaveLength(4);
});

it("keeps the place of the parts for a title with headings", async () => {
  const index = slowIndex();
  open(index);
  await act(async () => index.listArrives());
  type("review");
  const [withHeadings, without] = screen.getAllByRole("option", { hidden: true });
  expect(withHeadings.querySelector(".docs-search__parts")).not.toBeNull();
  expect(without.querySelector(".docs-search__parts")).toBeNull();
});

it("keeps the last results until the first new one is there", async () => {
  const index = slowIndex();
  open(index);
  await everything(index);
  type("ship");
  await waitFor(() => expect(screen.getAllByText("ship", { selector: "mark" })).toHaveLength(1));
  type("ship phone");
  // Nothing is there for the new words yet.
  expect(titles()).toEqual([]);
  expect(previous()).toEqual(["Ship gates"]);
  expect(skeleton()).toBeNull();
  await waitFor(() => expect(previous()).toEqual([]));
  expect(screen.getByRole("status", { hidden: true }).textContent).toBe(labels.nothing);
});

it("keeps the height of the last results from the titles", async () => {
  const index = slowIndex();
  open(index);
  await everything(index);
  type("review");
  await waitFor(() => expect(skeleton()).toBeNull());
  type("ship");
  const heights = [...document.querySelectorAll(".docs-search__previous > li")].map((row) =>
    row.classList.contains("docs-search__row--titled"),
  );
  expect(previous()).toEqual(["Review", "Review on your phone", "Terms"]);
  expect(heights).toEqual([true, true, false]);
});

it("does not keep them when the field was empty in between", async () => {
  const index = slowIndex();
  open(index);
  await everything(index);
  type("ship");
  await waitFor(() => expect(screen.getAllByText("ship", { selector: "mark" })).toHaveLength(1));
  type("");
  expect(titles()).toEqual([]);
  type("phone");
  expect(previous()).toEqual([]);
  expect(skeleton()).not.toBeNull();
});

it("keeps every row when the same words are typed again", async () => {
  const index = slowIndex();
  open(index);
  await everything(index);
  type("review");
  await waitFor(() =>
    expect(titles()).toEqual(["Review", "Review on your phone", "Ship gates", "Terms"]),
  );
  await waitFor(() => expect(skeleton()).toBeNull());

  // The second search for "review" gets its texts one by one.
  const more = later<void>();
  index.hold.text = async (id) => (id === "Terms" ? more.promise : undefined);
  index.reads.length = 0;
  type("reviews");
  type("review");
  await waitFor(() => expect(index.reads).toHaveLength(4));
  await act(async () => {});
  expect(titles()).toEqual(["Review", "Review on your phone", "Ship gates", "Terms"]);
  await act(async () => more.arrive());
  expect(titles()).toEqual(["Review", "Review on your phone", "Ship gates", "Terms"]);
});

it("searches once for words typed without a break", async () => {
  vi.useFakeTimers();
  const pass = (time: number) => act(async () => void (await vi.advanceTimersByTimeAsync(time)));
  const index = slowIndex();
  open(index);
  await everything(index);
  for (const words of ["t", "te", "ter", "term", "terms"]) {
    type(words);
    await pass(100);
  }
  expect(index.searches).toEqual([]);
  // A space changes nothing about the words.
  type("terms ");
  await pass(100);
  expect(index.searches).toEqual(["terms"]);
});

it("reads no text for words that are no longer there", async () => {
  const index = slowIndex();
  open(index);
  await everything(index);
  const answer = later<void>();
  index.hold.search = () => answer.promise;
  type("ship");
  await waitFor(() => expect(index.searches).toEqual(["ship"]));
  type("terms");
  await waitFor(() => expect(index.searches).toEqual(["ship", "terms"]));
  await act(async () => answer.arrive());
  await waitFor(() => expect(index.reads).toEqual(["Terms"]));
});

it("opens the first result when Enter comes before it", async () => {
  const assign = vi.fn();
  vi.stubGlobal("location", { ...window.location, assign });
  const index = slowIndex();
  open(index);
  type("review");
  fireEvent.keyDown(field(), { key: "Enter" });
  expect(assign).not.toHaveBeenCalled();
  await act(async () => index.listArrives());
  expect(assign).toHaveBeenCalledExactlyOnceWith("#Review");
});

it("forgets Enter when the words change", async () => {
  const assign = vi.fn();
  vi.stubGlobal("location", { ...window.location, assign });
  const index = slowIndex();
  open(index);
  type("review");
  fireEvent.keyDown(field(), { key: "Enter" });
  type("terms");
  await everything(index);
  expect(titles()).toEqual(["Terms"]);
  expect(assign).not.toHaveBeenCalled();
});

it("keeps the marked row when more rows come below it", async () => {
  const index = slowIndex();
  open(index);
  await act(async () => index.listArrives());
  type("review");
  fireEvent.keyDown(field(), { key: "ArrowDown" });
  const marked = () => screen.getByRole("option", { hidden: true, selected: true });
  expect(marked().textContent).toContain("Review on your phone");
  await everything(index);
  await waitFor(() => expect(titles()).toHaveLength(4));
  expect(marked().textContent).toContain("Review on your phone");
  expect(field().getAttribute("aria-activedescendant")).toBe(marked().id);
  type("term");
  expect(marked().textContent).toContain("Terms");
});

it("reports an index that does not load, and loads it again for the next words", async () => {
  const index = slowIndex();
  open(index);
  type("review");
  await act(async () => index.loading.engine.fail(new Error("404")));
  const status = screen.getByRole("status", { hidden: true });
  await waitFor(() => expect(status.textContent).toBe(labels.unavailable));
  expect(skeleton()).toBeNull();

  index.again();
  type("terms");
  await everything(index);
  await waitFor(() => expect(titles()).toEqual(["Terms"]));
  await waitFor(() => expect(status.textContent).toBe(""));
});

it("searches the same words again when the window is opened after a failure", async () => {
  const index = slowIndex();
  open(index);
  type("ship");
  await act(async () => index.loading.pages.fail(new Error("no connection")));
  const status = screen.getByRole("status", { hidden: true });
  await waitFor(() => expect(status.textContent).toBe(labels.unavailable));
  fireEvent.click(screen.getByText("Close"));

  index.again();
  await everything(index);
  fireEvent.click(screen.getByRole("button", { name: "Search" }));
  expect(status.textContent).toBe("");
  await waitFor(() => expect(screen.getAllByText("ship", { selector: "mark" })).toHaveLength(1));
});

it("loads the list of pages at once, and Pagefind when the pointer or the focus comes", () => {
  const { index } = slowIndex();
  render(<Search labels={labels} index={index} />);
  expect(index.pages).toHaveBeenCalledOnce();
  expect(index.engine).not.toHaveBeenCalled();
  const button = screen.getByRole("button", { name: "Search" });
  fireEvent.pointerEnter(button);
  expect(index.engine).toHaveBeenCalledTimes(1);
  fireEvent.focus(button);
  expect(index.engine).toHaveBeenCalledTimes(2);
  act(() => openDocsSearch());
  expect(index.engine).toHaveBeenCalledTimes(3);
});

it("loads Pagefind when the browser is idle", () => {
  const idle: (() => void)[] = [];
  vi.stubGlobal("requestIdleCallback", (run: () => void) => idle.push(run));
  vi.stubGlobal("cancelIdleCallback", () => {});
  const { index } = slowIndex();
  render(<Search labels={labels} index={index} />);
  expect(index.engine).not.toHaveBeenCalled();
  idle.pop()?.();
  expect(index.engine).toHaveBeenCalledOnce();
});

it("loads nothing ahead when the browser saves data", () => {
  const idle: (() => void)[] = [];
  vi.stubGlobal("requestIdleCallback", (run: () => void) => idle.push(run));
  Object.defineProperty(navigator, "connection", {
    configurable: true,
    value: { saveData: true },
  });
  const { index } = slowIndex();
  render(<Search labels={labels} index={index} />);
  Reflect.deleteProperty(navigator, "connection");
  expect(idle).toEqual([]);
  expect(index.pages).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Search" }));
  expect(index.pages).toHaveBeenCalledOnce();
  expect(index.engine).toHaveBeenCalledOnce();
});
