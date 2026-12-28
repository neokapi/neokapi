import { createMemoryHistory } from "@tanstack/react-router";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { createBowrainRouter } from "../routes";
import { AppPage, type AppPageProps } from "./AppPage";
import { sampleApi } from "./sample-workspace";
import limits from "./page-words.json";

// Every page of the web app has a story that draws the page itself, so somebody
// sees the whole page before it ships. And no page grows into a page of
// explanations: its sentences are counted.

/** How many words in sentences a page may show. page-words.json lists the pages with more. */
const LIMIT = 20;

const files = import.meta.glob<Record<string, unknown>>("../**/*.stories.tsx", { eager: true });

/** The page stories: "Review / OneProject" and what the story draws. */
const stories = Object.values(files).flatMap(({ default: meta, ...exported }) => {
  const { component, title } = meta as { component?: unknown; title: string };
  if (component !== AppPage) return [];
  return Object.entries(exported).map(([name, story]) => ({
    id: `${title.replace("Pages/", "")} / ${name}`,
    args: (story as { args: AppPageProps }).args,
  }));
});

/** The words of a page that are in sentences: a text of eight words or more. */
function wordsInSentences(root: ParentNode): number {
  let words = 0;
  for (const el of root.querySelectorAll<HTMLElement>("p, li, dd, td, div, span, label, h1, h2")) {
    const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent?.trim());
    const inner = el.parentElement?.closest<HTMLElement>("[data-counted]");
    if (!own || inner || el.closest(".sr-only, pre, textarea")) continue;
    el.dataset.counted = "";
    const count = el.textContent!.split(/\s+/).filter(Boolean).length;
    if (count >= 8) words += count;
  }
  return words;
}

describe("the pages of the web app", () => {
  it("each have a story", () => {
    const router = createBowrainRouter(
      { queryClient: new QueryClient(), api: sampleApi() },
      { history: createMemoryHistory({ initialEntries: ["/"] }) },
    );
    const drawn = new Set(
      stories.map(({ args }) => {
        const { pathname } = new URL(args.path, "https://acme.example");
        const [, , found] = router.getMatchedRoutes(pathname);
        return found?.id;
      }),
    );
    const missing = Object.values(router.routesById)
      .filter((r) => r.options.component && !r.children && !drawn.has(r.id))
      .map((r) => r.id);
    expect(missing).toEqual([]);
  });
});

describe("the sentences of a page", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it.each(stories)("$id stays within its number of words", async ({ id, args }) => {
    // Some parts of a page read an address of the server itself. Here there is none.
    vi.stubGlobal("fetch", async () => new Response("", { status: 404 }));
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    render(<AppPage {...args} queryClient={queryClient} />);
    // The page is complete when no request runs and its text has stayed the same.
    let text = "";
    for (let same = 0, polls = 0; same < 4; polls++) {
      await act(() => new Promise((resolve) => setTimeout(resolve, 25)));
      const now = document.body.textContent!;
      same = now !== "" && now === text && queryClient.isFetching() === 0 ? same + 1 : 0;
      text = now;
      expect(polls, `"${id}" does not come to rest`).toBeLessThan(200);
    }
    const page =
      document.querySelector('[role="dialog"]') ?? document.querySelector("main") ?? document.body;
    const words = wordsInSentences(page);
    const known = (limits as Record<string, number>)[id];
    if (known === undefined) {
      expect(
        words,
        `Words in sentences on "${id}". Show a fact, a label or a help link.`,
      ).toBeLessThanOrEqual(LIMIT);
    } else {
      expect(
        words,
        `Words in sentences on "${id}". Shorten the page; do not raise its number.`,
      ).toBeLessThanOrEqual(known);
      expect(
        words,
        `"${id}" got shorter. Write its number in page-words.json, or take it out at ${LIMIT}.`,
      ).toBe(known);
    }
  });
});
