import { describe, it, expect } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { ConvergenceRunsList } from "../components/ConvergenceRunsList";
import type { ConvergenceRun } from "../types/api";

function run(id: string, trigger: string): ConvergenceRun {
  return {
    id,
    project_id: "p1",
    trigger,
    state: "converged",
    passes: 1,
    started_at: "2026-12-20T10:00:00Z",
  } as ConvergenceRun;
}

const noop = () => {};

describe("ConvergenceRunsList trigger labels", () => {
  it("names every trigger the server starts a run with", () => {
    const labels: Record<string, string> = {
      manual: "Manual",
      cli: "kapi up",
      push: "On push",
      preview: "Preview push",
      recheck: "Recheck",
      "try-again": "Try again",
      review: "After review",
      drafting: "Drafting turned on",
      "source-change": "Source change",
      hold_released: "Hold released",
      reconcile: "Marked work",
    };
    const runs = Object.keys(labels).map((t, i) => run(`r${i}`, t));
    render(<ConvergenceRunsList runs={runs} onSelect={noop} onRunNow={noop} onCancel={noop} />);
    for (const label of Object.values(labels)) {
      expect(screen.getByText(label, { selector: "td" })).toBeTruthy();
    }
  });

  it("shows an unknown trigger as it came", () => {
    render(
      <ConvergenceRunsList
        runs={[run("r1", "future-trigger")]}
        onSelect={noop}
        onRunNow={noop}
        onCancel={noop}
      />,
    );
    expect(screen.getByText("future-trigger", { selector: "td" })).toBeTruthy();
  });
});
