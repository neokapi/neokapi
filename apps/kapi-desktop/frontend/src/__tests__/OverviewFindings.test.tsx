import { useState } from "react";
import { render, screen, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { ErrorProvider } from "../components/ErrorBanner";
import { ChecksPanel } from "../components/ChecksPanel";
import { OverviewPage } from "../components/OverviewPage";
import { api } from "../hooks/useApi";
import { MAP_PENDING } from "@neokapi/project-screens/fixtures";
import type { CheckRunResult, KapiProject } from "../types/api";

afterEach(() => {
  vi.restoreAllMocks();
});

/** The run the Overview counted: four findings over two files. */
const LAST_RUN: CheckRunResult = {
  pass: false,
  verdict: "failed",
  score: 71,
  files: [
    {
      path: "/work/fernwell/docs/billing.md",
      doc: "docs/billing.md",
      findings: [
        { category: "vocabulary", fails: true, message: 'Forbidden term "customer" found' },
        { category: "vocabulary", fails: true, message: 'Forbidden term "business" found' },
        { category: "voice", fails: false, message: "Sentence is longer than the voice allows" },
      ],
    },
    {
      path: "/work/fernwell/app/strings/en.json",
      doc: "app/strings/en.json",
      findings: [
        { category: "placeholder", fails: true, message: "Placeholder {name} is missing" },
      ],
    },
  ],
};

/** The Overview, and the checks page its findings count leads to, as ViewSwitch routes them. */
function MapThenChecks() {
  const [view, setView] = useState("home:overview");
  return view === "content:checks" ? (
    <ChecksPanel tabID="t1" />
  ) : (
    <OverviewPage
      tabID="t1"
      projectName="Fernwell"
      languages={false}
      given={{ summary: MAP_PENDING }}
      onNavigate={setView}
      onOpenReview={vi.fn()}
    />
  );
}

describe("the Overview's findings count", () => {
  it("opens the checks page on the findings it counted", async () => {
    vi.spyOn(api, "lastProjectChecks").mockResolvedValue(LAST_RUN);
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    render(
      <ErrorProvider>
        <MapThenChecks />
      </ErrorProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "4 findings" }));
    const rows = await screen.findAllByTestId("finding-row");
    expect(rows.map((r) => r.textContent)).toEqual([
      'Forbidden term "customer" found',
      'Forbidden term "business" found',
      "Sentence is longer than the voice allows",
      "Placeholder {name} is missing",
    ]);
    expect(run).not.toHaveBeenCalled();
  });

  // The Overview counts findings over every language, so a run started on the
  // checks page has to cover them too. With only the sources checked, the
  // findings on the translations would go and a failing project would pass.
  it("runs the checks again over every language the project writes", async () => {
    vi.spyOn(api, "lastProjectChecks").mockResolvedValue(LAST_RUN);
    vi.spyOn(api, "getProject").mockResolvedValue({
      version: "v1",
      name: "Fernwell",
      defaults: { target_languages: ["nb", "de"] },
      collections: [],
    } as KapiProject);
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(LAST_RUN);
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" />
      </ErrorProvider>,
    );
    await screen.findAllByTestId("finding-row");
    await userEvent.click(screen.getByRole("button", { name: "Run checks" }));
    await waitFor(() =>
      expect(run).toHaveBeenLastCalledWith("t1", { id: "", name: "", languages: ["nb", "de"] }),
    );
  });
});
