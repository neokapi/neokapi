import { render, screen } from "./testUtils";
import { describe, it, expect, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { OverviewNotices } from "../components/OverviewNotices";
import { documentView } from "../lib/screenTargets";
import { editConflict } from "../stories/fixtures/keptConflicts";

describe("The notices at the top of a project's Home", () => {
  it("asks about a conflict where the project opens", () => {
    render(<OverviewNotices tabID="t1" onNavigate={vi.fn()} conflicts={[editConflict]} />);
    expect(screen.getByRole("button", { name: "Keep this wording" })).toBeInTheDocument();
  });

  it("opens the text of a conflict in its document, with a way back to Home", async () => {
    const went = vi.fn();
    render(<OverviewNotices tabID="t1" onNavigate={went} conflicts={[editConflict]} />);
    await userEvent.click(screen.getByRole("button", { name: "Open the document" }));
    expect(went).toHaveBeenCalledWith(
      documentView({ doc: "src/en.json", block: "title", edition: "nl" }, "home"),
    );
  });

  it("draws nothing when no conflict waits", () => {
    const { container } = render(
      <OverviewNotices tabID="t1" onNavigate={vi.fn()} conflicts={[]} />,
    );
    expect(container.textContent).toBe("");
  });
});
