import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { ConvergenceHero } from "../components/ConvergenceHero";
import type { ConvergePlan, ConvergenceReport } from "../types/api";

// The hero reads each scope's ship state. Green gates say nothing about the
// languages no gate matches, and a language no gate matches can still be
// withheld by a failing check, so neither may read as "up to date" with the
// gates alone.

const convergedPlan: ConvergePlan = {
  plan: {
    flow: "translate",
    scopes: null,
    totals: {
      missing_target: 0,
      memory_exact: 0,
      ai_remaining: 0,
      to_translate: 0,
      token_estimate: 0,
    },
    note: "",
  },
  changedFiles: 0,
  removedFiles: 0,
  storeMissing: false,
  versionStale: false,
};

describe("ConvergenceHero ship states", () => {
  it("names the languages no gate matches beside green gates", () => {
    const report: ConvergenceReport = {
      locales: [
        {
          locale: "fr-FR",
          collection: "docs",
          total: 40,
          pct: { translated: 100 },
          gated: true,
          shippable: true,
          ship_state: "translated",
        },
        {
          locale: "nb",
          collection: "docs",
          total: 40,
          pct: { translated: 100 },
          gated: false,
          shippable: true,
          ship_state: "not_gated",
        },
      ],
      review: [],
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={convergedPlan}
        lastRunError={null}
      />,
    );
    expect(screen.getByText("Up to date · all gates green")).toBeInTheDocument();
    const notGated = document.querySelector("[data-slot='hero-not-gated']");
    expect(notGated).not.toBeNull();
    expect(notGated?.textContent).toContain("nb");
  });

  it("does not call an ungated scope withheld by a failing check up to date", () => {
    const report: ConvergenceReport = {
      locales: [
        {
          locale: "nb",
          collection: "docs",
          total: 40,
          pct: { translated: 100 },
          gated: false,
          shippable: false,
          ship_state: "withheld",
        },
      ],
      review: [],
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={convergedPlan}
        lastRunError={null}
      />,
    );
    expect(screen.queryByText("Up to date")).not.toBeInTheDocument();
    expect(screen.getByText("Waiting for a person")).toBeInTheDocument();
    expect(screen.getByText("language not shipping yet")).toBeInTheDocument();
  });

  // An approved translation and one nobody reviewed read alike here: the reason
  // names no approval.
  it("names the translations of an earlier source as a reason", async () => {
    const report: ConvergenceReport = {
      locales: [
        {
          locale: "nb",
          collection: "docs",
          total: 40,
          pct: { translated: 98 },
          gated: false,
          shippable: false,
          ship_state: "withheld",
          stale_awaiting_draft: 1,
        },
      ],
      review: [],
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={convergedPlan}
        lastRunError={null}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /language not shipping yet/ }));
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "1 translated from an earlier source",
    );
  });

  it("has work for a run while a translated file has the shape of an earlier source", async () => {
    const report: ConvergenceReport = {
      locales: [
        {
          locale: "nb",
          collection: "docs",
          total: 40,
          pct: { translated: 100 },
          gated: false,
          shippable: false,
          ship_state: "withheld",
          outdated_files: 1,
        },
      ],
      review: [],
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={convergedPlan}
        lastRunError={null}
      />,
    );
    expect(screen.getByText("Not up to date")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Catch up" })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: /language not shipping yet/ }));
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "1 file to write again: its source lost or moved a block",
    );
  });

  it("names a translated file whose texts it cannot pair with the source", async () => {
    const report: ConvergenceReport = {
      locales: [
        {
          locale: "nb",
          collection: "docs",
          total: 40,
          pct: { translated: 90 },
          gated: true,
          shippable: false,
          ship_state: "withheld",
          unpaired_files: ["docs/nb/harbor.md"],
        },
      ],
      review: [],
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={convergedPlan}
        lastRunError={null}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /language not shipping yet/ }));
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "docs/nb/harbor.md: which block each translation belongs to is not known",
    );
  });
});
