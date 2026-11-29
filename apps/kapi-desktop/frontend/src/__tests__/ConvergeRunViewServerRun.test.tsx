import { render, screen } from "./testUtils";
import { describe, it, expect } from "vite-plus/test";
import { ConvergeRunView } from "../components/ConvergeRunView";
import type { RunEvent } from "../context/JobFeedContext";

// The desktop shows what the host returns for a run. A server run's result
// carries the translations its pull could not write and how the watch on the
// run ended, and the adapter hands both to the shared view.
describe("ConvergeRunView: a server run's result", () => {
  const complete = (result: NonNullable<RunEvent["converge_result"]>): RunEvent[] => [
    { type: "complete", flow_id: "up", converge_result: result },
  ];

  it("lists the translations the pull could not write", () => {
    const { container } = render(
      <ConvergeRunView
        events={complete({
          flow: "default (server)",
          passes: 1,
          converged: true,
          locales: [],
          run: { id: "r1", state: "converged", passes: 1 },
          watch: { complete: true, reason: "done" },
          unwritten: [
            {
              file: "site/fr.json",
              block: "body",
              language: "fr",
              reason: "unsupported: the block is marked as code",
            },
          ],
        })}
      />,
    );

    expect(screen.getByText(/1 translation was not written/)).toBeInTheDocument();
    expect(screen.getByText("site/fr.json")).toBeInTheDocument();
    expect(screen.getByText("unsupported: the block is marked as code")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="convergence-watch-ended"]')).toBeNull();
  });

  it("says the run is still running when the watch ended first", () => {
    const { container } = render(
      <ConvergeRunView
        events={complete({
          flow: "default (server)",
          passes: 0,
          converged: false,
          locales: [],
          run: { id: "r1", state: "running", passes: 0, stage: "settle_source" },
          watch: { complete: false, reason: "timeout", stage: "settle_source" },
        })}
      />,
    );

    expect(screen.getByText("The run is still running on the server.")).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/waiting for review by a person/);
  });

  it("shows neither for a local run", () => {
    const { container } = render(
      <ConvergeRunView
        events={complete({ flow: "default", passes: 1, converged: true, locales: [] })}
      />,
    );
    expect(container.querySelector('[data-slot="convergence-unwritten"]')).toBeNull();
    expect(container.querySelector('[data-slot="convergence-watch-ended"]')).toBeNull();
  });
});
