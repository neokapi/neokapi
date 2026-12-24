import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { OpenInDesktop } from "../components/OpenInDesktop";

const page =
  "https://bowrain.example.com/acme/p/proj-1/s/main/at/docs/prices.md?block=u-1#words=costs%20nothing&occurrence=2";

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

/** What a session recording would store of the banner. */
function markup(): string {
  return decodeURIComponent(screen.getByTestId("open-in-desktop-banner").outerHTML);
}

describe("OpenInDesktop", () => {
  it("keeps the page's address, and its words, out of the markup", async () => {
    const user = userEvent.setup();
    render(<OpenInDesktop page={page} />);
    const parts = [
      "bowrain:",
      "bowrain.example.com",
      "acme",
      "proj-1",
      "prices.md",
      "u-1",
      "words",
      "costs",
      "nothing",
    ];
    for (const part of parts) expect(markup()).not.toContain(part);

    await user.click(screen.getByTestId("open-in-desktop-btn"));
    await screen.findByTestId("editor-desktop-not-found", undefined, { timeout: 3000 });
    for (const part of parts) expect(markup()).not.toContain(part);
  });

  it.each([
    ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", "Open in Bowrain for Mac"],
    ["Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Open in Bowrain for Windows"],
    ["Mozilla/5.0 (X11; Linux x86_64)", "Open in Bowrain for Linux"],
    ["Mozilla/5.0 (Other)", "Open in Bowrain"],
  ])("names the system of %s", (agent, open) => {
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue(agent);
    render(<OpenInDesktop page={page} />);
    expect(screen.getByTestId("open-in-desktop-btn").textContent).toBe(open);
  });
});
