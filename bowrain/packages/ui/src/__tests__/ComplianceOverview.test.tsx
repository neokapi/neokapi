import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import type { ScoreTrend, VoiceSummary } from "../voice/types";
import { ComplianceOverview } from "../context-hub/compliance/ComplianceOverview";
import { trendPoints } from "../context-hub/compliance/ScoreTrendChart";

const none: VoiceSummary = { stream: "main", overall: null, texts: 0, waiting: 0, languages: [] };

const scored: VoiceSummary = {
  stream: "live",
  overall: 92,
  texts: 300,
  waiting: 0,
  dimensions: [{ dimension: "vocabulary", score: 92, penalty: 8, issues: 12 }],
  languages: [
    { locale: "de", profile_id: "small", overall: 99, texts: 20, waiting: 0, issues: 1 },
    { locale: "fr", profile_id: "large", overall: 91, texts: 280, waiting: 0, issues: 11 },
  ],
};

const day = (date: string, avg_score: number, waiting = 0): ScoreTrend => ({
  date,
  avg_score,
  count: 300,
  waiting,
});

function renderOverview(
  getVoiceSummary: () => Promise<VoiceSummary>,
  trend: ScoreTrend[] | Error,
  picked?: string,
) {
  const adapter = {
    listProjects: vi.fn().mockResolvedValue([
      { id: "p-1", name: "Website", default_stream: "live" },
      { id: "p-2", name: "Shop", default_stream: "main" },
    ]),
    listVoiceProfiles: vi.fn().mockResolvedValue([
      { id: "small", name: "Small", min_score: 50 },
      { id: "large", name: "Large", min_score: 95 },
    ]),
    getVoiceSummary: vi.fn(getVoiceSummary),
    getVoiceTrends: vi.fn(async () => {
      if (trend instanceof Error) throw trend;
      return trend;
    }),
    getVoiceDrift: vi.fn().mockResolvedValue({
      drifted: false,
      recent_avg: 0,
      baseline_avg: 0,
      drop: 0,
      recent_days: 7,
      recent_count: 0,
    }),
  } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider
          initialWorkspace={{
            id: "ws-1",
            name: "Demo",
            slug: "demo",
            description: "",
            logo_url: "",
            type: "personal",
            role: "owner",
          }}
        >
          <ComplianceOverview projectId={picked} />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { adapter, ...view };
}

const trendOf = (container: HTMLElement) => container.querySelector("[data-slot='voice-trend']");

describe("ComplianceOverview", () => {
  it("shows the project's default stream against the bar of the voice that governs most of it", async () => {
    const { adapter, container } = renderOverview(async () => scored, [day("2026-12-20", 92)]);

    expect(await screen.findByText("300 translations scored")).toBeInTheDocument();
    expect(screen.queryByText(/still wait/)).not.toBeInTheDocument();
    expect(adapter.getVoiceSummary).toHaveBeenCalledWith("demo", "p-1", "live");
    expect(adapter.getVoiceTrends).toHaveBeenCalledWith("demo", "p-1", "live");
    expect(adapter.getVoiceDrift).toHaveBeenCalledWith("demo", "p-1", { stream: "live" });
    expect(container.querySelector(".stroke-warning-ink")).not.toBeNull();
    expect(trendOf(container)).not.toBeNull();
  });

  it("follows the project picked for the page, and offers no choice of its own", async () => {
    const { adapter } = renderOverview(async () => scored, [], "p-2");
    expect(await screen.findByText("300 translations scored")).toBeInTheDocument();
    expect(adapter.getVoiceSummary).toHaveBeenCalledExactlyOnceWith("demo", "p-2", "main");
    expect(screen.queryByRole("combobox")).toBeNull();
  });

  it("says how many wait, and leaves the day a pass runs on out of the trend", async () => {
    const { container } = renderOverview(
      async () => ({ ...scored, texts: 10, waiting: 290 }),
      [day("2026-12-24", 40, 290)],
    );

    expect(await screen.findByText("290 still wait for a score")).toBeInTheDocument();
    expect(screen.getByText(/No trend yet\. It starts on the first day/)).toBeInTheDocument();
    expect(trendOf(container)).toBeNull();
    expect(screen.queryByText("0")).not.toBeInTheDocument();
  });

  it("draws no zero for a project with no score", async () => {
    renderOverview(async () => none, []);

    expect(await screen.findByText("No voice scores yet")).toBeInTheDocument();
    expect(screen.queryByText("0")).not.toBeInTheDocument();
  });

  it("does not call a failed read an empty project", async () => {
    renderOverview(async () => {
      throw new Error("503");
    }, []);

    expect(await screen.findByText("The scores could not be read")).toBeInTheDocument();
    expect(screen.queryByText("No voice scores yet")).not.toBeInTheDocument();
  });

  it("does not call a failed read of the trend a trend that has not started", async () => {
    renderOverview(async () => scored, new Error("503"));

    expect(await screen.findByText(/The trend could not be read/)).toBeInTheDocument();
    expect(screen.getByText("300 translations scored")).toBeInTheDocument();
    expect(screen.queryByText(/No trend yet/)).not.toBeInTheDocument();
  });
});

describe("trendPoints", () => {
  it("leaves out the days with translations still waiting", () => {
    expect(
      trendPoints([day("2026-12-20", 91.6), day("2026-12-22", 40, 7), day("2026-12-23", 92)]),
    ).toEqual([
      { at: Date.UTC(2026, 11, 20), score: 92, count: 300 },
      { at: Date.UTC(2026, 11, 23), score: 92, count: 300 },
    ]);
  });
});
