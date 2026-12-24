import { describe, it, expect } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import { ConvergenceRunsList } from "../components/ConvergenceRunsList";
import type { ConvergenceRun, ConvergenceStream } from "../types/api";

function run(overrides: Partial<ConvergenceRun> = {}): ConvergenceRun {
  return {
    id: "run-1",
    project_id: "proj-1",
    trigger: "push",
    state: "parked",
    passes: 1,
    ...overrides,
  };
}

function stream(holdReason: string): ConvergenceStream {
  return {
    project_id: "proj-1",
    stream: "feature",
    state: "held",
    hold_reason: holdReason,
    work: { needs_work: 0, unread: 0, held: 4, needs_person: 0 },
  };
}

const noop = () => {};

function renderList(runs: ConvergenceRun[], s: ConvergenceStream) {
  render(
    <ConvergenceRunsList runs={runs} stream={s} onSelect={noop} onRunNow={noop} onCancel={noop} />,
  );
}

describe("ConvergenceRunsList holds", () => {
  it("shows a preview with drafting off as held, with its reason", () => {
    renderList([run({ stall_reason: "drafting_off" })], stream("drafting_off"));

    expect(
      within(screen.getByTestId("stream-state")).getByText("4 held: drafting off"),
    ).toBeInTheDocument();
    expect(within(screen.getByTestId("run-row")).getByText("Held")).toBeInTheDocument();
  });

  it("names a usage-limit hold the way the run banner does", () => {
    renderList([run({ stall_reason: "quota_exceeded" })], stream("quota_exceeded"));

    expect(screen.getByText("4 held: AI usage limit reached")).toBeInTheDocument();
  });

  it("names a hold on the workspace's own AI provider", () => {
    renderList([run({ stall_reason: "provider_quota" })], stream("provider_quota"));

    expect(screen.getByText("4 held: AI provider quota used up")).toBeInTheDocument();
    expect(within(screen.getByTestId("run-row")).getByText("Held")).toBeInTheDocument();
  });
});

function triggerRun(id: string, trigger: string): ConvergenceRun {
  return run({ id, trigger, state: "converged", started_at: "2026-12-20T10:00:00Z" });
}

describe("ConvergenceRunsList trigger labels", () => {
  it("names every trigger the server starts a run with", () => {
    const labels: Record<string, string> = {
      manual: "Manual",
      cli: "kapi up",
      push: "On push",
      preview: "Preview push",
      upload: "Upload",
      fetch: "Fetch",
      recheck: "Recheck",
      "try-again": "Try again",
      review: "After review",
      drafting: "Drafting turned on",
      "source-change": "Source change",
      hold_released: "Hold released",
      reconcile: "Marked work",
    };
    const runs = Object.keys(labels).map((t, i) => triggerRun(`r${i}`, t));
    render(<ConvergenceRunsList runs={runs} onSelect={noop} onRunNow={noop} onCancel={noop} />);
    for (const label of Object.values(labels)) {
      expect(screen.getByText(label, { selector: "td" })).toBeTruthy();
    }
  });

  it("shows an unknown trigger as it came", () => {
    render(
      <ConvergenceRunsList
        runs={[triggerRun("r1", "future-trigger")]}
        onSelect={noop}
        onRunNow={noop}
        onCancel={noop}
      />,
    );
    expect(screen.getByText("future-trigger", { selector: "td" })).toBeTruthy();
  });
});
