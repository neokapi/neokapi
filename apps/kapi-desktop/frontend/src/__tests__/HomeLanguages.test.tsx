import { render, screen } from "./testUtils";
import { describe, it, expect, vi } from "vite-plus/test";
import { HomeLanguages, languageShares } from "../components/HomeLanguages";
import { REPORT } from "../stories/fixtures/home";

describe("the languages on Home", () => {
  it("counts a language once over the collections, by their size", () => {
    expect(languageShares(REPORT.locales)).toEqual([
      // 1,000 texts at 100 % and 200 at 88 %; 60 % of the 1,000 approved.
      { locale: "de", total: 1200, translated: 98, approved: 50, heldBack: true },
      { locale: "nb", total: 1200, translated: 100, approved: 100, heldBack: false },
    ]);
  });

  it("rounds down, so nothing reads as finished before it is", () => {
    const [nb] = languageShares([
      { locale: "nb", total: 1000, pct: { translated: 99.9 }, gated: true, shippable: true },
    ]);
    expect(nb.translated).toBe(99);
  });

  it("marks a language that is held back", () => {
    render(<HomeLanguages report={REPORT} onOpen={vi.fn()} />);
    const rows = document.querySelectorAll("[data-slot='home-language']");
    expect(rows[0]).toHaveTextContent("Not shipping yet");
    expect(rows[1]).not.toHaveTextContent("Not shipping yet");
  });

  it("draws nothing before the read answers, and says why it failed", () => {
    const { container, rerender } = render(<HomeLanguages report={null} onOpen={vi.fn()} />);
    expect(container.textContent).toBe("");
    rerender(<HomeLanguages report={null} error={new Error("no reader")} onOpen={vi.fn()} />);
    expect(screen.getByText("The languages could not be read")).toBeInTheDocument();
  });
});
