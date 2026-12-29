// @vitest-environment jsdom
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { ConvergenceRunView } from "../ConvergenceRunView";
import type { ConvergenceRunModel } from "../convergence-model";

/** A pass that has checked fr-FR and is still drafting de-DE. */
const liveModel: ConvergenceRunModel = {
  passes: [
    {
      pass: 1,
      maxPasses: 6,
      failing: { "fr-FR": 2 },
      rows: [
        {
          locale: "fr-FR",
          units: 20,
          done: 20,
          viaMemory: 12,
          viaAI: 8,
          viaDraft: 0,
          state: "done",
        },
        {
          locale: "de-DE",
          units: 20,
          done: 9,
          viaMemory: 0,
          viaAI: 5,
          viaDraft: 4,
          state: "running",
        },
      ],
    },
  ],
};

const row = (locale: string) =>
  within(
    document.querySelector<HTMLElement>(
      `[data-slot="converge-locale-row"][data-locale="${locale}"]`,
    )!,
  );

describe("ConvergenceRunView: one row per language", () => {
  it("says how far a language is and where its translations came from, without zeros", () => {
    render(<ConvergenceRunView model={liveModel} running />);
    expect(document.querySelectorAll('[data-slot="converge-locale-row"]')).toHaveLength(2);

    expect(row("fr-FR").getByText("French (France)")).toBeInTheDocument();
    expect(row("fr-FR").getByText("20 of 20 drafted")).toBeInTheDocument();
    expect(row("fr-FR").getByText("8 with AI, 12 recycled")).toBeInTheDocument();
    expect(row("de-DE").getByText("9 of 20 drafted")).toBeInTheDocument();
    expect(row("de-DE").getByText("5 with AI, 4 from before")).toBeInTheDocument();
    expect(row("de-DE").getByRole("progressbar")).toHaveAttribute(
      "aria-valuetext",
      "9 of 20 drafted",
    );
  });

  it("moves the same row when another pass takes the language up", () => {
    const [pass] = liveModel.passes;
    const again = { ...pass.rows[0], viaMemory: 0, viaAI: 2, viaDraft: 18 };
    render(
      <ConvergenceRunView
        model={{ passes: [pass, { pass: 2, maxPasses: 6, rows: [again], failing: {} }] }}
      />,
    );
    expect(document.querySelectorAll('[data-slot="converge-locale-row"]')).toHaveLength(2);
    expect(row("fr-FR").getByText("8 with AI, 12 recycled")).toBeInTheDocument();
    expect(row("fr-FR").queryByText(/fail/)).not.toBeInTheDocument();
  });

  it("leads to the texts that fail a check, where the host has a page for them", () => {
    const { rerender } = render(<ConvergenceRunView model={liveModel} />);
    expect(row("fr-FR").getByText("2 fail a check")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();

    rerender(
      <ConvergenceRunView
        model={liveModel}
        link={({ locale }, props) => <a href={`/failing/${locale}`} {...props} />}
      />,
    );
    expect(screen.getAllByRole("link")).toHaveLength(1);
    expect(screen.getByRole("link", { name: "2 fail a check" })).toHaveAttribute(
      "href",
      "/failing/fr-FR",
    );
  });

  it("shows the number as text where there is no page to lead to", () => {
    const [pass] = liveModel.passes;
    const model = { passes: [{ ...pass, failing: { "fr-FR": 1 }, failingChecks: 1 }] };
    render(<ConvergenceRunView model={model} link={() => null} />);
    expect(row("fr-FR").getByText("1 fails a check")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("says how many fail a check where the run does not say in which language", () => {
    const [pass] = liveModel.passes;
    const model = { passes: [{ ...pass, failing: {}, failingChecks: 3 }] };
    render(<ConvergenceRunView model={model} link={(_, props) => <a href="/x" {...props} />} />);
    expect(screen.getByText("3 fail a check")).toBeInTheDocument();
    expect(row("fr-FR").queryByText(/fail/)).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("keeps the passes and the log behind Details, closed", () => {
    const [pass] = liveModel.passes;
    const passes = [pass, { ...pass, pass: 2 }];
    const { rerender } = render(<ConvergenceRunView model={{ passes }} />);
    const details = document.querySelector<HTMLDetailsElement>('[data-slot="converge-details"]')!;
    expect(details.open).toBe(false);
    expect(within(details).getByText("Pass 1 of at most 6")).toBeInTheDocument();
    expect(within(details).getByText("Pass 2 of at most 6")).toBeInTheDocument();

    rerender(<ConvergenceRunView model={{ ...liveModel, logs: ["Extracted 128 blocks"] }} />);
    expect(within(details).getByText("Extracted 128 blocks")).toBeInTheDocument();
    // One pass says no more than the rows do.
    expect(within(details).queryByText(/Pass 1/)).not.toBeInTheDocument();
  });

  it("draws no Details where there are none", () => {
    render(<ConvergenceRunView model={liveModel} />);
    expect(document.querySelector('[data-slot="converge-details"]')).toBeNull();
  });

  it("says that it looks for work before the first pass", () => {
    render(<ConvergenceRunView model={{ passes: [] }} running />);
    expect(screen.getByText("Looking for what there is to draft…")).toBeInTheDocument();
  });
});

describe("ConvergenceRunView — structured outcome (kapi-desktop)", () => {
  it("deep-links a scope waiting for review to review filtered to it", async () => {
    const onOpenReview = vi.fn();
    render(
      <ConvergenceRunView
        model={liveModel}
        result={{
          converged: false,
          passes: 2,
          parked_scopes: [{ locale: "de-DE", collection: "docs" }],
        }}
        onOpenReview={onOpenReview}
      />,
    );
    expect(screen.getByText("Waiting for review by a person")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Review de-DE · docs" }));
    expect(onOpenReview).toHaveBeenCalledWith({ collection: "docs", locale: "de-DE" });
  });

  it("renders the converged outcome with materialized count", () => {
    render(
      <ConvergenceRunView
        model={liveModel}
        result={{ converged: true, passes: 1, materialized_files: 4 }}
      />,
    );
    expect(screen.getByText("Up to date. Every language can ship.")).toBeInTheDocument();
    expect(screen.getByText("4 translated files written")).toBeInTheDocument();
  });

  it("renders the cancelled affordance", () => {
    render(<ConvergenceRunView model={liveModel} canceled />);
    expect(screen.getByText(/Cancelled\. What was drafted so far is kept/)).toBeInTheDocument();
  });
});

describe("ConvergenceRunView: a run without a structured outcome (bowrain)", () => {
  it("says how many files it wrote", () => {
    render(<ConvergenceRunView model={{ ...liveModel, done: true, materializedFiles: 3 }} />);
    expect(screen.getByText("3 translated files written")).toBeInTheDocument();
  });

  it("says that a run drafted nothing, and nothing more", () => {
    const { container } = render(<ConvergenceRunView model={{ passes: [], done: true }} />);
    expect(container.textContent).toBe("Nothing was drafted.");
  });
});

// A run held on source produced nothing, in any language, and said so nowhere:
// the event carried blockedOnSource and the desktop dropped it, so the one
// number explaining a stalled run was in memory and off the screen.
describe("ConvergenceRunView — source hold", () => {
  const model: ConvergenceRunModel = { passes: [] };

  it("names the count and points at the Review page", () => {
    render(
      <ConvergenceRunView
        model={model}
        result={{
          converged: false,
          passes: 1,
          blocked_on_source: 12,
          translate_after: "established",
          stall_reason: "source_not_ready",
        }}
      />,
    );
    const hold = document.querySelector('[data-slot="convergence-source-hold"]');
    expect(hold).not.toBeNull();
    expect(hold!.textContent).toContain("12 source blocks wait for review");
    expect(hold!.textContent).toContain("approved");
    expect(hold!.textContent).toContain("Review page");
  });

  // A run that produced work but held some of it is not a stalled run, and must
  // not read like one.
  it("does not claim nothing was produced when the run only held part", () => {
    render(
      <ConvergenceRunView
        model={model}
        result={{ converged: false, passes: 1, blocked_on_source: 3 }}
      />,
    );
    const hold = document.querySelector('[data-slot="convergence-source-hold"]');
    expect(hold!.textContent).toContain("3 source blocks wait for review");
    expect(hold!.textContent).not.toContain("Nothing was drafted");
  });

  it("says nothing when the source is settled", () => {
    render(<ConvergenceRunView model={model} result={{ converged: true, passes: 1 }} />);
    expect(document.querySelector('[data-slot="convergence-source-hold"]')).toBeNull();
  });
});

describe("ConvergenceRunView — a run that ended mid-pass", () => {
  const ended: ConvergenceRunModel = { ...liveModel, done: true };

  it("shows the row it left mid-way as stopped, not working", () => {
    const { container } = render(<ConvergenceRunView model={ended} />);
    const de = container.querySelector('[data-locale="de-DE"]')!;
    expect(de.querySelector(".animate-spin")).toBeNull();
    expect(container.querySelector(".animate-spin")).toBeNull();
  });
});
