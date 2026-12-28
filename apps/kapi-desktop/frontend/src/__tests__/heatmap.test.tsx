// @vitest-environment jsdom
// Which clicks the window reports for a heatmap, and what a report has in it.
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "./testUtils";
import { PlaceFrame } from "../components/PlaceFrame";
import { heatmapScreen, type HeatmapScreen } from "../lib/heatmap";
import { analyticsRoutes } from "../lib/places";
import { Dialog, DialogContent, DialogTitle } from "@neokapi/ui-primitives";

const { reportClick } = vi.hoisted(() => ({ reportClick: vi.fn() }));
vi.mock("../analytics", async (original) => ({ ...(await original<object>()), reportClick }));

const facts = { languages: true, contextOnly: false };

function show(heatmap?: HeatmapScreen, dialog = false) {
  return render(
    <PlaceFrame
      place="content"
      page="document"
      facts={facts}
      onNavigate={vi.fn()}
      heatmap={heatmap}
    >
      <h1 title="merger-with-acme.md">Merger with Acme</h1>
      <button onClick={(event) => event.stopPropagation()}>Approve</button>
      <Dialog open={dialog}>
        <DialogContent>
          <DialogTitle>Export Acme</DialogTitle>
        </DialogContent>
      </Dialog>
    </PlaceFrame>,
  );
}

const at = (clientX: number, clientY: number) => ({ clientX, clientY, detail: 1 });

describe("the clicks for a heatmap", () => {
  beforeEach(() => reportClick.mockClear());

  it("has three screens, each with the route of its page view", () => {
    const screens = analyticsRoutes().map(heatmapScreen).filter(Boolean);
    expect(screens.sort()).toEqual(["document", "home", "project"]);
    expect(heatmapScreen(undefined)).toBeUndefined();
  });

  it("reports a position, the size of the window and the name of the screen", () => {
    show("document");
    fireEvent.click(screen.getByText("Merger with Acme"), at(300.4, 120.6));
    expect(reportClick.mock.calls).toEqual([
      [
        {
          screen: "document",
          x: 300,
          y: 121,
          width: window.innerWidth,
          height: window.innerHeight,
        },
      ],
    ]);
  });

  it("reports the position in the window on a scrolled page", () => {
    show("document");
    const heading = screen.getByText("Merger with Acme");
    heading.parentElement!.scrollTop = 500;
    fireEvent.click(heading, at(10, 20));
    expect(reportClick.mock.calls[0][0]).toMatchObject({ x: 10, y: 20 });
  });

  it("reports a click that the page handles and stops", () => {
    show("document");
    fireEvent.click(screen.getByRole("button", { name: "Approve" }), at(1, 2));
    expect(reportClick).toHaveBeenCalledTimes(1);
  });

  it("reports no key press, no other button and no click on the tabs", () => {
    show("document");
    fireEvent.click(screen.getByText("Approve"), { detail: 0 });
    fireEvent.click(screen.getByText("Approve"), { ...at(5, 5), button: 2 });
    fireEvent.click(screen.getByText("Checks"), at(5, 5));
    expect(reportClick).not.toHaveBeenCalled();
  });

  it("reports nothing while a dialog is open, on it or beside it", () => {
    show("document", true);
    fireEvent.click(screen.getByText("Export Acme"), at(5, 5));
    fireEvent.click(screen.getByText("Merger with Acme"), at(5, 5));
    expect(reportClick).not.toHaveBeenCalled();
  });

  it("reports nothing on a page without a heatmap, or after the page has gone", () => {
    const { unmount } = show();
    fireEvent.click(screen.getByText("Merger with Acme"), at(5, 5));
    unmount();
    const shown = show("document");
    const heading = screen.getByText("Merger with Acme");
    shown.unmount();
    fireEvent.click(heading, at(5, 5));
    expect(reportClick).not.toHaveBeenCalled();
  });
});
