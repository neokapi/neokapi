// @vitest-environment jsdom
//
// The page of one run, in a router and over a server of its own.
import { afterEach, describe, expect, it } from "vite-plus/test";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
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
  WorkspaceProvider,
  type ConvergenceRun,
  type PermissionName,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { projectSearch } from "../project-scope";
import { RunRoute } from "./run";

afterEach(cleanup);

const RUN: ConvergenceRun = {
  id: "r1",
  project_id: "p1",
  trigger: "push",
  state: "parked",
  passes: 2,
  locales: [{ locale: "de", state: "parked", units: 12, produced: 12, via_memory: 8, via_ai: 4 }],
  created_at: "2026-12-20T10:00:00Z",
};

/** Opens the run on a host that reads its record, as the desktop app does. */
function open(
  over: Partial<ConvergenceRun>,
  {
    role = "member",
    may = [],
    status = 200,
    failing = 0,
    purchasable = true,
  }: {
    role?: string;
    may?: PermissionName[];
    status?: number;
    failing?: number;
    purchasable?: boolean;
  } = {},
) {
  const asked: string[] = [];
  const api = new RestApiAdapter("", null, async (url, init) => {
    const path = new URL(url, "http://host").pathname.replace("/api/v1/acme", "");
    asked.push(`${init?.method ?? "GET"} ${path}`);
    if (path.endsWith("/permissions")) return Response.json({ permissions: may, languages: [] });
    if (path.includes("/dashboard/")) {
      return Response.json({ locale_stats: [{ locale: "de", failing_checks: failing }] });
    }
    if (path.endsWith("/billing/plans")) {
      return Response.json({ plans: [], credit_pack: { credits: 1, purchasable } });
    }
    if (path.endsWith("/recheck")) return Response.json({ run_id: "r2" });
    if (path.includes("/convergence/runs/")) {
      return Response.json(status === 200 ? { ...RUN, ...over } : { error: "gone" }, { status });
    }
    return Response.json({});
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme", name: "Acme", role } }),
    component: Outlet,
  });
  const page = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/runs/$run",
    validateSearch: projectSearch,
    component: RunRoute,
  });
  const elsewhere = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/$place/$",
    component: () => <h1>Elsewhere</h1>,
  });
  const router = createRouter({
    routeTree: root.addChildren([page, elsewhere]),
    history: createMemoryHistory({ initialEntries: ["/acme/runs/r1?project=p1&stream=spring"] }),
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={{ ...webPlatform(), kind: "desktop" }}>
        <ApiProvider adapter={api}>
          <WorkspaceProvider initialWorkspace={{ slug: "acme" } as Workspace}>
            <RouterProvider router={router as never} />
          </WorkspaceProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  return { asked, router };
}

const href = (el: HTMLElement) => decodeURIComponent(el.getAttribute("href")!);

describe("a run of the drafting", () => {
  it("says what started it, how far each language is, and where its drafts wait", async () => {
    open({});
    expect(await screen.findByRole("heading", { name: "Drafting" })).toBeInTheDocument();
    expect(screen.getByText(/After a push/)).toBeInTheDocument();
    expect(screen.getByText("12 of 12 drafted")).toBeInTheDocument();
    expect(screen.getByText("4 with AI, 8 recycled")).toBeInTheDocument();
    expect(screen.getByText("Drafts wait for a person")).toBeInTheDocument();
    expect(href(screen.getByRole("link", { name: "Review" }))).toBe(
      "/acme/review?project=p1&stream=spring&kind=translation",
    );
  });

  const failed = { failing_checks: 2, locales: [{ ...RUN.locales![0], failing_checks: 2 }] };

  it("leads to the texts of a language that fail a check", async () => {
    open(failed, { failing: 2 });
    const link = await screen.findByRole("link", { name: "2 fail a check" });
    expect(href(link)).toBe("/acme/content?project=p1&stream=spring&locale=de&show=failing");
  });

  it("leads nowhere where no text of the language fails a check now", async () => {
    const { asked } = open(failed);
    expect(await screen.findByText("2 fail a check")).toBeInTheDocument();
    await waitFor(() => expect(asked).toContainEqual(expect.stringMatching(/dashboard/)));
    expect(screen.queryByRole("link", { name: "2 fail a check" })).not.toBeInTheDocument();
  });

  it.each([
    [
      "source_not_ready",
      "The source text is not ready yet",
      /Correct or approve it in kapi, then push\./,
    ],
    [
      "drive_panicked",
      "Drafting stopped because of an error in Bowrain",
      /What it drafted is saved/,
    ],
    ["no_target_locales", "The project has no languages to translate into", undefined],
    ["ai_unavailable", /The AI service is not available/, undefined],
    ["read_only", /The workspace is read-only/, undefined],
  ] as const)("says why it stopped: %s", async (stall_reason, title, detail) => {
    open({ stall_reason });
    expect(await screen.findByText(title)).toBeInTheDocument();
    if (detail) expect(screen.getByText(detail)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Review" })).toBeNull();
  });

  it("offers credits to the owner, who alone can buy them, and otherwise an AI key", async () => {
    open({ stall_reason: "needs_credits" }, { role: "owner" });
    expect(href(await screen.findByRole("link", { name: "Buy credits" }))).toBe(
      "/acme/settings/billing?project=p1&stream=spring",
    );
    for (const [role, purchasable] of [
      ["owner", false],
      ["admin", true],
    ] as const) {
      cleanup();
      open({ stall_reason: "needs_credits" }, { role, purchasable });
      expect(href(await screen.findByRole("link", { name: "AI settings" }))).toBe(
        "/acme/settings/connections",
      );
      expect(screen.queryByRole("link", { name: "Buy credits" })).toBeNull();
    }
    cleanup();
    open({ stall_reason: "needs_credits" }, { role: "member" });
    expect(await screen.findByText("No AI credits left")).toBeInTheDocument();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("shows an error of the drafting in the server's words", async () => {
    open({ state: "failed", error: "provider said no" });
    expect(await screen.findByText("Drafting failed")).toBeInTheDocument();
    expect(screen.getByText("provider said no")).toBeInTheDocument();
  });

  it("has nothing to add about a run that found nothing to do", async () => {
    open({ state: "converged", locales: [] });
    expect(await screen.findByText("Nothing was drafted.")).toBeInTheDocument();
    expect(document.querySelector('[data-slot="run-notice"]')).toBeNull();
  });

  it("can be stopped while it runs, by somebody who translates", async () => {
    const { asked } = open({ state: "running" }, { may: ["translate"] });
    fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(asked).toContain("POST /p1/convergence/runs/r1/cancel"));
    cleanup();
    const reader = open({ state: "running" });
    await screen.findByRole("heading", { name: "Drafting" });
    await waitFor(() => expect(reader.asked.some((a) => a.endsWith("/permissions"))).toBe(true));
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("offers no check of the translations while the source text is what holds them", async () => {
    const { asked } = open(
      { state: "parked", stall_reason: "source_not_ready" },
      { may: ["manage_project"] },
    );
    expect(await screen.findByText("The source text is not ready yet")).toBeInTheDocument();
    await waitFor(() => expect(asked.some((a) => a.endsWith("/permissions"))).toBe(true));
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("opens the run that a new check started", async () => {
    const { router } = open(
      { state: "parked", stall_reason: "checks_failing" },
      { may: ["manage_project"] },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Check translations again" }));
    await waitFor(() =>
      expect(router.state.location.href).toBe("/acme/runs/r2?project=p1&stream=spring"),
    );
  });

  it("says that a run could not be read", async () => {
    open({}, { status: 404 });
    expect(await screen.findByText("This run could not be read")).toBeInTheDocument();
  });
});
