import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { FeedTouched } from "@neokapi/context-explorer";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { createMockAdapter } from "../stories/mock-adapter";
import { FeedTouchedView } from "../project-feed/FeedTouchedView";

const touched: FeedTouched = {
  entry: "e-1",
  kind: "push",
  total: 3,
  text_cap: 120,
  notes: [],
  items: [
    {
      ref: { kind: "block", id: "k1", label: "checkout.pay" },
      document: "ui/en.json",
      text: "Pay now",
      targets: { nb: "Betal nå" },
    },
    {
      ref: { kind: "block", id: "k2", label: "checkout.back" },
      document: "ui/en.json",
      text: "Back",
      change: {
        locale: "nb",
        source: [{ text: "Back" }],
        text: [{ text: "Tilbake" }],
        was: [{ text: "Bak" }],
      },
    },
    { ref: { kind: "collection", id: "Website" } },
  ],
};

describe("what an entry of the feed touched", () => {
  it("links every text to its place in the document, in the language shown", async () => {
    const onOpenNode = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={{ ...createMockAdapter(), getFeedTouched: async () => touched }}>
          <WorkspaceProvider>
            <FeedTouchedView
              workspace="acme"
              projectId="p"
              entryId="e-1"
              onOpenNode={onOpenNode}
              link={({ doc, block, edition }, p) => (
                <a href={`#${doc}/${block}/${edition ?? ""}`} {...p} />
              )}
            />
          </WorkspaceProvider>
        </ApiProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByRole("link", { name: "Pay now" })).toHaveAttribute(
      "href",
      "#ui/en.json/checkout.pay/",
    );
    expect(screen.getByRole("link", { name: "Betal nå" })).toHaveAttribute(
      "href",
      "#ui/en.json/checkout.pay/nb",
    );
    expect(screen.getByRole("link", { name: /Tilbake/ })).toHaveAttribute(
      "href",
      "#ui/en.json/checkout.back/nb",
    );
    expect(screen.getAllByRole("link")).toHaveLength(3);

    await userEvent.click(screen.getAllByRole("button", { name: "Open in Explore" })[0]);
    expect(onOpenNode).toHaveBeenCalledWith(touched.items[0].ref);
    expect(screen.getByRole("button", { name: "Open" })).toBeInTheDocument();
  });
});
