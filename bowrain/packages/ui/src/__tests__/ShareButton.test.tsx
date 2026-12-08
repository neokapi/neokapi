/**
 * The Explore page's Copy link and Share: both carry the page's canonical
 * link (workspace explorer, project, node), not the current URL.
 */
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { ShareButton } from "../context-explorer/ShareButton";

const link = `${window.location.origin}/acme/context/explorer?project=p-1&view=focus&node=block%3Ak1`;

afterEach(() => {
  vi.restoreAllMocks();
  Reflect.deleteProperty(navigator, "share");
});

describe("ShareButton", () => {
  it("copies the page's link and says so", async () => {
    const user = userEvent.setup();
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    render(<ShareButton workspace="acme" projectId="p-1" target={{ kind: "block", id: "k1" }} />);
    expect(screen.queryByTestId("explore-share")).toBeNull();
    await user.click(screen.getByTestId("explore-copy-link"));
    expect(write).toHaveBeenCalledWith(link);
    await waitFor(() => expect(screen.getByText("Link copied")).toBeTruthy());
  });

  it("offers the system share sheet where the browser has one", async () => {
    const user = userEvent.setup();
    const share = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "share", { value: share, configurable: true });
    render(
      <ShareButton
        workspace="acme"
        projectId="p-1"
        target={{ kind: "block", id: "k1" }}
        title="Hello"
      />,
    );
    await user.click(screen.getByTestId("explore-share"));
    expect(share).toHaveBeenCalledWith({ url: link, title: "Hello" });
  });
});
