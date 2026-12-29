import { describe, expect, it } from "vite-plus/test";
import { type Answer, type Match, type Page, readResults, SHOWN, titleResults } from "./results";

const page = (title: string, more: Partial<Page> = {}): Page => ({
  id: title,
  title,
  href: `/${title}`,
  ...more,
});

/** A page whose text comes when the test says so. */
function match(of: Page, excerpt = "the <mark>review</mark> of") {
  let arrive = () => {};
  let fail = (_: Error) => {};
  let reads = 0;
  const text = new Promise<void>((resolve, reject) => {
    arrive = resolve;
    fail = reject;
  });
  text.catch(() => {});
  const result: Match = {
    id: of.id,
    data: async () => {
      reads++;
      await text;
      return { excerpt, sub_results: [] };
    },
  };
  return { ...result, arrive, fail, reads: () => reads };
}

/** Starts a search and keeps every list it shows. */
function search(query: string, pages: Page[], matches: Match[]) {
  const lists: Answer[] = [];
  const texts: string[] = [];
  const end = readResults(
    query,
    pages,
    matches,
    (id) => texts.push(id),
    (answer) => lists.push(answer),
  );
  return { lists, texts, end, titles: () => lists.at(-1)?.rows.map((row) => row.title) };
}
const turn = () => new Promise((resolve) => setTimeout(resolve, 0));

describe("titleResults", () => {
  it("lists the pages whose title begins with the words, the shortest title first", () => {
    const pages = [
      page("Review on your phone"),
      page("Hand off"),
      page("Review"),
      page("Rules of a review"),
      page("Review protocol", { internal: true }),
    ];
    expect(titleResults(pages, "review").map((row) => row.title)).toEqual([
      "Review",
      "Review on your phone",
    ]);
    expect(titleResults(pages, "")).toEqual([]);
  });

  it("lists no more than the window shows", () => {
    const pages = Array.from({ length: 30 }, (_, i) => page(`Review ${i}`));
    expect(titleResults(pages, "review")).toHaveLength(SHOWN);
  });
});

describe("readResults", () => {
  const titled = page("Review");
  const first = page("Ship gates");
  const second = page("Quick start");
  const internal = page("The editor", { internal: true });
  const internalTitled = page("Review protocol", { internal: true });
  const pages = [internal, titled, internalTitled, first, second];

  it("puts the pages about the internals last, whatever Pagefind ranks first", async () => {
    const matches = [internal, first, internalTitled, titled, second].map((p) => match(p));
    const run = search("review", pages, matches);
    for (const m of matches) m.arrive();
    await run.end;
    expect(run.titles()).toEqual(["Ship gates", "Quick start", "Review protocol", "The editor"]);
    expect(run.lists.at(-1)?.complete).toBe(true);
    expect(run.texts).toContain("Review");
  });

  it("shows a row after the rows above it, and moves none", async () => {
    const [a, b, c] = [match(first), match(second), match(internal)];
    const run = search("review", pages, [a, b, c]);
    c.arrive();
    b.arrive();
    await turn();
    // The first row has no text yet, so the others wait for it.
    expect(run.lists).toEqual([]);
    a.arrive();
    await run.end;
    const lists = run.lists.map((list) => list.rows.map((row) => row.title));
    expect(lists.at(-1)).toEqual(["Ship gates", "Quick start", "The editor"]);
    for (const list of lists) expect(lists.at(-1)?.slice(0, list.length)).toEqual(list);
  });

  it("shows the first row while the text of the next one is on its way", async () => {
    const [a, b] = [match(first), match(second)];
    const run = search("review", pages, [a, b]);
    a.arrive();
    await turn();
    expect(run.titles()).toEqual(["Ship gates"]);
    expect(run.lists.at(-1)?.complete).toBe(false);
    b.arrive();
    await run.end;
    expect(run.titles()).toEqual(["Ship gates", "Quick start"]);
  });

  it("reads one more page for each page that has none of the words", async () => {
    const many = Array.from({ length: 20 }, (_, i) => page(`Page ${i}`));
    const matches = many.map((p, i) => match(p, i === 3 ? "<mark>r</mark>" : undefined));
    const run = search("review", many, matches);
    expect(matches.filter((m) => m.reads() > 0)).toHaveLength(SHOWN);
    for (const m of matches) m.arrive();
    await run.end;
    expect(matches.filter((m) => m.reads() > 0)).toHaveLength(SHOWN + 1);
    expect(run.titles()).toEqual([0, 1, 2, 4, 5, 6, 7, 8, 9, 10, 11, 12].map((i) => `Page ${i}`));
  });

  it("finds nothing when no page has the words", async () => {
    const matches = [first, second].map((p) => match(p, "<mark>r</mark>"));
    const run = search("rrrzzz", pages, matches);
    for (const m of matches) m.arrive();
    await run.end;
    expect(run.lists).toEqual([{ query: "rrrzzz", rows: [], complete: true }]);
  });

  it("fails when a text does not load", async () => {
    const [a, b] = [match(first), match(second)];
    const run = search("review", pages, [a, b]);
    a.arrive();
    b.fail(new Error("no connection"));
    await expect(run.end).rejects.toThrow("no connection");
    expect(run.titles()).toEqual(["Ship gates"]);
  });
});
