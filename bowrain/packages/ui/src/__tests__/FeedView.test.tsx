import { describe, it, expect, vi } from "vite-plus/test";

// The fixtures stamp entries minutes before now, when they are imported, and
// the feed groups them by day: run near midnight, "Today" became "Yesterday".
// The clock is pinned to midday before the fixtures load. Only Date is faked,
// so waitFor's timers still run.
vi.hoisted(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-06-15T12:00:00Z"));
});
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import type { FeedEntry, FeedQuery } from "@neokapi/bowrain-client";
import type { ApiAdapter } from "../api/adapter";
import type { FeedTarget } from "../project-feed/FeedCard";
import { FeedView, type FeedViewProps } from "../project-feed/FeedView";
import { feedEveryKind, feedFolded } from "../project-feed/fixtures";

function renderFeed(listFeed: ApiAdapter["listFeed"], props: Partial<FeedViewProps> = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={{ listFeed } as unknown as ApiAdapter}>
        <FeedView
          workspace="acme"
          heading={<h2>What changed</h2>}
          link={(to, p) => <a href={`#${addressOf(to)}`} {...p} />}
          {...props}
        />
      </ApiProvider>
    </QueryClientProvider>,
  );
}

const addressOf = ({ entry, text, locale, show }: FeedTarget) =>
  [entry.id, text?.place.block, locale, show].filter(Boolean).join("/");

const shows = (entries: FeedEntry[]) => vi.fn().mockResolvedValue({ entries });

function cards(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[data-slot="feed-card"]'));
}

const card = (entry: string) =>
  document.querySelector<HTMLElement>(`a[href="#${entry}"]`)!.closest("article")!;

describe("FeedView", () => {
  it("shows a card per entry with who did what", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards()).toHaveLength(feedEveryKind.length));
    expect(card("e-push").textContent).toContain("Ada Lindqvist pushed 40 blocks");
    // As in git, the member an agent worked for is the author and the agent a
    // co-author.
    expect(card("e-context").textContent).toContain("Ada Lindqvist suggested 6 term rules");
    expect(card("e-context").textContent).toContain("Co-authored by claude-code");
    const removed = card("e-context-removed").textContent;
    expect(removed).toContain("Sam Okafor dropped 1 voice rule");
    expect(removed).toContain("Avoid “synergy”");
    expect(removed).toContain("The partner pages use this word on purpose.");
    expect(card("e-context").textContent).toContain(
      "Write “content memory”, not “translation memory”",
    );
    expect(card("e-context").textContent).toContain("and 3 more");
    expect(card("e-run").textContent).toContain("Bowrain drafted 40 translations in 2 languages");
    expect(screen.getByText("Today")).toBeTruthy();
  });

  it("shows an agent without a name beside the member it worked for", async () => {
    const named = feedEveryKind.find((e) => e.id === "e-context")!;
    renderFeed(shows([{ ...named, actor: { ...named.actor, name: "" } }]));
    await waitFor(() => expect(cards()).toHaveLength(1));
    expect(card("e-context").textContent).toContain("Ada Lindqvist suggested 6 term rules");
    expect(card("e-context").textContent).toContain("Co-authored by an agent");
  });

  it("names the project of an entry where it shows several", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    expect(card("e-push").textContent).toContain("Help Center");
    // An entry of no project is about what the workspace shares.
    expect(card("e-context").textContent).toContain("Whole workspace");
  });

  it("leaves the project out where one is picked, and asks for that one", async () => {
    const list = shows(feedEveryKind);
    renderFeed(list, { projectId: "p-help" });
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    expect(card("e-push").textContent).not.toContain("Help Center");
    expect(card("e-context").textContent).toContain("Whole workspace");
    expect(list).toHaveBeenCalledWith("acme", expect.objectContaining({ project: "p-help" }));
  });

  it("shows the texts somebody worked on, with what they changed marked", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    const [changed, approved] = Array.from(
      card("e-review").querySelectorAll<HTMLElement>('[data-slot="feed-text"]'),
    );
    expect(changed.getAttribute("href")).toBe("#e-review/u-1");
    expect(changed.textContent).toContain("Your subscription renews");
    expect(Array.from(changed.querySelectorAll("del")).map((e) => e.textContent)).toContain(
      "fornyer",
    );
    expect(Array.from(changed.querySelectorAll("ins")).map((e) => e.textContent)).toContain(
      "fornyes",
    );
    // A placeholder is drawn by its name.
    expect(approved.textContent).toContain("count");
    expect(approved.querySelector("ins")).toBeNull();
    expect(card("e-review").textContent).toContain("and 151 more");
    // Work on the source text shows that text alone.
    expect(card("e-source").textContent).toContain("Sam Okafor changed 1 block in English");
    expect(card("e-source").textContent).toContain("You can change your plan at any time");
  });

  it("says what a change does, without its name", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    const said = card("e-changeset").textContent;
    expect(said).toContain("Sam Okafor put a change into effect");
    expect(said).toContain("Avoid “log in”");
    expect(said).toContain("Write “cart”, not “basket”");
    expect(said).not.toContain("Checkout terms");
  });

  it("shows the texts of a push, the change in one marked, and the way to the others", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    const texts = card("e-push").querySelectorAll('[data-slot="feed-text"]');
    expect([...texts].map((x) => x.getAttribute("href"))).toEqual([
      "#e-push/trial",
      "#e-push/invoice",
    ]);
    expect(texts[0].querySelector("ins")?.textContent).toBe("30");
    expect(texts[0].querySelector("del")?.textContent).toBe("14");
    expect(texts[1].querySelector("ins")).toBeNull();
    const more = card("e-push").querySelector('[data-slot="feed-more"]')!;
    expect(more.textContent).toBe("and 38 more");
    expect(more.getAttribute("href")).toBe("#e-push");
  });

  it("puts the pushes of a day on one card, which opens to each", async () => {
    const first = feedEveryKind.find((e) => e.id === "e-push")!;
    const push = (hours: number, over: Partial<FeedEntry>): FeedEntry => ({
      ...first,
      id: `p${hours}`,
      at: new Date(Date.now() - hours * 3_600_000).toISOString(),
      counts: { files: 1, blocks: 1 },
      ...over,
    });
    const [trial, invoice] = first.texts!;
    renderFeed(
      shows([
        push(1, { texts: [invoice] }),
        push(2, { counts: { files: 0, blocks: 0 }, texts: undefined }),
        push(3, { texts: [trial] }),
        push(4, { counts: { files: 0, blocks: 0, files_removed: 2 }, texts: undefined }),
      ]),
    );
    await waitFor(() => expect(cards()).toHaveLength(1));
    const [day] = cards();
    expect(day.textContent).toContain("Ada Lindqvist pushed 3 times, 2 blocks");
    expect(day.textContent).toContain("2 files removed");
    expect(day.textContent).not.toContain("1 file");
    expect(
      [...day.querySelectorAll('[data-slot="feed-text"]')].map((x) => x.getAttribute("href")),
    ).toEqual(["#p1/trial", "#p1/invoice"]);
    expect(day.querySelector('[data-slot="feed-open"]')).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show each push" }));
    expect(
      [...day.querySelectorAll('[data-slot="feed-earlier"]')].map((a) => [
        a.getAttribute("href"),
        a.textContent,
      ]),
    ).toEqual([
      ["#p1", "1 block"],
      ["#p3", "1 block"],
      ["#p4", "2 files removed"],
    ]);
  });

  it("counts the pushes of the last day that are on no page yet", async () => {
    const push = (id: string, hoursAgo: number, over: Partial<FeedEntry> = {}): FeedEntry => ({
      ...feedEveryKind[0],
      id,
      at: new Date(Date.now() - hoursAgo * 3_600_000).toISOString(),
      counts: { files: 1, blocks: 2 },
      ...over,
    });
    const other = { id: "u-bo", kind: "person" as const, name: "Bo" };
    const list = vi.fn(async (_ws: string, q?: FeedQuery) =>
      q?.kinds
        ? { entries: [push("b", 2), push("c", 3), push("bo", 4, { actor: other })] }
        : { entries: [push("a", 1)], next_cursor: "2" },
    );
    renderFeed(list as unknown as ApiAdapter["listFeed"]);
    await waitFor(() =>
      expect(cards()[0]?.textContent).toContain("Ada Lindqvist pushed 3 times, 6 blocks"),
    );
    // Somebody else's push is on its own page.
    expect(cards()).toHaveLength(1);
    const midnight = new Date();
    midnight.setHours(0, 0, 0, 0);
    expect(list).toHaveBeenLastCalledWith(
      "acme",
      expect.objectContaining({ kinds: ["push"], cursor: "2", since: midnight.toISOString() }),
    );
    expect(screen.getByRole("button", { name: "Show older" })).toBeTruthy();
  });

  it("names the one language of a run once", async () => {
    const run = feedEveryKind.find((e) => e.id === "e-run")!;
    const standing = run.standing!.slice(1);
    renderFeed(
      shows([{ ...run, locales: ["de"], standing, counts: { locales: 1, produced: 10 } }]),
    );
    await waitFor(() => expect(cards()).toHaveLength(1));
    expect(cards()[0].textContent?.match(/German/g)).toHaveLength(1);
  });

  it("opens an entry, and a language of a run", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    const german = card("e-run").querySelector('a[data-slot="feed-language"][href="#e-run/de"]');
    expect(german?.textContent).toBe("German 10");
  });

  it("says what a decision led to, each number a link to its texts", async () => {
    renderFeed(shows(feedEveryKind));
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    const line = card("e-context-approved").querySelector('[data-slot="feed-led-to"]')!;
    expect(line.textContent).toBe("42 blocks checked, 9 drafted again, 3 wait for you");
    expect([...line.querySelectorAll("a")].map((a) => a.getAttribute("href"))).toEqual([
      "#e-context-approved/checked",
      "#e-context-approved/drafted",
      "#e-context-approved/waiting",
    ]);
    expect(card("e-context").querySelector('[data-slot="feed-led-to"]')).toBeNull();
  });

  it("leaves out of the line what a decision did not lead to", async () => {
    const decided = feedEveryKind.find((e) => e.led_to)!;
    renderFeed(shows([{ ...decided, led_to: { checked: 1 } }]));
    await waitFor(() => expect(cards()).toHaveLength(1));
    expect(cards()[0].querySelector('[data-slot="feed-led-to"]')?.textContent).toBe(
      "1 block checked",
    );
  });

  it("says of a decision without numbers that later ones have them", async () => {
    const decided = feedEveryKind.find((e) => e.led_to)!;
    renderFeed(shows([{ ...decided, led_to: { checked: 0, uncounted: true } }]));
    await waitFor(() => expect(cards()).toHaveLength(1));
    const line = cards()[0].querySelector('[data-slot="feed-led-to"]')!;
    expect(line.textContent).toBe("Checked with later changes");
    expect(line.querySelector("a")).toBeNull();
  });

  it("draws no link for what the host has no page for", async () => {
    renderFeed(shows(feedEveryKind), { link: () => null });
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    expect(document.querySelector("a")).toBeNull();
    expect(cards()[0].textContent).toContain("Ada Lindqvist pushed 40 blocks");
  });

  it("folds one actor's runs into one card and leaves out quiet runs", async () => {
    renderFeed(shows(feedFolded));
    await waitFor(() => expect(cards()).toHaveLength(1));
    expect(cards()[0].textContent).toContain("Bowrain drafted 23 translations in 2 languages");
    await userEvent.click(screen.getByRole("button", { name: "2 earlier" }));
    expect(cards()[0].textContent).toContain("drafted 7 translations in German");
  });

  it("asks the server for the kinds a filter selects", async () => {
    const list = shows(feedEveryKind);
    renderFeed(list);
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    await userEvent.click(screen.getByRole("button", { name: "Filter" }));
    await userEvent.click(document.querySelector('[data-slot="feed-filter-push"]') as HTMLElement);
    await waitFor(() =>
      expect(list).toHaveBeenLastCalledWith("acme", expect.objectContaining({ kinds: ["push"] })),
    );
    expect(screen.getByRole("button", { name: "1 filter", hidden: true })).toBeTruthy();
  });

  it("counts the source approvals a push sent for review, and their answers", async () => {
    const at = new Date().toISOString();
    renderFeed(
      vi.fn().mockResolvedValue({
        entries: [
          {
            id: "e-push-src",
            kind: "push",
            at,
            actor: { id: "u-ada", kind: "person", name: "Ada Lindqvist" },
            counts: { files: 1, blocks: 4, source_proposed: 2 },
            stream: "main",
            link: { screen: "stream", id: "push-9", stream: "main" },
          },
          {
            id: "e-review-src",
            kind: "review_summary",
            at,
            actor: { id: "u-bo", kind: "person", name: "Bo Berg" },
            counts: { source_accepted: 1, source_declined: 1 },
            locales: ["en"],
            stream: "main",
            link: { screen: "review_deck", locale: "en", stream: "main" },
          },
        ],
      }),
    );
    await waitFor(() => expect(cards()).toHaveLength(2));
    const [push, review] = cards().map((c) => c.textContent ?? "");
    expect(push).toContain("2 source approvals sent for review");
    expect(review).toContain(
      "Bo Berg accepted 1 source approval and declined 1 source approval in English",
    );
    expect(review).toContain("Source accepted 1");
    expect(review).toContain("Source declined 1");
  });

  it("counts a text that somebody changed and then approved once", async () => {
    renderFeed(
      vi.fn().mockResolvedValue({
        entries: [
          {
            ...feedEveryKind.find((e) => e.id === "e-review")!,
            counts: { edited: 1, approved: 2 },
            text_count: 2,
          },
        ],
      }),
    );
    await waitFor(() => expect(cards()).toHaveLength(1));
    const [review] = cards().map((c) => c.textContent ?? "");
    expect(review).toContain("Ada Lindqvist reviewed 2 translations in Norwegian Bokmål");
    expect(review).not.toContain("more");
  });

  it("says a push that stored nothing sent source approvals for review", async () => {
    renderFeed(
      vi.fn().mockResolvedValue({
        entries: [
          {
            id: "e-push-review-only",
            kind: "push",
            at: new Date().toISOString(),
            actor: { id: "u-ada", kind: "person", name: "Ada Lindqvist" },
            counts: { source_proposed: 1 },
            stream: "main",
            link: { screen: "stream", id: "push-10", stream: "main" },
          },
        ],
      }),
    );
    await waitFor(() => expect(cards()).toHaveLength(1));
    const text = cards()[0].textContent ?? "";
    expect(text).toContain("Ada Lindqvist sent 1 source approval for review");
    expect(text).not.toContain("synced the repository");
  });

  it("says when nothing has changed", async () => {
    renderFeed(vi.fn().mockResolvedValue({ entries: [] }));
    expect(await screen.findByText("Nothing has changed yet")).toBeTruthy();
  });

  it("asks for a period and axis values, names them in UTC, and offers the way out", async () => {
    const list = shows([]);
    const onClear = vi.fn();
    renderFeed(list, {
      projectId: "p1",
      since: "2026-12-07T00:00:00Z",
      until: "2026-12-08T00:00:00Z",
      coordinates: { product: "northsea" },
      onClearNarrowing: onClear,
    });
    expect(await screen.findByText("Nothing matches these filters")).toBeTruthy();
    expect(list).toHaveBeenCalledWith(
      "acme",
      expect.objectContaining({
        project: "p1",
        since: "2026-12-07T00:00:00Z",
        until: "2026-12-08T00:00:00Z",
        coordinates: { product: "northsea" },
      }),
    );
    // A one-day period reads as that day, not as the day after it too.
    const period = document.querySelector('[data-slot="feed-period"]')!;
    expect(period.textContent).toContain("7");
    expect(period.textContent).not.toContain("8");
    expect(screen.getByText("product: northsea")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Show everything" }));
    expect(onClear).toHaveBeenCalled();
  });
});
