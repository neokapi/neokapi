// @vitest-environment jsdom
//
// Home in a router and over a server of its own: what it asks for, the number
// it shows, what it says to whom, and where its rows lead.
import { afterEach, describe, expect, it } from "vite-plus/test";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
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
  WorkspaceProvider,
  useApi,
  type PermissionName,
  type StoppedDrafting,
  type Workspace,
} from "@neokapi/ui";
import { queueTotal, type QueueCounts } from "@neokapi/project-screens";
import { reviewCountsQueryOptions } from "../../queries";
import { projectSearch, useProjectScope } from "../project-scope";
import { byProject } from "./choose-project";
import { ProjectHomeRoute, WorkspaceHomeRoute } from "./home";

const COUNTS: QueueCounts = {
  kinds: [
    { kind: "change", waiting: 2 },
    { kind: "source", waiting: 0 },
    { kind: "translation", waiting: 17 },
  ],
  languages: [
    { locale: "de", waiting: 12 },
    { locale: "nb", waiting: 5 },
  ],
};
const project = (id: string, over: object = {}) => ({
  id,
  name: `Project ${id}`,
  default_source_language: "en",
  target_languages: ["de", "nb"],
  default_stream: "main",
  item_count: 3,
  modified_at: "2026-12-20T10:00:00Z",
  ...over,
});
const stats = {
  locale_stats: [
    {
      locale: "de",
      total_blocks: 100,
      translated_blocks: 90,
      approved_blocks: 40,
      failing_checks: 3,
    },
    { locale: "nb", total_blocks: 100, translated_blocks: 100, approved_blocks: 100 },
  ],
};
const paused = (reason: string, over: Partial<StoppedDrafting> = {}): StoppedDrafting => ({
  project: { id: "p1", name: "Travel" },
  stream: "main",
  reason,
  ...over,
});

afterEach(cleanup);

/** The number the menu shows beside Review. */
function Menu() {
  const { projectId, stream } = useProjectScope();
  const { data } = useQuery(reviewCountsQueryOptions(useApi(), "acme", projectId, stream));
  return <nav>Review {data ? queueTotal(data) : "…"}</nav>;
}

function open(
  address: string,
  {
    role = "member",
    may = ["view_content"],
    projects = [project("p1")],
    stopped = [],
    refuse,
    counts = COUNTS,
  }: {
    role?: string;
    may?: PermissionName[];
    projects?: object[];
    stopped?: StoppedDrafting[];
    refuse?: string;
    counts?: QueueCounts;
  } = {},
) {
  const asked: string[] = [];
  const api = new RestApiAdapter("", null, async (url, init) => {
    const { pathname, search } = new URL(url, "http://host");
    const path = pathname.replace("/api/v1/acme", "");
    asked.push(`${init?.method ?? "GET"} ${path}${search}`);
    if (init?.method === "POST" && refuse) return Response.json({ error: refuse }, { status: 409 });
    if (path === "/projects") {
      return Response.json(init?.method === "POST" ? project("new", { item_count: 0 }) : projects);
    }
    if (path.includes("/items/"))
      return Response.json({ error: "No space left." }, { status: 507 });
    if (path.includes("/review/queue")) return Response.json({ entries: [], counts });
    if (path.endsWith("/feed")) return Response.json({ entries: [] });
    if (path.endsWith("/drafting")) return Response.json({ stopped });
    if (path.endsWith("/permissions")) return Response.json({ permissions: may, languages: [] });
    if (path.includes("/dashboard/")) return Response.json(stats);
    if (path.includes("/convergence/streams/")) {
      return Response.json({ project_id: "p1", stream: "main", state: "behind", work: {} });
    }
    const one = projects.find((p) => path === `/${(p as { id: string }).id}`);
    return Response.json(one ?? []);
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme", name: "Acme", role } }),
    component: () => (
      <>
        <Menu />
        <Outlet />
      </>
    ),
  });
  const home = createRoute({
    getParentRoute: () => root,
    path: "/$workspace",
    validateSearch: projectSearch,
    component: byProject(ProjectHomeRoute as never, WorkspaceHomeRoute as never),
  });
  const elsewhere = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/$place/$",
    component: () => <h1>Elsewhere</h1>,
  });
  const router = createRouter({
    routeTree: root.addChildren([home, elsewhere]),
    history: createMemoryHistory({ initialEntries: [address] }),
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ApiProvider adapter={api}>
        <WorkspaceProvider initialWorkspace={{ slug: "acme" } as Workspace}>
          <RouterProvider router={router as never} />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { asked, router };
}

const needsYou = async () =>
  (await screen.findByText("Needs you")).closest<HTMLElement>('[data-slot="needs-you"]')!;
const href = (el: HTMLElement) => decodeURIComponent(el.getAttribute("href")!);

describe("Home", () => {
  it.each([
    ["every project", "/acme", undefined],
    ["the picked project", "/acme?project=p1", "p1"],
  ])("shows the number of the menu for %s, and a row for every part of it", async (_, at, id) => {
    const { asked } = open(at);
    const section = within(await needsYou());
    expect(await section.findByText("19")).toBeInTheDocument();
    expect(await screen.findByText("Review 19")).toBeInTheDocument();
    const rows = section.getAllByRole("listitem");
    const sum = rows.reduce((n, r) => n + Number(/^\d+/.exec(r.textContent ?? "")![0]), 0);
    expect(sum).toBe(19);
    // Both read it once, and the same way.
    const reads = asked.filter((a) => a.includes("/review/queue"));
    expect(reads).toHaveLength(1);
    expect(new URLSearchParams(reads[0].split("?")[1]).get("project")).toBe(id ?? null);
    const row = section.getByRole("link", { name: "Translations" });
    expect(href(row)).toBe(`/acme/review?${id ? "project=p1&" : ""}kind=translation`);
    expect(href(section.getByRole("link", { name: /de.*12/i }))).toContain("locale=de");
  });

  it("says that nothing waits", async () => {
    open("/acme", { counts: { kinds: [], languages: [] } });
    expect(await screen.findByText("Nothing waits for you")).toBeInTheDocument();
    expect(await screen.findByText("Review 0")).toBeInTheDocument();
  });

  it("starts a new workspace with its first project", async () => {
    const { asked, router } = open("/acme", { projects: [] });
    expect(await screen.findByTestId("empty-projects")).toBeInTheDocument();
    expect(screen.queryByText("Needs you")).toBeNull();
    expect(asked.some((a) => a.includes("/feed"))).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: /sample project/i }));
    await waitFor(() => expect(router.state.location.search).toEqual({ project: "new" }));
  });

  it("takes the reader to the documents when the dropped files did not arrive", async () => {
    const { router } = open("/acme", { projects: [] });
    fireEvent.drop(await screen.findByTestId("onboarding-dropzone"), {
      dataTransfer: { files: [new File(["{}"], "a.json")] },
    });
    fireEvent.change(await screen.findByTestId("project-name-input"), {
      target: { value: "Docs" },
    });
    fireEvent.click(screen.getByTestId("create-project-submit"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/acme/content"));
    expect(router.state.location.search).toEqual({ project: "new" });
    expect(router.state.location.state.upload?.failed).toContain("No space left");
  });

  it("says why a project was not created, and stays", async () => {
    const { router } = open("/acme", { projects: [], refuse: "The plan allows one project." });
    fireEvent.click(await screen.findByRole("button", { name: /sample project/i }));
    expect(await screen.findByText("The project was not created")).toBeInTheDocument();
    expect(router.state.location.href).toBe("/acme");
  });

  it("offers a new project to everyone but a viewer", async () => {
    open("/acme", { role: "viewer" });
    await needsYou();
    expect(screen.queryByTestId("new-project-btn")).toBeNull();
    cleanup();
    open("/acme");
    expect(await screen.findByTestId("new-project-btn")).toBeInTheDocument();
  });

  it("lists the projects changed last first, and the others on request", async () => {
    const many = Array.from({ length: 11 }, (_, i) =>
      project(`p${i}`, { modified_at: `2026-12-${10 + i}T10:00:00Z` }),
    );
    open("/acme", { projects: many });
    const cards = () => screen.getAllByTestId(/^project-card-/).map((c) => c.textContent);
    await waitFor(() => expect(cards()).toHaveLength(8));
    expect(cards()[0]).toBe("Project p10");
    fireEvent.click(screen.getByRole("button", { name: "Show 3 more" }));
    expect(cards()).toHaveLength(11);
  });

  it("shows how the languages of a project stand, each a link to its texts", async () => {
    open("/acme?project=p1", { may: ["view_content", "translate"] });
    const german = await screen.findByRole("link", { name: "German" });
    expect(href(german)).toBe("/acme/content?project=p1&locale=de");
    expect(href(screen.getByRole("link", { name: "3 fail a check" }))).toBe(
      "/acme/content?project=p1&locale=de&show=failing",
    );
    expect(screen.getByText(/^40 of 100 approved/)).toBeInTheDocument();
    expect(await screen.findByText("10 texts to draft")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Run now" })).toBeInTheDocument();
  });

  it("offers no run to a reader who may not translate", async () => {
    const { asked } = open("/acme?project=p1");
    await screen.findByText("10 texts to draft");
    await waitFor(() => expect(asked.some((a) => a.endsWith("/permissions"))).toBe(true));
    expect(screen.queryByRole("button", { name: "Run now" })).toBeNull();
  });
});

describe("work that stands still", () => {
  const credits = [
    paused("needs_credits"),
    paused("needs_credits", { project: { id: "p2", name: "Shop" } }),
  ];

  it("is one row for the owner, who can buy credits", async () => {
    open("/acme", { role: "owner", stopped: credits });
    expect(await screen.findByText("AI drafting is paused")).toBeInTheDocument();
    expect(screen.getByText("No AI credits left · Travel, Shop")).toBeInTheDocument();
    expect(href(screen.getByRole("link", { name: "Buy credits" }))).toBe("/acme/settings/billing");
    // It stands beside the count, and never in it.
    expect(await screen.findByText("Review 19")).toBeInTheDocument();
    expect(within(await needsYou()).getByText("19")).toBeInTheDocument();
  });

  it("is not shown to somebody who cannot act on it", async () => {
    const { asked } = open("/acme", { stopped: [...credits, paused("needs_person")] });
    await screen.findByText("Review 19");
    await waitFor(() => expect(asked.some((a) => a.includes("/drafting"))).toBe(true));
    expect(screen.queryByText(/paused|could not draft/)).toBeNull();
  });

  it("names the documents AI could not draft, and tries again", async () => {
    const documents = [{ name: "guides/refunds.md", locale: "de" }];
    const { asked } = open("/acme", {
      stopped: [paused("needs_person", { documents, may_try_again: true })],
    });
    expect(await screen.findByText("AI could not draft some documents")).toBeInTheDocument();
    expect(href(screen.getByRole("link", { name: /refunds\.md/ }))).toBe(
      "/acme/p/p1/s/main/at/guides/refunds.md?edition=de",
    );
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(asked.filter((a) => a.startsWith("POST /p1/convergence/"))).toHaveLength(1),
    );
    await waitFor(() =>
      expect(asked.filter((a) => a.startsWith("GET /drafting")).length).toBeGreaterThan(1),
    );
  });
});
