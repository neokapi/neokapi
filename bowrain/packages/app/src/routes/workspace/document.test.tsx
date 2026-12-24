// @vitest-environment jsdom
//
// The page a link to a place opens, in a router and over a server of its own:
// what it asks for, where it goes, and the links it gives out.
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import type { Passage, PassageRequest, PassageUnit } from "@neokapi/contract-types";
import { passageLink } from "@neokapi/kapi-format";
import { ApiProvider, RestApiAdapter, WorkspaceProvider } from "@neokapi/ui";
import { passageHistory, passageSearch } from "../../passage-link";
import { DocumentRoute } from "./document";

const DOC = "docs/kunde/prices list.md";
const SITE = { workspace: "acme", project: "p1", stream: "main" };

const said = (says: string, rev: string) => ({ rev, runs: [{ text: says }] });
const units: PassageUnit[] = [
  ["h1", "heading", "Prices", "Priser"],
  ["p1", "paragraph", "The price holds for a year.", "Prisen gjelder i ett år."],
  ["p2", "paragraph", "Ask before you order more.", "Spør før du bestiller mer."],
].map(([block, role, source, edition]) => ({
  ref: { doc: DOC, block },
  role: role as PassageUnit["role"],
  source: said(source, "r:1"),
  edition: said(edition, "r:2"),
}));

const answer = ({ ref }: PassageRequest): Passage => ({
  schema: "kapi.passage/v1",
  ref,
  ...(ref.words ? { words: { found: false } } : {}),
  document: { doc: DOC, title: "Prices", language: "en" },
  container: { kind: "document", title: "Prices", more_before: false, more_after: false },
  units,
  rung: "laid_out",
  ladder: [{ rung: "laid_out", reached: true }],
  marks: [],
});

afterEach(cleanup);

describe("the page of a document", () => {
  const copied: string[] = [];
  beforeEach(() => {
    copied.length = 0;
    const writeText = async (link: string) => void copied.push(link);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
  });

  function open(link: string) {
    const urls: string[] = [];
    const asked: PassageRequest[] = [];
    const api = new RestApiAdapter("", null, async (url, init) => {
      urls.push(decodeURIComponent(url.replace(/\+/g, " ")));
      if (!url.endsWith("/passages/read")) return Response.json([]);
      asked.push(JSON.parse(String(init?.body)));
      return Response.json(answer(asked[asked.length - 1]));
    });
    const root = createRootRoute({ component: Outlet });
    const workspace = createRoute({
      getParentRoute: () => root,
      path: "$workspace",
      beforeLoad: () => ({ activeWorkspace: { slug: "acme" } }),
    });
    const at = (path: "at" | "read", component: () => React.ReactNode) =>
      createRoute({
        getParentRoute: () => workspace,
        path: `p/$projectId/s/$stream/${path}/$`,
        component,
        validateSearch: passageSearch,
      });
    const history = passageHistory(createMemoryHistory({ initialEntries: ["/"] }));
    history.push(link);
    const router = createRouter({
      routeTree: root.addChildren([
        workspace.addChildren([at("at", DocumentRoute), at("read", () => <p>The Reader</p>)]),
      ]),
      history,
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={api}>
          <WorkspaceProvider>
            <RouterProvider router={router} />
          </WorkspaceProvider>
        </ApiProvider>
      </QueryClientProvider>,
    );
    return { asked, urls, history };
  }

  const link = (at: { block?: string; edition?: string; words?: string }) =>
    passageLink({ ...SITE, server: window.location.origin, doc: DOC, ...at });
  const path = (at: Parameters<typeof link>[0]) => link(at).slice(window.location.origin.length);
  const place = () => document.querySelector("[data-passage-place]")?.textContent;

  it("reads the document at the place the link names, with its edition and its words", async () => {
    const at = { block: "p1", edition: "nb", words: "gjelder i to år" };
    const { asked, urls } = open(path(at));
    await waitFor(() => expect(place()).toContain("Prisen gjelder i ett år."));
    expect(asked).toEqual([{ ref: { doc: DOC, ...at }, extent: "document" }]);
    for (const url of urls) expect(url).not.toContain("gjelder");
    expect(document.title).toBe(`${DOC} · Bowrain`);
  });

  it("follows the reader in its address, without a step back for each text", async () => {
    const { asked, history } = open(path({ block: "p1", edition: "nb", words: "ett år" }));
    fireEvent.click(await screen.findByText("Spør før du bestiller mer."));
    await waitFor(() => expect(place()).toContain("Spør før du bestiller mer."));
    expect(history.location.href).toBe(path({ block: "p2", edition: "nb" }));
    expect(history.location.state.exactWords).toBeUndefined();
    expect(asked).toHaveLength(1);
    act(() => history.back());
    expect(history.location.href).toBe("/");
  });

  it("gives out the link that opens the place", async () => {
    open(path({ block: "p2" }));
    fireEvent.click(await screen.findByRole("button", { name: "Copy link" }));
    expect(copied).toEqual([link({ block: "p2" })]);
  });

  it("leads to the findings and the rules of the document, at the same text", async () => {
    const { history } = open(path({ block: "p2" }));
    fireEvent.click(await screen.findByRole("button", { name: "Findings and rules" }));
    await screen.findByText("The Reader");
    expect(history.location.href).toBe(path({ block: "p2" }).replace("/at/", "/read/"));
  });
});
