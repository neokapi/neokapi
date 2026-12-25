import { render, screen } from "./testUtils";
import { describe, it, expect, vi } from "vite-plus/test";
import { OverviewNotices } from "../components/OverviewNotices";
import { editConflict } from "../stories/fixtures/keptConflicts";

describe("The notices at the top of a project's Home", () => {
  it("asks about a conflict where the project opens", () => {
    render(<OverviewNotices tabID="t1" onNavigate={vi.fn()} conflicts={[editConflict]} />);
    expect(screen.getByRole("button", { name: "Keep this wording" })).toBeInTheDocument();
  });

  it("draws nothing when no conflict waits", () => {
    const { container } = render(
      <OverviewNotices tabID="t1" onNavigate={vi.fn()} conflicts={[]} />,
    );
    expect(container.textContent).toBe("");
  });
});
