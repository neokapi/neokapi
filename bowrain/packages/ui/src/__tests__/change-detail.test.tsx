import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { apiErrorFromResponse } from "../errors/ApiError";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";
import type { ChangeSetDetail, ChangeSetImpact } from "../types/brand-graph";
import { ChangeDetailView } from "../context-hub/changes/ChangeDetailView";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

const change: ChangeSetDetail = {
  id: "cs-1",
  workspace_id: "ws-1",
  name: 'Mark "utilize" (en-US) forbidden',
  status: "approved",
  created_by: "u-alex",
  created_at: "2026-06-01T09:00:00Z",
  updated_at: "2026-06-01T09:00:00Z",
  governed: true,
  solo_review: false,
  ops: [],
  reviews: [],
  pilots: [],
};

/** What a submitted change-set answers with: counts, without what is behind them. */
const summary = {
  stored: true,
  total_blocks: 4,
  affected_blocks: 2,
  new_violations: 2,
  resolved: 0,
  words: 12,
  projects: null,
  samples: null,
} as unknown as ChangeSetImpact;

const measured: ChangeSetImpact = {
  ...summary,
  stored: false,
  projects: [],
  samples: [
    {
      project_id: "p-web",
      stream: "main",
      locale: "en-US",
      item_name: "pricing.md",
      block_id: "b-1",
      text: "Utilize the dashboard to change your plan.",
      new_violations: 1,
    },
  ],
};

function renderChange(overrides: Partial<ApiAdapter>) {
  const adapter = {
    getChangeset: vi.fn().mockResolvedValue(change),
    getChangesetBlastRadius: vi.fn().mockResolvedValue(summary),
    getCurrentUser: vi.fn().mockResolvedValue({ id: "u-maria" }),
    listMembers: vi.fn().mockResolvedValue([]),
    ...overrides,
  } as unknown as ApiAdapter;
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>
          <ChangeDetailView changesetId="cs-1" onBack={vi.fn()} />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
}

describe("ChangeDetailView", () => {
  it("shows the affected text on request, which a stored summary leaves out", async () => {
    const user = userEvent.setup();
    const refreshChangesetBlastRadius = vi.fn().mockResolvedValue(measured);
    renderChange({ refreshChangesetBlastRadius });

    const show = await screen.findByRole("button", { name: "Show affected text" });
    expect(screen.queryByText(/across 0 projects/)).not.toBeInTheDocument();
    await user.click(show);

    expect(await screen.findByText(measured.samples![0].text)).toBeInTheDocument();
    expect(refreshChangesetBlastRadius).toHaveBeenCalledWith("demo", "cs-1");
    expect(screen.queryByRole("button", { name: "Show affected text" })).not.toBeInTheDocument();
  });

  it("names the operations a merge was refused over", async () => {
    const user = userEvent.setup();
    const body = JSON.stringify({
      error: "change-set has stale-draft conflicts",
      conflicts: [{ seq: 1, concept_id: "c-use", reason: "the term's status has changed" }],
    });
    renderChange({ mergeChangeset: vi.fn().mockRejectedValue(apiErrorFromResponse(409, body)) });

    await user.click(await screen.findByRole("button", { name: "Merge" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(
      Array.from(dialog.querySelectorAll("button")).find((b) => b.textContent === "Merge")!,
    );
    await waitFor(() => expect(screen.getByText("the term's status has changed")).toBeVisible());
  });
});
