import { describe, it, expect, vi } from "vite-plus/test";
import { QueryClient } from "@tanstack/react-query";
import type { ApiAdapter } from "@neokapi/ui";
import {
  documentsQueryOptions,
  invalidateProjectQueries,
  projectQueryOptions,
  projectsQueryOptions,
  translationDashboardQueryOptions,
} from "./queries";

/**
 * The workspace home cards and the Files stat read each project's item and
 * word counts from the projects list, not from the project's own entry. A
 * mutation that refreshed only the project left the cards on the previous
 * counts until the list's stale time ran out (#746).
 */
describe("invalidateProjectQueries", () => {
  const seeded = async () => {
    const api = {
      getProject: vi.fn().mockResolvedValue({ id: "p1", name: "Proj", item_count: 0 }),
      listProjects: vi.fn().mockResolvedValue([{ id: "p1", name: "Proj", item_count: 0 }]),
      readDocuments: vi.fn().mockResolvedValue({ documents: [], total: 0 }),
    } as unknown as ApiAdapter;
    const client = new QueryClient();
    await client.fetchQuery(projectQueryOptions(api, "acme", "p1", "main"));
    await client.fetchInfiniteQuery(documentsQueryOptions(api, "acme", "p1", "main", {}));
    await client.fetchQuery(projectsQueryOptions(api, "acme"));
    await client.fetchQuery(projectsQueryOptions(api, "other"));
    return client;
  };

  it("marks the project's entries and the workspace's project list stale", async () => {
    const client = await seeded();

    invalidateProjectQueries(client, "acme", "p1");

    expect(client.getQueryState(["project", "acme", "p1", "main"])?.isInvalidated).toBe(true);
    expect(client.getQueryState(["documents", "acme", "p1", "main", {}])?.isInvalidated).toBe(true);
    expect(client.getQueryState(["projects", "acme"])?.isInvalidated).toBe(true);
  });

  it("leaves another workspace's project list alone", async () => {
    const client = await seeded();

    invalidateProjectQueries(client, "acme", "p1");

    expect(client.getQueryState(["projects", "other"])?.isInvalidated).toBe(false);
  });
});

/** The documents of a project are read a page at a time, and never with the project. */
describe("project queries", () => {
  it("reads a project without its documents, on main where no stream is named", async () => {
    const getProject = vi.fn().mockResolvedValue({ id: "p1", name: "Proj" });
    const api = { getProject } as unknown as ApiAdapter;
    await projectQueryOptions(api, "acme", "p1", "main").queryFn!({} as never);

    expect(getProject).toHaveBeenCalledWith("acme", "p1", "main", { view: "summary" });
    expect(projectQueryOptions(api, "acme", "p1").queryKey).toEqual([
      "project",
      "acme",
      "p1",
      "main",
    ]);
  });

  it("reads the documents page by page until it has them all", async () => {
    const documents = (n: number) => Array.from({ length: n }, (_, i) => ({ name: `${i}` }));
    const readDocuments = vi
      .fn()
      .mockResolvedValueOnce({ documents: documents(50), total: 70 })
      .mockResolvedValueOnce({ documents: documents(20), total: 70 });
    const api = { readDocuments } as unknown as ApiAdapter;
    const client = new QueryClient();
    const options = documentsQueryOptions(api, "acme", "p1", "main", { locale: "nb" });
    const { pages } = await client.fetchInfiniteQuery({ ...options, pages: 5 });

    expect(pages).toHaveLength(2);
    expect(readDocuments.mock.calls).toEqual([
      ["acme", "p1", { locale: "nb", limit: 50, offset: 0 }, "main"],
      ["acme", "p1", { locale: "nb", limit: 50, offset: 50 }, "main"],
    ]);
  });
});

/**
 * The server checks translations after it answers, so a dashboard read that
 * lands before the checks are done holds counts that change without an event.
 */
describe("translationDashboardQueryOptions", () => {
  const intervalFor = (pending: number | undefined) => {
    const options = translationDashboardQueryOptions({} as ApiAdapter, "acme", "p1");
    const interval = options.refetchInterval as (query: unknown) => number | false;
    return interval({
      state: { data: { locale_stats: [{ locale: "fr" }, { check_pending_blocks: pending }] } },
    });
  };

  it("reads the counts again soon while translations wait to be checked", () => {
    expect(intervalFor(12)).toBe(10_000);
  });

  it("goes back to the long interval when none waits", () => {
    expect(intervalFor(undefined)).toBe(300_000);
  });
});
