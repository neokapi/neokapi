// @vitest-environment jsdom
//
// Comparing a stream over a server of its own: the parts it asks for, and the
// page each text opens.
import { afterEach, expect, it } from "vite-plus/test";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import {
  ApiProvider,
  RestApiAdapter,
  StreamActionsProvider,
  useStreamActions,
  type ProjectInfo,
  type StreamChange,
} from "@neokapi/ui";
import { StreamDialogs } from "./stream-dialogs";

const project = {
  id: "p1",
  name: "Travel",
  default_source_language: "en",
  target_languages: ["nb"],
  streams: [{ name: "autumn", parent: "main" }],
} as unknown as ProjectInfo;

const change = (n: number, over: Partial<StreamChange> = {}): StreamChange => ({
  change_type: "added",
  place: { doc: "docs/tickets.md", block: `b${n}` },
  source: [{ text: `Text ${n}` }],
  ...over,
});

const realFetch = globalThis.fetch;
afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

function Compare() {
  const { actions } = useStreamActions();
  return <button onClick={() => actions.onDiffStream?.("autumn")}>Compare</button>;
}

/** The dialogs in a router, over a server that answers with these parts by offset. */
async function open(parts: Record<string, object>) {
  const asked: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = new URL(input instanceof Request ? input.url : String(input), "http://server");
    if (!url.pathname.endsWith("/streams/autumn/diff")) return Response.json([]);
    const offset = url.searchParams.get("offset") ?? "0";
    asked.push(offset);
    return Response.json({ stream_name: "autumn", parent_name: "main", ...parts[offset] });
  }) as typeof fetch;

  const root = createRootRoute({ component: Outlet });
  const documents = createRoute({
    getParentRoute: () => root,
    path: "/",
    component: () => (
      <StreamActionsProvider>
        <Compare />
        <StreamDialogs ws="acme" project={project} run={(act) => act()} />
      </StreamActionsProvider>
    ),
  });
  const place = createRoute({
    getParentRoute: () => root,
    path: "$",
    component: () => <p>Page</p>,
  });
  const router = createRouter({
    routeTree: root.addChildren([documents, place]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={new RestApiAdapter("http://server")}>
        <RouterProvider router={router as never} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Compare" }));
  await screen.findByRole("dialog", { name: "autumn compared with main" });
  return { user, asked };
}

it("adds the next part to the ones it shows", async () => {
  const { user, asked } = await open({
    "0": { added: 3, modified: 0, removed: 0, changes: [change(1), change(2)] },
    "2": { added: 3, modified: 0, removed: 0, changes: [change(3)] },
  });
  expect(screen.getAllByRole("listitem")).toHaveLength(2);
  await user.click(screen.getByRole("button", { name: "Show 1 more" }));
  await waitFor(() => expect(screen.getAllByRole("listitem")).toHaveLength(3));
  expect(screen.queryByRole("button", { name: /^Show/ })).toBeNull();
  expect(asked).toEqual(["0", "2"]);
});

it("compares again when there is no next part any more", async () => {
  const { user, asked } = await open({
    "0": { added: 3, modified: 0, removed: 0, changes: [change(1), change(2)] },
    "2": { added: 0, modified: 0, removed: 0, changes: [] },
  });
  await user.click(screen.getByRole("button", { name: "Show 1 more" }));
  await waitFor(() => expect(asked).toEqual(["0", "2", "0"]));
  expect(screen.getAllByRole("listitem")).toHaveLength(2);
});

it("opens a text at its place, in the stream that has it", async () => {
  await open({
    "0": {
      added: 1,
      modified: 0,
      removed: 1,
      changes: [
        change(1, { locale: "nb", text: [{ text: "Tekst" }] }),
        change(2, { change_type: "removed" }),
      ],
    },
  });
  expect(
    screen.getByText("Tekst").closest("[data-sensitive]"),
    "kept out of recordings",
  ).not.toBeNull();
  const [here, there] = screen.getAllByRole("link").map((a) => a.getAttribute("href"));
  expect(here).toMatch(/^\/acme\/p\/p1\/s\/autumn\/at\/docs\/tickets\.md/);
  expect(here).toContain("b1");
  expect(there).toMatch(/^\/acme\/p\/p1\/s\/main\/at\/docs\/tickets\.md/);
});
