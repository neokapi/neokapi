// @vitest-environment jsdom
import { render, within } from "@testing-library/react";
import { describe, it, expect } from "vite-plus/test";
import { ConvergenceRunView } from "../ConvergenceRunView";
import type { ConvergenceOutcome, ConvergenceRunModel } from "../convergence-model";

const model: ConvergenceRunModel = { live: true, passes: [] };

function outcome(over: Partial<ConvergenceOutcome>): ConvergenceOutcome {
  return { converged: false, passes: 1, ...over };
}

describe("ConvergenceRunView — what a server run says on top", () => {
  it("lists the translations the pull could not write, with a count", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          converged: true,
          unwritten: [
            {
              file: "site/fr.json",
              block: "body",
              language: "fr",
              reason: "unsupported: the block is marked as code",
            },
            { file: "help/nb.json", block: "topic", language: "nb", reason: "the file keeps it" },
          ],
        })}
      />,
    );

    const block = container.querySelector('[data-slot="convergence-unwritten"]') as HTMLElement;
    expect(block).not.toBeNull();
    expect(within(block).getByText(/2 translations were not written/)).toBeInTheDocument();

    const rows = block.querySelectorAll('[data-slot="convergence-unwritten-row"]');
    expect(rows).toHaveLength(2);
    const first = within(rows[0] as HTMLElement);
    expect(first.getByText("site/fr.json")).toBeInTheDocument();
    expect(first.getByText("body")).toBeInTheDocument();
    expect(first.getByText("unsupported: the block is marked as code")).toBeInTheDocument();
    expect((rows[0] as HTMLElement).getAttribute("data-language")).toBe("fr");
  });

  it("says one translation in the singular", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          unwritten: [{ file: "site/fr.json", block: "body", language: "fr", reason: "r" }],
        })}
      />,
    );
    const block = container.querySelector('[data-slot="convergence-unwritten"]') as HTMLElement;
    expect(within(block).getByText(/1 translation was not written/)).toBeInTheDocument();
  });

  it("shows no list when every translation was written", () => {
    const { container } = render(
      <ConvergenceRunView model={model} result={outcome({ converged: true, unwritten: [] })} />,
    );
    expect(container.querySelector('[data-slot="convergence-unwritten"]')).toBeNull();
    expect(container.querySelector('[data-slot="convergence-watch-ended"]')).toBeNull();
  });

  it("says the run is still going in place of a verdict, when the watch ended first", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          run: { id: "r1", state: "running", passes: 0, stage: "settle_source" },
          watch: { complete: false, reason: "timeout", stage: "settle_source" },
        })}
      />,
    );

    const note = container.querySelector('[data-slot="convergence-watch-ended"]') as HTMLElement;
    expect(note).not.toBeNull();
    expect(note.getAttribute("data-run-state")).toBe("running");
    expect(within(note).getByText(/still running/)).toBeInTheDocument();
    expect(within(note).getByText(/what had landed/)).toBeInTheDocument();
    // A run that is still going has no verdict yet: neither line is shown.
    expect(container.textContent).not.toMatch(/waiting for review by a person/);
    expect(container.textContent).not.toMatch(/Up to date/);
  });

  it("keeps the verdict and says the run ended after the watch did", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          parked_scopes: [{ locale: "fr" }],
          run: { id: "r1", state: "parked", passes: 2 },
          watch: { complete: false, reason: "stream_error" },
        })}
      />,
    );

    const note = container.querySelector('[data-slot="convergence-watch-ended"]') as HTMLElement;
    expect(note.getAttribute("data-run-state")).toBe("parked");
    expect(within(note).getByText(/ended after the watch/)).toBeInTheDocument();
    expect(container.textContent).toMatch(/waiting for review by a person/);
  });

  it("says nothing was pulled when the pull was skipped", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          run: { id: "r1", state: "running", passes: 0 },
          watch: { complete: false, reason: "timeout" },
          pull_skipped: true,
        })}
      />,
    );
    const note = container.querySelector('[data-slot="convergence-watch-ended"]') as HTMLElement;
    expect(within(note).getByText(/Nothing was pulled/)).toBeInTheDocument();
    expect(note.textContent).not.toMatch(/what had landed/);
  });

  it("adds nothing for a watch that saw the run end", () => {
    const { container } = render(
      <ConvergenceRunView
        model={model}
        result={outcome({
          converged: true,
          run: { id: "r1", state: "converged", passes: 1 },
          watch: { complete: true, reason: "done" },
        })}
      />,
    );
    expect(container.querySelector('[data-slot="convergence-watch-ended"]')).toBeNull();
    expect(container.textContent).toMatch(/Up to date/);
  });
});
