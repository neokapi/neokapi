import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { FeedLedText, FeedLedToPage } from "@neokapi/bowrain-client";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";
import { FeedLedToView, type FeedLedToViewProps } from "../project-feed/FeedLedToView";
import { feedEveryKind } from "../project-feed/fixtures";

const led = { checked: 120, drafted: 1 };
const text = (n: number): FeedLedText => ({
  project: { id: "p-help", name: "Help Center" },
  stream: "main",
  place: { doc: "billing.md", block: `u-${n}`, edition: "nb" },
  locale: "nb",
  source: [{ text: `Text ${n}` }],
  text: [{ text: `Tekst ${n}` }],
});

function draw(props: Partial<FeedLedToViewProps> = {}) {
  // The server lists the first hundred of the texts it checked.
  const getFeedLedTo = vi.fn<ApiAdapter["getFeedLedTo"]>(
    async (_ws, _entry, { show, limit = 50, offset = 0 }): Promise<FeedLedToPage> => {
      const all = Array.from({ length: Math.min(100, led[show as "checked"] ?? 0) }, (_, i) =>
        text(i),
      );
      return {
        led_to: led,
        total: led[show as "checked"] ?? 0,
        items: all.slice(offset, offset + limit),
      };
    },
  );
  const onShow = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={{ getFeedLedTo } as unknown as ApiAdapter}>
        <FeedLedToView
          workspace="acme"
          entryId="e-1"
          show="checked"
          onShow={onShow}
          link={({ project, place }, p) => <a href={`#${project.id}/${place.block}`} {...p} />}
          onBack={() => {}}
          {...props}
        />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { getFeedLedTo, onShow };
}

const rows = () => screen.queryAllByRole("listitem");

describe("the texts a decision led to", () => {
  it("lists them with their place, and says how many of them it lists", async () => {
    const { getFeedLedTo } = draw();
    await waitFor(() => expect(rows()).toHaveLength(50));
    expect(rows()[0]).toHaveTextContent("Help Center · billing.md · Norwegian Bokmål");
    expect(within(rows()[0]).getByRole("link")).toHaveAttribute("href", "#p-help/u-0");
    await userEvent.click(screen.getByRole("button", { name: "Show more" }));
    await waitFor(() => expect(rows()).toHaveLength(100));
    await userEvent.click(screen.getByRole("button", { name: "Show more" }));
    expect(await screen.findByText("100 of 120 listed")).toBeInTheDocument();
    expect(getFeedLedTo.mock.calls.map(([, , q]) => q.offset)).toEqual([0, 50, 100]);
  });

  it("leads from one number to another, and offers none that counts nothing", async () => {
    const { onShow } = draw();
    await userEvent.click(await screen.findByRole("button", { name: /^Drafted again ?1$/ }));
    expect(onShow).toHaveBeenCalledWith("drafted");
    expect(screen.getByRole("button", { name: /^Waiting for you/ })).toBeDisabled();
  });

  it("names no project where one is picked, and shows the decision when the feed holds it", async () => {
    const { getFeedLedTo } = draw({
      projectId: "p-help",
      show: "drafted",
      entry: feedEveryKind.find((e) => e.led_to),
    });
    await waitFor(() => expect(rows()).toHaveLength(1));
    expect(rows()[0]).not.toHaveTextContent("Help Center");
    expect(getFeedLedTo.mock.calls[0][2]).toMatchObject({ show: "drafted", project: "p-help" });
    expect(document.querySelector('[data-slot="feed-card"]')).toHaveTextContent("Sam Okafor");
    // The numbers stand on the page already.
    expect(document.querySelector('[data-slot="feed-led-to"]')).toBeNull();
  });

  it("says so when a number has no text any more", async () => {
    draw({ show: "waiting" });
    expect(await screen.findByText("No blocks")).toBeInTheDocument();
  });
});
