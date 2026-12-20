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
});
