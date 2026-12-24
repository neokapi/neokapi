import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { render, screen, within } from "./testUtils";
import { PlaceFrame } from "../components/PlaceFrame";
import * as clipboard from "../lib/clipboard";

const facts = { languages: true, contextOnly: false };

const tabs = (place: string) =>
  within(screen.getByRole("navigation", { name: place })).getAllByRole("button");

describe("PlaceFrame", () => {
  afterEach(() => vi.restoreAllMocks());

  it("draws the place's tabs over the page and marks the one on view", async () => {
    const onNavigate = vi.fn();
    render(
      <PlaceFrame place="content" page="checks" facts={facts} onNavigate={onNavigate}>
        <p>the findings</p>
      </PlaceFrame>,
    );
    expect(screen.getByText("the findings")).toBeInTheDocument();
    expect(
      tabs("Content")
        .filter((tab) => tab.getAttribute("aria-current") === "page")
        .map((tab) => tab.textContent),
    ).toEqual(["Checks"]);
    await userEvent.click(screen.getByRole("button", { name: "Languages" }));
    expect(onNavigate).toHaveBeenCalledWith("content:languages");
  });

  it("marks Documents while one of them is open", () => {
    render(
      <PlaceFrame place="content" page="document" facts={facts} onNavigate={vi.fn()}>
        <p>a document</p>
      </PlaceFrame>,
    );
    expect(screen.getByRole("button", { name: "Documents" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("draws no row for a place with one page", () => {
    render(
      <PlaceFrame
        place="review"
        page="suggestions"
        facts={{ languages: false, contextOnly: false }}
        onNavigate={vi.fn()}
      >
        <p>a question</p>
      </PlaceFrame>,
    );
    expect(screen.queryByRole("navigation")).toBeNull();
  });

  it("names the page's command once, and copies it", async () => {
    const write = vi.spyOn(clipboard, "writeClipboardText").mockResolvedValue(undefined);
    const { rerender } = render(
      <PlaceFrame place="review" page="suggestions" facts={facts} onNavigate={vi.fn()}>
        <p>a question</p>
      </PlaceFrame>,
    );
    const command = screen.getByRole("button", { name: "Copy kapi rules for the terminal" });
    expect(document.querySelectorAll('[data-slot="page-command"]')).toHaveLength(1);
    await userEvent.click(command);
    expect(write).toHaveBeenCalledWith("kapi rules");

    rerender(
      <PlaceFrame place="review" page="translations" facts={facts} onNavigate={vi.fn()}>
        <p>a translation</p>
      </PlaceFrame>,
    );
    expect(document.querySelector('[data-slot="page-command"]')).toBeNull();
  });
});
