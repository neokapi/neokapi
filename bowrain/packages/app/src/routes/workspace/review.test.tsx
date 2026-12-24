// @vitest-environment jsdom
import type { ReactNode } from "react";
import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { ApiProvider, RestApiAdapter, type Answered } from "@neokapi/ui";
import type { QueueCounts, QueueEntry, QueuePage } from "@neokapi/project-screens";
import { projectSearch } from "../project-scope";
import { reviewSearch } from "./review-address";
import { ReviewRoute } from "./review";

/** The pane of an item, down to its answers. What a pane draws is tested with it. */
vi.mock("./review-entry", () => ({
  ReviewEntry: ({
    entry,
    waits,
    onAnswered,
    gone,
  }: {
    entry: QueueEntry;
    waits: boolean;
    onAnswered: (a: Answered) => void;
    gone: ReactNode;
  }) => (
    <section aria-label="Open item" data-waits={waits}>
      <h2>{`${entry.kind}:${entry.id}`}</h2>
      {entry.kind === "conflict" && !entry.conflict && gone}
      {(["decided", "moved", "later"] as const).map((outcome) => (
        <button key={outcome} onClick={() => onAnswered({ outcome, message: `${outcome} it` })}>
          {outcome}
        </button>
      ))}
    </section>
  ),
}));

const change: QueueEntry = { id: "cs-1", kind: "change", line: "Avoid “store”" };
const translation = (n: number, project = "p1"): QueueEntry => ({
  id: `u-${n}::de`,
  kind: "translation",
  project,
  stream: "main",
  block_id: `u-${n}`,
  locale: "de",
  line: `Text ${n}`,
});
const conflict: QueueEntry = {
  id: "cf-1",
  kind: "conflict",
  project: "p1",
  stream: "main",
  line: "Pay by card.",
  conflict: { field: "removed", server_runs: [{ text: "Pay by card." }], revision: "r1+" },
};
const counts: QueueCounts = {
  kinds: [
    { kind: "change", waiting: 1 },
    { kind: "translation", waiting: 3 },
  ],
  languages: [{ locale: "de", waiting: 3 }],
};

/** The page at `address`, over a server that answers the queue's pages by cursor. */
function openAt(address: string, pages: Record<string, Partial<QueuePage>>) {
  const asked: URLSearchParams[] = [];
  const api = new RestApiAdapter("", null, async (url) => {
    const { pathname, searchParams } = new URL(url, "http://server");
    if (!pathname.endsWith("/review/queue")) return Response.json({ entries: [] });
    asked.push(searchParams);
    return Response.json({ counts, entries: [], ...pages[searchParams.get("cursor") ?? ""] });
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme" } }),
    component: Outlet,
  });
  const review = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/review",
    validateSearch: (s: Record<string, unknown>) => ({ ...projectSearch(s), ...reviewSearch(s) }),
    component: ReviewRoute,
  });
  const router = createRouter({
    routeTree: root.addChildren([review]),
    history: createMemoryHistory({ initialEntries: [address] }),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api}>
        <RouterProvider router={router as never} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  const search = () => router.state.location.search as Record<string, unknown>;
  return { asked, search };
}

const opened = () => screen.findByRole("region", { name: "Open item" });
const press = async (name: string) =>
  userEvent.click(within(await opened()).getByRole("button", { name }));

describe("the review page", () => {
  it("opens the first item, and its address names it with its project", async () => {
    const { search } = openAt("/acme/review?kind=translation", {
      "": { entries: [translation(1, "p2"), translation(2)] },
    });
    expect(await opened()).toHaveTextContent("translation:u-1::de");
    await waitFor(() =>
      expect(search()).toEqual({ kind: "translation", item: "translation:u-1::de", of: "p2" }),
    );
  });

  it("asks for one document's items only where a project is picked", async () => {
    const all = openAt("/acme/review?document=a.md", { "": { entries: [change] } });
    await opened();
    expect(all.asked[0].get("document")).toBeNull();
    const one = openAt("/acme/review?project=p1&document=a.md", { "": { entries: [change] } });
    await waitFor(() => expect(one.asked[0]?.get("document")).toBe("a.md"));
    expect(one.asked[0].get("project")).toBe("p1");
  });

  it("opens what the address names, though the queue does not hold it", async () => {
    openAt("/acme/review?item=translation:u-9::de&of=p1", { "": { entries: [translation(1)] } });
    const pane = await opened();
    expect(pane).toHaveTextContent("translation:u-9::de");
    expect(pane).toHaveAttribute("data-waits", "false");
  });

  it("reads on for a change that a later page can hold, each page once", async () => {
    const many = (from: number) =>
      Array.from({ length: 50 }, (_, i): QueueEntry => ({ ...change, id: `cs-${from + i}` }));
    const { asked } = openAt("/acme/review?item=change:cs-101", {
      "": { entries: many(0), next: "2" },
      "2": { entries: many(50), next: "3" },
      "3": { entries: many(100), next: "4" },
      "4": { entries: [translation(1)] },
    });
    await waitFor(async () => expect(await opened()).toHaveAttribute("data-waits", "true"));
    expect(await opened()).toHaveTextContent("change:cs-101");
    expect(asked.map((q) => q.get("cursor"))).toEqual([null, "2", "3"]);
  });

  // The queue holds all there is to read of a conflict, and lists it after the
  // changes and the suggestions.
  it("reads on for a conflict until the queue lists a later kind", async () => {
    const { asked } = openAt("/acme/review?item=conflict:cf-1&of=p1", {
      "": { entries: [change], next: "2" },
      "2": { entries: [{ ...conflict, id: "cf-9" }], next: "3" },
      "3": { entries: [conflict, translation(1)] },
    });
    await waitFor(async () => expect(await opened()).toHaveAttribute("data-waits", "true"));
    expect(await opened()).toHaveTextContent("conflict:cf-1");
    expect(asked.map((q) => q.get("cursor"))).toEqual([null, "2", "3"]);
  });

  it("says that a conflict is settled once the queue has listed them all", async () => {
    openAt("/acme/review?item=conflict:cf-1&of=p1", {
      "": { entries: [change], next: "2" },
      "2": { entries: [translation(1)], next: "3" },
    });
    expect(await opened()).toHaveTextContent("conflict:cf-1");
    await waitFor(async () => expect(await opened()).toHaveTextContent(/no longer waits/));
  });

  it("asks for a page once, though the list and the address both want it", async () => {
    const { asked } = openAt("/acme/review?item=change:cs-2", {
      "": { entries: [change], next: "2" },
      "2": { entries: [{ ...change, id: "cs-2" }, translation(1)] },
    });
    await waitFor(async () => expect(await opened()).toHaveAttribute("data-waits", "true"));
    expect(asked.map((q) => q.get("cursor"))).toEqual([null, "2"]);
  });

  it("takes a decided item out, counts it off, and opens the next one", async () => {
    const { asked } = openAt("/acme/review", { "": { entries: [translation(1), translation(2)] } });
    await press("decided");
    await waitFor(async () => expect(await opened()).toHaveTextContent("translation:u-2::de"));
    expect(document.querySelector('[data-id="u-1::de"]')).toBeNull();
    expect(screen.getByText("decided it")).toBeInTheDocument();
    expect(document.querySelector('[data-slot="review-filters"]')).toHaveTextContent(
      "Translations2",
    );
    // A translation's answer settles no other item, so the queue is not read again.
    expect(asked).toHaveLength(1);
  });

  it.each([change, conflict])(
    "reads the queue again after an answer that can settle other items: $kind",
    async (entry) => {
      const { asked } = openAt("/acme/review", { "": { entries: [entry, translation(1)] } });
      await press("decided");
      await waitFor(() => expect(asked.length).toBeGreaterThan(1));
    },
  );

  it("puts an item off and brings it back, and records nothing", async () => {
    const { asked } = openAt("/acme/review", { "": { entries: [translation(1), translation(2)] } });
    await press("later");
    await waitFor(async () => expect(await opened()).toHaveTextContent("translation:u-2::de"));
    expect(document.querySelector('[data-id="u-1::de"]')).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show 1 left for later" }));
    await waitFor(() => expect(document.querySelector('[data-id="u-1::de"]')).toBeInTheDocument());
    expect(asked).toHaveLength(1);
  });

  it("drops the open item with the filter it was listed under", async () => {
    const { search } = openAt("/acme/review?item=change:cs-1", {
      "": { entries: [change, translation(1)] },
    });
    await opened();
    const filters = document.querySelector<HTMLElement>('[data-slot="review-filters"]')!;
    await userEvent.click(within(filters).getByText("Translations"));
    await waitFor(() => expect(search().kind).toBe("translation"));
    expect(search().item).not.toBe("translation:cs-1");
  });
});
