/**
 * Component tests for the item preview: a row opens the reading rather than an
 * editor, a row's own actions do not, the editors are reached only from the
 * preview's explicit actions, and the document is one paged, cached query.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { FilePreview } from "../components/FilePreview";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { BreadcrumbProvider } from "../context/BreadcrumbContext";
import { createMockAdapter, type MockAdapter } from "../stories/mock-adapter";
import type { Workspace } from "../types/api";

const mockWorkspace: Workspace = {
  id: "ws-1",
  name: "Demo Workspace",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function wrap(ui: React.ReactNode, adapter: MockAdapter, qc?: QueryClient) {
  const client = qc ?? new QueryClient({ defaultOptions: { queries: { retry: false } } });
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

describe("FilePreview — the sheet reads an item and hands off deliberately", () => {
  it("stays closed until an item is named, then shows its name and format", async () => {
    const adapter = createMockAdapter();
    const { rerender } = render(
      wrap(
        <FilePreview projectId="proj-1" itemName={null} format="markdown" onClose={vi.fn()} />,
        adapter,
      ),
    );
    expect(screen.queryByTestId("file-preview")).toBeNull();

    rerender(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          format="markdown"
          onClose={vi.fn()}
        />,
        adapter,
      ),
    );
    const sheet = await screen.findByTestId("file-preview");
    expect(sheet).toHaveTextContent("docs/releasing.md");
    expect(sheet).toHaveTextContent("markdown");
  });

  it("reads the document as one paged query per locale, not one per block", async () => {
    const adapter = createMockAdapter();
    const list = vi.spyOn(adapter, "getFileBlocks");
    const blockHTML = vi.spyOn(adapter, "renderBlockHTML");

    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          targetLocales={["fr-FR"]}
          onClose={vi.fn()}
        />,
        adapter,
      ),
    );

    await waitFor(() => expect(list).toHaveBeenCalled());
    expect(list.mock.calls[0][4]).toMatchObject({ locale: "fr-FR", limit: 500, offset: 0 });
    expect(blockHTML).not.toHaveBeenCalled();
  });

  it("serves a second mount of the same item from the cache", async () => {
    const adapter = createMockAdapter();
    const list = vi.spyOn(adapter, "getFileBlocks");
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const props = {
      projectId: "proj-1",
      itemName: "docs/releasing.md",
      targetLocales: ["fr-FR"],
      onClose: vi.fn(),
    };

    render(wrap(<FilePreview {...props} />, adapter, qc));
    await waitFor(() => expect(list).toHaveBeenCalled());
    const first = list.mock.calls.length;

    render(wrap(<FilePreview {...props} />, adapter, qc));
    await waitFor(() => expect(screen.getAllByTestId("file-preview").length).toBe(2));
    expect(list.mock.calls.length).toBe(first);
  });

  it("offers only the actions the consumer wired, and passes the item name back", async () => {
    const adapter = createMockAdapter();
    const onOpenTranslate = vi.fn();
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          onClose={vi.fn()}
          onOpenTranslate={onOpenTranslate}
        />,
        adapter,
      ),
    );

    expect(screen.queryByTestId("file-preview-review")).toBeNull();
    expect(screen.queryByTestId("file-preview-pre-process")).toBeNull();

    await userEvent.click(screen.getByTestId("file-preview-translate"));
    expect(onOpenTranslate).toHaveBeenCalledWith("docs/releasing.md");
  });

  it("closes on Escape", async () => {
    const adapter = createMockAdapter();
    const onClose = vi.fn();
    render(
      wrap(
        <FilePreview projectId="proj-1" itemName="docs/releasing.md" onClose={onClose} />,
        adapter,
      ),
    );
    await screen.findByTestId("file-preview");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(onClose).toHaveBeenCalled());
  });

  it("names the single target language on the toggle, and offers no selector for it", async () => {
    const adapter = createMockAdapter();
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          targetLocales={["fr-FR"]}
          onClose={vi.fn()}
        />,
        adapter,
      ),
    );
    const toggle = await screen.findByTestId("file-preview-side");
    expect(toggle).toHaveTextContent("Source");
    expect(screen.queryByTestId("file-preview-locale")).toBeNull();
  });

  it("offers a locale selector once the project targets more than one language", async () => {
    const adapter = createMockAdapter();
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          targetLocales={["fr-FR", "de-DE"]}
          onClose={vi.fn()}
        />,
        adapter,
      ),
    );
    expect(await screen.findByTestId("file-preview-locale")).toBeInTheDocument();
  });

  it("has no reading toggle when the project targets no language", async () => {
    const adapter = createMockAdapter();
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName="docs/releasing.md"
          targetLocales={[]}
          onClose={vi.fn()}
        />,
        adapter,
      ),
    );
    await screen.findByTestId("file-preview");
    expect(screen.queryByTestId("file-preview-side")).toBeNull();
  });
});

describe("FilePreview — reading in context follows the collection", () => {
  // The index the collection's host publishes says which items have a story.
  const STORY_INDEX = {
    entries: {
      "components-reachpanel--default": {
        id: "components-reachpanel--default",
        title: "Components/ReachPanel",
        name: "Default",
        importPath: "./src/context-hub/changes/ReachPanel.stories.tsx",
      },
    },
  };

  beforeEach(() => {
    // Only a deployment with an embed origin may frame a story.
    vi.stubEnv("VITE_EMBED_ORIGIN", "https://embed.example.dev");
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) =>
        String(input).includes("/preview/index")
          ? Promise.resolve(new Response(JSON.stringify(STORY_INDEX)))
          : Promise.resolve(new Response("{}", { status: 404 })),
      ),
    );
  });
  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  const open = (preview?: { kind: string; url: string }, file = "ReachPanel") =>
    render(
      wrap(
        <FilePreview
          projectId="proj-1"
          itemName={`ui/src/context-hub/changes/${file}.kbf.json`}
          sourcePath={`../ui/src/context-hub/changes/${file}.tsx`}
          targetLocales={["fr-FR"]}
          collection={{ id: "c1", preview }}
          onClose={vi.fn()}
        />,
        createMockAdapter(),
      ),
    );
  const storybook = { kind: "storybook", url: "https://neokapi.github.io/storybook/bowrain/" };

  it("offers it when a story in the collection's host renders the item", async () => {
    open(storybook);
    expect(await screen.findByTestId("file-preview-reading")).toBeInTheDocument();
  });

  it.each([
    ["the collection declares no host", undefined, undefined],
    [
      "the client knows no way into the host",
      { kind: "ladle", url: "https://example.dev/ladle/" },
      undefined,
    ],
    ["no story renders the item", storybook, "Other"],
  ])("offers nothing when %s", async (_, preview, file) => {
    open(preview, file);
    await screen.findByRole("dialog");
    expect(screen.queryByTestId("file-preview-reading")).not.toBeInTheDocument();
  });
});
