// What the tests of the review queue's panes share: a member of a workspace on
// the mock server, and the pane drawn for one item.
import type { ReactNode } from "react";
import { render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { QueueEntry } from "@neokapi/project-screens";
import { readKapiMart } from "@neokapi/project-screens/fixtures";
import { vi } from "vite-plus/test";
import type { ApiAdapter } from "../api/adapter";
import type { Answered, EntryDetailProps } from "../components/review/entryDetail";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { Workspace } from "../types/api";

export const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

export function renderPane(adapter: ApiAdapter, ui: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const all = (children: ReactNode) => (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>{children}</WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>
  );
  return { client, ...render(all(ui)) };
}

/** The props every pane is given, with the entry of the test. */
export function paneProps(entry: QueueEntry) {
  return {
    entry,
    read: vi.fn(readKapiMart),
    onOpenDocument: vi.fn(),
    onAnswered: vi.fn<(answer: Answered) => void>(),
    onOpenChange: vi.fn<(id: string) => void>(),
    gone: <p>It no longer waits.</p>,
  } satisfies EntryDetailProps;
}

/** The button of an act on the item. */
export const act = (id: string) =>
  document.querySelector<HTMLButtonElement>(`[data-slot="review-${id}"]`)!;
