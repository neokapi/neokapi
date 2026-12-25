// Verify that voice-hub surfaces use server aggregate endpoints and do not
// recompute totals from paginated concept lists.
import { describe, it, expect, vi } from "vite-plus/test";
import type { ReactNode } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";
import type { ChangeSet } from "../types/brand-graph";
import { PendingConceptChanges } from "../context-hub/concepts/PendingConceptChanges";
import { TermLanguages } from "../context-hub/concepts/TermLanguages";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function mockAdapter(overrides: Partial<ApiAdapter> = {}): ApiAdapter {
  return {
    listConcepts: vi.fn().mockResolvedValue({ concepts: [], total_count: 0 }),
    listMarkets: vi.fn().mockResolvedValue([]),
    listMembers: vi.fn().mockResolvedValue([]),
    listChangesets: vi.fn().mockResolvedValue([]),
    listVoiceProfiles: vi.fn().mockResolvedValue([]),
    getVoiceRollup: vi.fn().mockResolvedValue({ projects: [], total: 0, limit: 50, offset: 0 }),
    getConceptStatusCounts: vi.fn().mockResolvedValue({ total: 0, by_status: {} }),
    getConceptLocaleCoverage: vi.fn().mockResolvedValue({ total: 0, locales: [] }),
    refreshChangesetBlastRadius: vi.fn(),
    getChangeset: vi.fn(),
    getConceptStory: vi.fn(),
    listProjects: vi.fn().mockResolvedValue([]),
    ...overrides,
  } as unknown as ApiAdapter;
}

function renderWithProviders(ui: ReactNode, adapter: ApiAdapter) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>{ui}</WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
}

function changeset(partial: Partial<ChangeSet>): ChangeSet {
  return {
    id: "cs-1",
    workspace_id: "ws-1",
    name: "Prefer ‘Paiement’",
    status: "in_review",
    created_by: "sam",
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-13T00:00:00Z",
    submitted_at: "2026-06-13T00:00:00Z",
    ...partial,
  };
}

describe("TermLanguages", () => {
  it("reads coverage over the workspace, not over a page of concepts", async () => {
    const adapter = mockAdapter({
      getConceptLocaleCoverage: vi.fn().mockResolvedValue({
        total: 4000,
        locales: [
          { locale: "en-US", present: 4000, total: 4000, pct: 100 },
          { locale: "de-DE", present: 1200, total: 4000, pct: 30 },
        ],
      }),
    });
    renderWithProviders(<TermLanguages />, adapter);

    // The totals are the workspace's, so they can exceed any page size.
    expect(await screen.findByText("4,000 of 4,000")).toBeInTheDocument();
    expect(screen.getByText("1,200 of 4,000")).toBeInTheDocument();
    expect(adapter.listConcepts).not.toHaveBeenCalled();
  });

  it("says what opens beside the list while no term is in a language", async () => {
    renderWithProviders(<TermLanguages />, mockAdapter());
    expect(await screen.findByText("Choose a term to see it here")).toBeInTheDocument();
  });
});

describe("PendingConceptChanges", () => {
  it("counts ops from the list row instead of reading each change-set", async () => {
    const adapter = mockAdapter({
      listChangesets: vi.fn().mockResolvedValue([changeset({ ops_count: 57 })]),
    });
    renderWithProviders(<PendingConceptChanges />, adapter);

    await waitFor(() => expect(screen.getByText("57")).toBeInTheDocument());
    expect(screen.getByText(/changes ·/)).toBeInTheDocument();
    expect(adapter.getChangeset).not.toHaveBeenCalled();
  });

  it("lists the change that has waited longest first", async () => {
    const adapter = mockAdapter({
      listChangesets: vi
        .fn()
        .mockResolvedValue([
          changeset({ id: "new", name: "Newer", submitted_at: "2026-06-05T00:00:00Z" }),
          changeset({ id: "old", name: "Older", submitted_at: "2026-06-02T00:00:00Z" }),
        ]),
    });
    renderWithProviders(<PendingConceptChanges />, adapter);

    await screen.findByText("Older");
    expect(screen.getAllByRole("listitem").map((row) => row.textContent)).toEqual([
      expect.stringContaining("Older"),
      expect.stringContaining("Newer"),
    ]);
  });
});
