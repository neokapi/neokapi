import { render, screen } from "./testUtils";
import { describe, it, expect, vi } from "vite-plus/test";
import { OverviewStanding } from "../components/OverviewStanding";
import { editConflict } from "../stories/fixtures/keptConflicts";

describe("What a project's Home draws under its counts", () => {
  it("asks about a conflict where the project opens", () => {
    render(
      <OverviewStanding
        tabID="t1"
        hasTargetLanguages={false}
        onNavigate={vi.fn()}
        conflicts={[editConflict]}
      />,
    );
    expect(screen.getByRole("button", { name: "Keep this wording" })).toBeInTheDocument();
  });

  it("draws nothing when no conflict waits", () => {
    const { container } = render(
      <OverviewStanding
        tabID="t1"
        hasTargetLanguages={false}
        onNavigate={vi.fn()}
        conflicts={[]}
      />,
    );
    expect(container.querySelector('[data-slot="overview-standing"]')?.childElementCount).toBe(0);
  });
});
