import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ShipReadiness } from "../components/ShipReadiness";
import { shipStateDashboardStats, complianceDashboardStats } from "../stories/fixtures";
import type { TranslationDashboardStats } from "../types/api";

function draw(stats: TranslationDashboardStats, onOpenLanguage = vi.fn()) {
  render(<ShipReadiness localeStats={stats.locale_stats} onOpenLanguage={onOpenLanguage} />);
}

describe("ShipReadiness", () => {
  it("says of each language whether it can ship", () => {
    draw(shipStateDashboardStats);
    const card = screen.getByTestId("ship-readiness");
    expect(within(card).getByTestId("ship-state-established")).toBeInTheDocument();
    expect(within(card).getByTestId("ship-state-translated")).toBeInTheDocument();
    expect(within(card).getByTestId("ship-state-pending")).toBeInTheDocument();
  });

  it("opens the documents in a language", async () => {
    const onOpenLanguage = vi.fn();
    draw(shipStateDashboardStats, onOpenLanguage);
    await userEvent.click(screen.getByRole("button", { name: /French/ }));
    expect(onOpenLanguage).toHaveBeenCalledWith("fr-FR");
  });

  it("renders a compliance rate chip per locale when the server derives it", () => {
    draw(complianceDashboardStats);
    const card = screen.getByTestId("ship-readiness");
    const chips = within(card).getAllByTestId("compliant-rate");
    // Every locale in the fixture has translated blocks, so every row gets a chip.
    expect(chips.length).toBe(complianceDashboardStats.locale_stats.length);
    expect(within(card).getByText("92% compliant")).toBeInTheDocument();
    // The basis rides on the chip so tests (and analytics) can tell voice-informed
    // rates from checks-only ones.
    expect(chips.some((c) => c.dataset.basis === "voice+checks+terms")).toBe(true);
    expect(chips.some((c) => c.dataset.basis === "checks")).toBe(true);
  });

  // A locale nothing governs beyond the checks has no rate, and says how many of
  // its blocks are not governed instead of showing a percentage.
  it("shows a not-governed count and no rate where nothing governs the language", () => {
    draw(complianceDashboardStats);
    const card = screen.getByTestId("ship-readiness");
    const ungoverned = within(card)
      .getAllByTestId("compliant-rate")
      .find((c) => c.dataset.basis === "checks")!;
    expect(within(ungoverned).getByTestId("compliance-not-governed").textContent).toMatch(
      /^\d+ not governed$/,
    );
    expect(within(ungoverned).queryByTestId("compliance-not-checked")).toBeNull();
    expect(ungoverned.textContent).not.toContain("%");
  });

  it("hides the compliance rate chip when servers do not send the field", () => {
    draw(shipStateDashboardStats);
    expect(screen.queryByTestId("compliant-rate")).toBeNull();
  });

  it("explains the compliance basis in the chip tooltip", async () => {
    const user = userEvent.setup();
    draw(complianceDashboardStats);
    const card = screen.getByTestId("ship-readiness");
    const voiceChip = within(card)
      .getAllByTestId("compliant-rate")
      .find((c) => c.dataset.basis === "voice+checks+terms")!;
    await user.hover(voiceChip);
    // SimpleTooltip renders duplicate (trigger + portal) content.
    expect((await screen.findAllByText(/voice scores measured against/i)).length).toBeGreaterThan(
      0,
    );
    expect((await screen.findAllByText(/judged blocks compliant/i)).length).toBeGreaterThan(0);
  });

  it("explains in the tooltip why blocks are not governed", async () => {
    const user = userEvent.setup();
    draw(complianceDashboardStats);
    const card = screen.getByTestId("ship-readiness");
    const ungoverned = within(card)
      .getAllByTestId("compliant-rate")
      .find((c) => c.dataset.basis === "checks")!;
    await user.hover(ungoverned);
    expect(
      (await screen.findAllByText(/so only the rule-based checks judged them/i)).length,
    ).toBeGreaterThan(0);
  });
});
