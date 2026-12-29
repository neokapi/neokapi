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
import { ReadOnlyWorkspace } from "../read-only";
import { byProject } from "./choose-project";
import { feedSearch } from "./feed-address";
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
    older = { count: 0 },
    stream = { state: "behind", work: {} },
    estimate = {},
    purchasable = true,
    connectors = [],
    firstImport = { files: 512, files_to_read: 0 },
    readOnly,
  }: {
    role?: string;
    may?: PermissionName[];
    projects?: object[];
    stopped?: StoppedDrafting[];
    refuse?: string;
    counts?: QueueCounts;
    older?: object;
    stream?: object;
    /** A list has one for each request, and the last one for the requests after that. */
    estimate?: object | object[];
    purchasable?: boolean;
    connectors?: object[];
    firstImport?: object;
    readOnly?: object;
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
    if (path.endsWith("/permissions")) {
      return Response.json({ permissions: may, languages: [], read_only: readOnly });
    }
    if (path.includes("/dashboard/")) return Response.json(stats);
    if (path.endsWith("/convergence/older-prompt")) return Response.json(older);
    if (path.endsWith("/convergence/estimate")) {
      if (!Array.isArray(estimate)) return Response.json(estimate);
      return Response.json(estimate.length > 1 ? estimate.shift() : estimate[0]);
    }
    if (path.endsWith("/convergence/first-import")) return Response.json(firstImport);
    if (path.endsWith("/billing/plans")) {
      return Response.json({ plans: [], credit_pack: { credits: 1, purchasable } });
    }
    if (path.endsWith("/connectors")) return Response.json(connectors);
    if (path.endsWith("/connectors/status")) {
      const status = { last_sync: "2026-12-28T10:00:00Z", errors: [], files_not_read: 512 };
      return Response.json({
        statuses: Object.fromEntries(connectors.map((c) => [(c as { id: string }).id, status])),
        unknown: [],
      });
    }
    if (path.includes("/convergence/streams/")) {
      return Response.json({ project_id: "p1", stream: "main", ...stream });
    }
    const one = projects.find((p) => path === `/${(p as { id: string }).id}`);
    return Response.json(one ?? []);
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme", name: "Acme", role } }),
    component: () => (
      <ReadOnlyWorkspace slug="acme">
        <Menu />
        <Outlet />
      </ReadOnlyWorkspace>
    ),
  });
  const home = createRoute({
    getParentRoute: () => root,
    path: "/$workspace",
    validateSearch: (search) => ({ ...projectSearch(search), ...feedSearch(search) }),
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

  it("narrows what changed to the period and the place of the address, with a way out", async () => {
    const { asked, router } = open(
      "/acme?since=2026-12-01T00%3A00%3A00Z&until=2026-12-08T00%3A00%3A00Z&at=brand%3Anorthsea",
    );
    await waitFor(() => expect(asked.some((a) => a.startsWith("GET /feed"))).toBe(true));
    const read = new URLSearchParams(asked.find((a) => a.startsWith("GET /feed"))!.split("?")[1]);
    expect(read.get("since")).toBe("2026-12-01T00:00:00Z");
    expect(read.get("until")).toBe("2026-12-08T00:00:00Z");
    expect(read.getAll("coordinate")).toEqual(["brand:northsea"]);
    fireEvent.click(await screen.findByRole("button", { name: "Show everything" }));
    await waitFor(() => expect(router.state.location.href).toBe("/acme"));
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
    expect(await screen.findByText("10 blocks to draft")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Run now" })).toBeInTheDocument();
  });

  it("offers no run to a reader who may not translate", async () => {
    const { asked } = open("/acme?project=p1");
    await screen.findByText("10 blocks to draft");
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
    expect(href(await screen.findByRole("link", { name: "Buy credits" }))).toBe(
      "/acme/settings/billing",
    );
    // It stands beside the count, and never in it.
    expect(await screen.findByText("Review 19")).toBeInTheDocument();
    expect(within(await needsYou()).getByText("19")).toBeInTheDocument();
  });

  it("leads the owner to the AI settings while the server sells no credits", async () => {
    open("/acme", { role: "owner", stopped: credits, purchasable: false });
    expect(href(await screen.findByRole("link", { name: "AI settings" }))).toBe(
      "/acme/settings/connections",
    );
    expect(screen.queryByRole("link", { name: "Buy credits" })).toBeNull();
  });

  it("sells no credits to a read-only workspace, which has to subscribe first", async () => {
    const readOnly = { reason: "trial_ended", message: "" };
    const { asked } = open("/acme", { role: "owner", stopped: credits, readOnly });
    await screen.findByText("Review 19");
    await waitFor(() => expect(asked.some((a) => a.includes("/drafting"))).toBe(true));
    await waitFor(() => expect(asked).toContain("GET /permissions"));
    expect(screen.queryByRole("link", { name: /Buy credits|AI settings/ })).toBeNull();
  });

  it("is not shown to somebody who cannot act on it", async () => {
    const { asked } = open("/acme", { stopped: [...credits, paused("needs_person")] });
    await screen.findByText("Review 19");
    await waitFor(() => expect(asked.some((a) => a.includes("/drafting"))).toBe(true));
    expect(screen.queryByText(/paused|could not draft/)).toBeNull();
  });

  it("counts the files that wait for credits before they are read", async () => {
    const unread = [
      paused("reading_needs_credits", { files: 1 }),
      paused("reading_needs_credits", { files: 8, project: { id: "p2", name: "Shop" } }),
    ];
    open("/acme", { role: "owner", stopped: unread });
    const title = await screen.findByText("9 files wait for AI credits");
    expect(title.closest("li")).toHaveTextContent("To be read for names and terms · Travel, Shop");
    expect(href(screen.getByRole("link", { name: "Buy credits" }))).toBe("/acme/settings/billing");
    expect(screen.queryByText("AI drafting is paused")).toBeNull();
    cleanup();

    // Somebody who can do nothing about it reads it in the project.
    open("/acme?project=p1", { stopped: unread.slice(0, 1) });
    expect(await screen.findByText("1 file waits for AI credits")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Buy credits|AI settings/ })).toBeNull();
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

  it("names a document whose source text waits, once, to somebody who may approve it", async () => {
    const waits = paused("source_not_ready", {
      stream: "spring",
      documents: [{ name: "guides/refunds.md" }],
      more_documents: 4,
    });
    open("/acme", { stopped: [{ ...waits, may_approve: true }] });
    expect(await screen.findByText("Drafting waits for the source text")).toBeInTheDocument();
    const document = screen.getByRole("link", { name: "refunds.md" });
    expect(href(document)).toBe("/acme/p/p1/s/spring/at/guides/refunds.md");
    expect(document.parentElement).toHaveTextContent(
      "Travel · refunds.md +4 · Correct or approve it in kapi, then push.",
    );
    cleanup();
    const { asked } = open("/acme", { stopped: [waits] });
    await waitFor(() => expect(asked.some((a) => a.includes("/drafting"))).toBe(true));
    await screen.findByText("Review 19");
    expect(screen.queryByText("Drafting waits for the source text")).toBeNull();
  });

  const waiting = paused("first_import", { files: 512, languages: 3, may_translate: true });

  it("asks about a first import, and starts its translation once", async () => {
    const { asked } = open("/acme", {
      stopped: [waiting],
      estimate: {
        locales: [{ locale: "de" }, { locale: "nb" }],
        source: { total: 30, ready: 30, held: 0 },
        totals: { pending: 60, via_memory: 0, via_ai: 60, token_estimate: 5000 },
        counted_at: "2026-12-28T10:00:00Z",
      },
    });
    const title = await screen.findByText("First import not translated");
    expect(title.closest("li")).toHaveTextContent("Travel · 512 files · 3 languages");
    expect(asked.some((a) => a.includes("/convergence/"))).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Translate now" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Blocks to translate");
    expect([...dialog.querySelectorAll("dl > div")].map((line) => line.textContent)).toEqual([
      "Files512",
      "Blocks to translateIn 2 languages60",
    ]);
    fireEvent.click(within(dialog).getByRole("button", { name: "Later" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(asked.some((a) => a.startsWith("POST"))).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Translate now" }));
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", { name: "Translate now" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(asked.filter((a) => a.startsWith("POST"))).toEqual([
      "POST /p1/convergence/first-import",
    ]);
    await waitFor(() =>
      expect(asked.filter((a) => a.startsWith("GET /drafting")).length).toBeGreaterThan(1),
    );
  });

  it("asks about a first import with numbers that include it", async () => {
    const numbers = (pending: number) => ({
      locales: [{ locale: "de" }],
      source: { total: pending, ready: pending, held: 0 },
      totals: { pending, via_memory: 0, via_ai: pending, token_estimate: 5000 },
      counted_at: "2026-12-28T10:00:00Z",
    });
    open("/acme", {
      stopped: [waiting],
      estimate: [
        { ...numbers(4), stale: true },
        { ...numbers(4), stale: true, counting: true },
        numbers(60),
      ],
    });
    fireEvent.click(await screen.findByRole("button", { name: "Translate now" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Being calculated")).toBeInTheDocument();
    const start = within(dialog).getByRole("button", { name: "Translate now" });
    expect(start).toBeDisabled();
    await within(dialog).findByText("60", {}, { timeout: 4_000 });
    expect(start).toBeEnabled();
  });

  it("asks once in the picked project, where the answer starts the reading too", async () => {
    const connectors = [
      { id: "c1", connector_type: "forge", name: "acme/site", config: { project_id: "p1" } },
    ];
    const may: PermissionName[] = ["view_content", "translate", "manage_project"];
    open("/acme?project=p1", { may, connectors, stopped: [waiting] });
    const title = await screen.findByText("First import not translated");
    expect(title.closest("li")).toHaveTextContent(/^First import not translated512 files · 3/);
    expect(await screen.findByText("10 blocks to draft")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Run now" })).toBeNull();
    expect(screen.queryByTestId("files-not-read")).toBeNull();
    cleanup();
    open("/acme?project=p1", { may, connectors });
    expect(await screen.findByTestId("files-not-read")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Run now" })).toBeInTheDocument();
  });

  it("shows no first import to somebody who may not translate", async () => {
    const { asked } = open("/acme", { stopped: [{ ...waiting, may_translate: false }] });
    await waitFor(() => expect(asked.some((a) => a.includes("/drafting"))).toBe(true));
    await screen.findByText("Review 19");
    expect(screen.queryByText("First import not translated")).toBeNull();
  });

  const older = { count: 420, credits: 9000, policy: "ask", retranslating: false };

  it("asks who manages the project about the AI translations of an older prompt", async () => {
    const { asked } = open("/acme?project=p1", { may: ["view_content", "manage_project"], older });
    expect(
      await screen.findByText("420 AI translations made with an older prompt"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Translating them again costs about 9,000 credits"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Keep" }));
    await waitFor(() => expect(asked).toContain("POST /p1/convergence/older-prompt/keep"));
    fireEvent.click(await screen.findByRole("button", { name: "Translate again" }));
    await waitFor(() =>
      expect(asked).toContain("POST /p1/convergence/streams/main/older-prompt/retranslate"),
    );
  });

  it("does not count them for anybody else, nor over all projects", async () => {
    for (const [address, may] of [
      ["/acme?project=p1", ["view_content", "translate"]],
      ["/acme", ["view_content", "manage_project"]],
    ] as [string, PermissionName[]][]) {
      const { asked } = open(address, { may, older });
      await screen.findByText("Needs you");
      if (address.includes("?")) {
        await waitFor(() => expect(asked.some((a) => a.endsWith("/permissions"))).toBe(true));
      }
      expect(asked.filter((a) => a.includes("older-prompt"))).toEqual([]);
      cleanup();
    }
  });
});

describe("a read-only workspace", () => {
  const readOnly = { reason: "trial_ended" };
  const REASON = "The trial of this workspace has ended";
  const off = async (name: string) => {
    const button = await screen.findByRole("button", { name });
    await waitFor(() => expect(button).toBeDisabled());
    expect(button).toHaveAttribute("title", REASON);
  };

  it("starts no project", async () => {
    open("/acme", { readOnly });
    await off("New project");
  });

  it("starts none on its first page either, and takes no file there", async () => {
    open("/acme", { readOnly, projects: [] });
    await off("Create project");
    await off("Invite members");
    await off("Or try a sample project to explore Bowrain");
    fireEvent.drop(screen.getByTestId("onboarding-dropzone"), {
      dataTransfer: { files: [new File(["{}"], "app.json")] },
    });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByText(/ready to import/)).toBeNull();
  });

  it("starts no run and takes no documents", async () => {
    open("/acme?project=p1", { readOnly, may: ["view_content", "translate"] });
    await off("Run now");
    cleanup();
    open("/acme?project=p1", { readOnly, projects: [project("p1", { item_count: 0 })] });
    await off("Add documents");
  });
});

describe("the drafting of a project", () => {
  it("opens the run that drafts now", async () => {
    open("/acme?project=p1", {
      stream: { state: "working", work: {}, runs: [{ id: "r1", state: "running" }] },
    });
    expect(href(await screen.findByRole("link", { name: "Drafting now" }))).toBe(
      "/acme/runs/r1?project=p1",
    );
  });

  it.each([
    ["source_not_ready", "The source text is not ready yet"],
    ["read_only", "The workspace is read-only. Drafting continues when the owner subscribes."],
  ])("offers no run while everything waits: %s", async (hold_reason, text) => {
    const may = ["view_content", "translate"] as PermissionName[];
    const held = (hold_reason: string) => ({ state: "held", hold_reason, work: {}, runs: [] });
    open("/acme?project=p1", { may, stream: held("needs_credits") });
    expect(await screen.findByText("No AI credits left")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Run now" })).toBeInTheDocument();
    cleanup();
    const { asked } = open("/acme?project=p1", { may, stream: held(hold_reason) });
    expect(await screen.findByText(text)).toBeInTheDocument();
    await waitFor(() => expect(asked.some((a) => a.endsWith("/permissions"))).toBe(true));
    expect(screen.queryByRole("button", { name: "Run now" })).toBeNull();
  });

  const counted_at = new Date(Date.now() - 3 * 3_600_000).toISOString();
  const estimate = {
    counted_at,
    source: { total: 30, ready: 28, held: 2 },
    totals: { pending: 28, via_memory: 8, via_ai: 20, token_estimate: 5000 },
    credits: { estimated_credits: 5012, balance: 1200, covers_all_ai: false, covers_ai_units: 5 },
  };

  it("says what a run costs before somebody starts it", async () => {
    const { asked } = open("/acme?project=p1", {
      role: "owner",
      may: ["view_content", "translate"],
      estimate,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    expect(href(await within(dialog).findByRole("link", { name: "Buy credits" }))).toBe(
      "/acme/settings/billing?project=p1",
    );
    expect([...dialog.querySelectorAll("dl > div")].map((line) => line.textContent)).toEqual([
      "Blocks to draft28",
      "From content memory8",
      "With AIAbout 5,000 credits20",
      "Your creditsEnough for about 5 blocks Buy credits1,200",
      "Source blocks not ready yetCorrect or approve it in kapi, then push.2",
    ]);
    fireEvent.click(within(dialog).getByRole("button", { name: "Run now" }));
    await waitFor(() => expect(asked).toContain("POST /p1/convergence/runs"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it.each([
    [0, "owner", "None left, about 5,000 credits missing AI settings"],
    [-5000, "admin", "None left, about 10,000 credits missing AI settings"],
    [-5000, "member", "None left, about 10,000 credits missing "],
  ])(
    "shows how many credits are missing at a balance of %i to the %s",
    async (balance, role, text) => {
      const credits = { ...estimate.credits, balance, covers_ai_units: 0 };
      open("/acme?project=p1", {
        role,
        may: ["view_content", "translate"],
        estimate: { ...estimate, credits },
        purchasable: false,
      });
      fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
      const line = (await screen.findByText("Your credits")).closest("div");
      await waitFor(() => expect(line?.textContent).toBe(`Your credits${text}0`));
    },
  );

  const nothingCounted = {
    source: { total: 0, ready: 0, held: 0 },
    totals: { pending: 0, via_memory: 0, via_ai: 0, token_estimate: 0 },
  };
  const estimates = (asked: string[]) => asked.filter((a) => a.includes("/convergence/estimate"));
  const read = "GET /p1/convergence/estimate?wait=false&stream=main";
  const count = "POST /p1/convergence/estimate?stream=main";

  it("waits for the numbers while the server counts the texts for the first time", async () => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: [nothingCounted, { ...nothingCounted, counting: true }, estimate],
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Being counted")).toBeInTheDocument();
    expect(within(dialog).queryByText("Blocks to draft")).toBeNull();
    expect(within(dialog).getByRole("button", { name: "Run now" })).toBeDisabled();
    await within(dialog).findByText("Blocks to draft", {}, { timeout: 4_000 });
    expect(within(dialog).queryByRole("status")).toBeNull();
    expect(within(dialog).getByRole("button", { name: "Run now" })).toBeEnabled();
    expect(estimates(asked)).toEqual([read, count, read]);
  });

  it("shows the older numbers while the server counts again", async () => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: [
        { ...estimate, stale: true },
        { ...estimate, stale: true, counting: true },
        { ...estimate, totals: { ...estimate.totals, pending: 31 } },
      ],
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      await within(dialog).findByText("Counted 3 hours ago, being counted again"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("28")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Run now" })).toBeEnabled();
    await within(dialog).findByText("31", {}, { timeout: 4_000 });
    expect(within(dialog).queryByRole("status")).toBeNull();
    expect(estimates(asked)).toEqual([read, count, read]);
  });

  it("starts one count, and shows the numbers that changed during it", async () => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: [
        { ...estimate, stale: true },
        { ...estimate, stale: true, counting: true },
        { ...estimate, totals: { ...estimate.totals, pending: 31 }, stale: true },
      ],
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    expect(
      await screen.findByText("Counted 3 hours ago, changed since", {}, { timeout: 4_000 }),
    ).toBeInTheDocument();
    expect(screen.getByText("31")).toBeInTheDocument();
    expect(estimates(asked)).toEqual([read, count, read]);
  });

  it("starts a count each time somebody asks", async () => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: { ...estimate, stale: true, counted_at },
    });
    for (const times of [1, 2]) {
      fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
      await waitFor(() => expect(asked.filter((request) => request === count)).toHaveLength(times));
      expect(await screen.findByText("Counted 3 hours ago, changed since")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    }
  });

  it("shows the older numbers and the reason where the server starts no count", async () => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: { ...estimate, stale: true },
      refuse: "The workspace is read-only.",
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(/The workspace is read-only/)).toBeInTheDocument();
    expect([...dialog.querySelectorAll("dl > div")][0]).toHaveTextContent(
      "Blocks to draftCounted 3 hours ago, changed since28",
    );
    expect(estimates(asked)).toEqual([read, count]);
  });

  it.each([
    ["without numbers", nothingCounted, 0],
    ["with older numbers", { ...estimate, stale: true }, 1],
  ])("shows an error when a count fails %s, and counts again on request", async (_, old, lines) => {
    const { asked } = open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: [old, { ...old, counting: true }, old, { ...old, counting: true }, estimate],
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("The blocks could not be counted", {}, { timeout: 4_000 });
    expect(within(dialog).queryByText(/eing counted/)).toBeNull();
    expect(within(dialog).queryAllByText("Counted 3 hours ago, changed since")).toHaveLength(lines);
    expect(estimates(asked)).toEqual([read, count, read]);

    fireEvent.click(within(dialog).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(within(dialog).queryByRole("alert")).toBeNull());
    await waitFor(() => expect(within(dialog).queryByRole("status")).toBeNull(), {
      timeout: 4_000,
    });
    expect(within(dialog).getByText("28")).toBeInTheDocument();
    expect(estimates(asked)).toEqual([read, count, read, count, read]);
  });

  it.each([
    [0, 0, false],
    [0, 8, true],
    [1200, 0, true],
  ])(
    "starts a run only if it drafts something: %i credits, %i texts from content memory",
    async (balance, via_memory, starts) => {
      open("/acme?project=p1", {
        may: ["view_content", "translate"],
        estimate: {
          ...estimate,
          totals: { ...estimate.totals, pending: 20 + via_memory, via_memory },
          credits: { ...estimate.credits, balance },
        },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("Your credits");
      const button = within(dialog).getByRole("button", { name: "Run now" });
      if (starts) expect(button).toBeEnabled();
      else expect(button).toBeDisabled();
    },
  );

  it("says that a run on the workspace's own AI uses no credits", async () => {
    open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: { ...estimate, credits: undefined, own_ai: true },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const line = (await screen.findByText("With AI")).closest("div");
    expect(line?.textContent).toBe("With AIRuns on your workspace's own AI, no credits used20");
    expect(screen.queryByText("Your credits")).toBeNull();
  });

  it("shows the texts that a run leaves to a person", async () => {
    open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: {
        counted_at,
        source: { total: 30, ready: 30, held: 0 },
        totals: { pending: 0, via_memory: 0, via_ai: 0, token_estimate: 0, needs_person: 3 },
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const line = (await screen.findByText("Left for a person")).closest("div");
    expect(line?.textContent).toBe(
      "Left for a personAI could not draft these. Translate them yourself, or change the original.3",
    );
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("button", { name: "Run now" })).toBeDisabled();
  });

  it("offers an AI key where the server sells no credits", async () => {
    open("/acme?project=p1", {
      role: "owner",
      may: ["view_content", "translate"],
      estimate,
      purchasable: false,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    expect(href(await screen.findByRole("link", { name: "AI settings" }))).toBe(
      "/acme/settings/connections",
    );
    expect(screen.queryByRole("link", { name: "Buy credits" })).toBeNull();
  });

  it("shows no balance for a workspace without a credit limit", async () => {
    const credits = {
      estimated_credits: 5000,
      balance: 2 ** 62,
      unlimited: true,
      covers_all_ai: true,
      covers_ai_units: 0,
    };
    open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: { ...estimate, credits },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("About 5,000 credits")).toBeInTheDocument();
    expect(within(dialog).queryByText("Your credits")).toBeNull();
  });

  it("starts no run with nothing to draft", async () => {
    open("/acme?project=p1", {
      may: ["view_content", "translate"],
      estimate: {
        counted_at,
        source: { total: 2, ready: 0, held: 2 },
        totals: { pending: 0, via_memory: 0, via_ai: 0, token_estimate: 0 },
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Source blocks not ready yet");
    expect(within(dialog).getByRole("button", { name: "Run now" })).toBeDisabled();
  });
});
