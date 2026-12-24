/**
 * `sourceLocale` from FilePreview to DocumentPreview. In a file of its own
 * because it stubs out DocumentPreview to capture the prop, and the other tests
 * of FilePreview draw it.
 */
import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClientProvider, QueryClient } from "@tanstack/react-query";

import { FilePreview } from "../components/FilePreview";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { BreadcrumbProvider } from "../context/BreadcrumbContext";
import { createMockAdapter } from "../stories/mock-adapter";
import type { Workspace } from "../types/api";

const capturedProps: { sourceLocale?: string }[] = [];

vi.mock("../components/editor/DocumentPreview", () => ({
  DocumentPreview: (props: { sourceLocale?: string }) => {
    capturedProps.push(props);
    return null;
  },
}));

const mockWorkspace: Workspace = {
  id: "ws-1",
  name: "Demo Workspace",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function wrap(ui: React.ReactNode) {
  const adapter = createMockAdapter();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={mockWorkspace}>
          <BreadcrumbProvider>{ui}</BreadcrumbProvider>
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>
  );
}

describe("FilePreview → DocumentPreview — sourceLocale", () => {
  it.each(["ar-EG", undefined])("passes %s on, and guesses none", async (sourceLocale) => {
    capturedProps.length = 0;
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          targetLocales={["fr-FR"]}
          sourceLocale={sourceLocale}
          onClose={vi.fn()}
        />,
      ),
    );
    await screen.findByTestId("file-preview");
    expect(capturedProps.at(-1)?.sourceLocale).toBe(sourceLocale);
  });
});
