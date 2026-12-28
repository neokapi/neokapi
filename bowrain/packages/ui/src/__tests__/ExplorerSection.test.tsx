/**
 * Explore for a project: the map is above the search, and its place is kept
 * from the start, before the project of the address is known.
 */
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { ExplorerSection } from "../context-explorer/ExplorerSection";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { createMockAdapter } from "../stories/mock-adapter";
import type { Workspace } from "../types/api";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo Workspace",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function open(project?: string) {
  const adapter = createMockAdapter();
  const read = vi.spyOn(adapter, "listProjects").mockReturnValue(new Promise(() => {}));
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>
          <ExplorerSection
            scope={project ? { project } : undefined}
            link={(_at, props) => <span {...props} />}
          />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return read;
}

/** The grey shapes above the search. */
const above = () => {
  const search = screen.getByTestId("search-panel");
  return [...document.querySelectorAll("[data-slot='skeleton']")].filter(
    (s) => s.compareDocumentPosition(search) & Node.DOCUMENT_POSITION_FOLLOWING,
  );
};

describe("Explore while the projects load", () => {
  it("keeps the place of the map for the project of the address", async () => {
    const read = open("proj-1");
    await waitFor(() => expect(read).toHaveBeenCalled());
    expect(above().length).toBeGreaterThan(0);
  });

  it("has no place for a map without a project", async () => {
    const read = open();
    await waitFor(() => expect(read).toHaveBeenCalled());
    expect(above()).toHaveLength(0);
  });
});
