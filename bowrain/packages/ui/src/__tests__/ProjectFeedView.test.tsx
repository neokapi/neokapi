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
import type { ApiAdapter } from "../api/adapter";
import { ProjectFeedView } from "../project-feed/ProjectFeedView";
import { feedEveryKind, feedFolded } from "../project-feed/fixtures";

function renderFeed(
  listProjectFeed: ApiAdapter["listProjectFeed"],
  handlers: {
    onOpenLink?: ReturnType<typeof vi.fn>;
    onOpenLanguage?: ReturnType<typeof vi.fn>;
  } = {},
) {
  const adapter = { listProjectFeed } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const onOpenLink = handlers.onOpenLink ?? vi.fn();
  const onOpenLanguage = handlers.onOpenLanguage ?? vi.fn();
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <ProjectFeedView
          workspace="acme"
          projectId="p1"
          onOpenLink={onOpenLink}
          onOpenLanguage={onOpenLanguage}
        />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { onOpenLink, onOpenLanguage };
}

function cards(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[data-slot="feed-card"]'));
}

describe("ProjectFeedView", () => {
  it("shows a card per entry with who did what", async () => {
    renderFeed(vi.fn().mockResolvedValue({ entries: feedEveryKind }));
    await waitFor(() => expect(cards()).toHaveLength(feedEveryKind.length));
    const text = cards().map((c) => c.textContent ?? "");
    expect(text[0]).toContain("Ada Lindqvist pushed 40 blocks to main");
    // As in git, the member an agent worked for is the author and the agent a
    // co-author.
    expect(text.find((t) => t.includes("claude-code"))).toContain(
      "Ada Lindqvist proposed 6 term rules",
    );
    expect(text.find((t) => t.includes("claude-code"))).toContain("Co-authored by claude-code");
    expect(text.find((t) => t.includes("Convergence"))).toContain(
      "drafted 40 translations in 2 languages",
    );
    expect(text.find((t) => t.includes("content memory"))).toContain("+3 more");
    expect(screen.getByText("Today")).toBeTruthy();
  });

  it("opens a card's link, and a language chip's deck", async () => {
    const { onOpenLink, onOpenLanguage } = renderFeed(
      vi.fn().mockResolvedValue({ entries: feedEveryKind }),
    );
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    await userEvent.click(screen.getByText(/pushed 40 blocks/));
    expect(onOpenLink).toHaveBeenCalledWith(expect.objectContaining({ id: "e-push" }));
    const chip = Array.from(
      document.querySelectorAll<HTMLElement>('[data-slot="feed-chip-link"]'),
    ).find((el) => el.textContent?.includes("French"));
    expect(chip).toBeTruthy();
    await userEvent.click(chip!);
    expect(onOpenLanguage).toHaveBeenCalledWith("fr");
  });

  it("folds one actor's runs into one card and leaves out quiet runs", async () => {
    renderFeed(vi.fn().mockResolvedValue({ entries: feedFolded }));
    await waitFor(() => expect(cards()).toHaveLength(1));
    expect(cards()[0].textContent).toContain("Convergence ran 3 times");
    await userEvent.click(screen.getByRole("button", { name: /Show 2 more/ }));
    expect(cards()[0].textContent).toContain("drafted 7 translations");
  });

  it("asks the server for the kinds a filter selects", async () => {
    const list = vi.fn().mockResolvedValue({ entries: feedEveryKind });
    renderFeed(list);
    await waitFor(() => expect(cards().length).toBeGreaterThan(0));
    await userEvent.click(document.querySelector('[data-slot="feed-filter-push"]') as HTMLElement);
    await waitFor(() =>
      expect(list).toHaveBeenLastCalledWith(
        "acme",
        "p1",
        expect.objectContaining({ kinds: ["push"] }),
      ),
    );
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
    expect(text).toContain("1 source approval sent for review");
    expect(text).not.toContain("synced the repository");
  });

  it("says when the project has no activity", async () => {
    renderFeed(vi.fn().mockResolvedValue({ entries: [] }));
    expect(await screen.findByText("No activity yet")).toBeTruthy();
  });

  it("asks for a period and axis values, names them in UTC, and offers the way out", async () => {
    const listProjectFeed = vi.fn().mockResolvedValue({ entries: [] });
    const onClear = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <ApiProvider adapter={{ listProjectFeed } as unknown as ApiAdapter}>
          <ProjectFeedView
            workspace="acme"
            projectId="p1"
            since="2026-12-07T00:00:00Z"
            until="2026-12-08T00:00:00Z"
            coordinates={{ product: "northsea" }}
            onClearNarrowing={onClear}
          />
        </ApiProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByText("Nothing matches these filters")).toBeTruthy();
    expect(listProjectFeed).toHaveBeenCalledWith(
      "acme",
      "p1",
      expect.objectContaining({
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
    await userEvent.click(screen.getByRole("button", { name: "Show all activity" }));
    expect(onClear).toHaveBeenCalled();
  });
});
