// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, it, expect } from "vite-plus/test";
import { ConvergenceRunView } from "../ConvergenceRunView";
import type { ConvergenceRunModel } from "../convergence-model";

// A converged run claims the gates only where a gate matches. Given the run's
// per-locale ship states, a project with no ship gates reads as such, and the
// languages no gate matches are named beside the gated verdict.

const settledModel: ConvergenceRunModel = {
  passes: [
    {
      pass: 1,
      maxPasses: 3,
      failing: {},
      rows: [
        {
          locale: "nb",
          units: 20,
          done: 20,
          viaMemory: 20,
          viaAI: 0,
          viaDraft: 0,
          state: "done",
        },
      ],
    },
  ],
};

describe("ConvergenceRunView: converged outcome and ship states", () => {
  it("says no ship gates are declared when no locale is gated", () => {
    render(
      <ConvergenceRunView
        model={settledModel}
        result={{
          converged: true,
          passes: 1,
          locales: [{ locale: "nb", ship_state: "not_gated", gated: false }],
        }}
      />,
    );
    expect(screen.getByText("Up to date. No ship gates are declared.")).toBeInTheDocument();
  });

  it("names the languages no gate matches beside the gated verdict", () => {
    render(
      <ConvergenceRunView
        model={settledModel}
        result={{
          converged: true,
          passes: 1,
          locales: [
            { locale: "fr", ship_state: "translated", gated: true },
            { locale: "nb", ship_state: "not_gated", gated: false },
          ],
        }}
      />,
    );
    expect(
      screen.getByText(
        "Up to date. Every language with a ship gate can ship. Without one: Norwegian Bokmål.",
      ),
    ).toBeInTheDocument();
  });
});
