// @vitest-environment jsdom
//
// The list of documents in a router and over a server of its own: what it asks
// for, what its address says, and where each part of a row leads.
import { afterEach, describe, expect, it } from "vite-plus/test";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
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
  WorkspaceProvider,
  type DocumentsPage,
  type DocumentsRequest,
  type PermissionName,
  type Workspace,
} from "@neokapi/ui";
import { projectSearch } from "../project-scope";
import { byProject } from "./choose-project";
import { documentsSearch } from "./documents-address";
import { DocumentsRoute } from "./documents";
import { DocumentsOfProjects } from "./documents-projects";

const coll = (id: string, name: string, over: object = {}) => ({
  id,
  name,
  kind: "uploaded",
  is_default: false,
  item_count: 1,
  editable: true,
  ...over,
});
const project = {
  id: "p1",
  name: "Travel",
  default_source_language: "en",
  target_languages: ["nb", "de"],
  editable: true,
  collections: [
    coll("c0", "Default", { is_default: true }),
    coll("c1", "Emails"),
    coll("c2", "App", { kind: "connected", editable: false }),
  ],
};
const page: DocumentsPage = {
  documents: [
    {
      name: "content/emails/welcome.html",
      collection_id: "c1",
      texts: 20,
      words: 200,
      languages: {
        nb: { untranslated: 0, waiting: 3, rejected: 0 },
        de: { untranslated: 20, waiting: 0, rejected: 0 },
      },
    },
    { name: "content/app/search.json", collection_id: "c2", texts: 4, words: 9 },
  ],
  total: 2,
  base: "content/",
  languages: [
    { locale: "nb", waiting: 3 },
    { locale: "de", waiting: 0 },
  ],
  columns: ["nb", "de"],
};
const counts = { all: 24, untranslated: 0, waiting: 3, rejected: 0, failing: 0 };

afterEach(cleanup);

function open(
  address: string,
  {
    may = ["view_content"],
    projects = [project, { ...project, id: "p2", name: "Shop" }],
    refuse,
    languages = project.target_languages,
  }: { may?: PermissionName[]; projects?: object[]; refuse?: string; languages?: string[] } = {},
) {
  const urls: string[] = [];
  const asked: DocumentsRequest[] = [];
  const sent: { method: string; to: string }[] = [];
  const api = new RestApiAdapter("", null, async (url, init) => {
    urls.push(decodeURIComponent(url));
    if (url.endsWith("/documents/read")) {
      const request = JSON.parse(String(init?.body)) as DocumentsRequest;
      asked.push(request);
      return Response.json(request.locale ? { ...page, counts } : page);
    }
    if (url.endsWith("/permissions")) return Response.json({ permissions: may, languages: [] });
    if (url.includes("?view=summary"))
      return Response.json({ ...project, target_languages: languages });
    if (url.endsWith("/projects")) return Response.json(projects);
    if (init?.method && init.method !== "GET") {
      sent.push({ method: init.method, to: url });
      if (refuse) return Response.json({ error: refuse }, { status: 409 });
      return Response.json({ ...project, skipped: [{ name: "a.bin", reason: "unknown format" }] });
    }
    return Response.json([]);
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme", name: "Acme" } }),
    component: Outlet,
  });
  const content = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/content",
    validateSearch: (s: Record<string, unknown>) => ({
      ...projectSearch(s),
      ...documentsSearch(s),
    }),
    component: byProject(DocumentsRoute as never, DocumentsOfProjects as never),
  });
  const document = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/p/$projectId/s/$stream/at/$",
    component: () => <h1>The document</h1>,
  });
  const router = createRouter({
    routeTree: root.addChildren([content, document]),
    history: createMemoryHistory({ initialEntries: ["/", address], initialIndex: 1 }),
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
  const at = () => router.state.location;
  return { asked, urls, sent, router, at };
}

const link = (name: string | RegExp) => screen.findByRole("link", { name });
const href = async (name: string | RegExp) => (await link(name)).getAttribute("href");
const opener = () => screen.findByTitle("content/emails/welcome.html");
const LIST = "/acme/content?project=p1";

describe("the list of documents", () => {
  it("says why the files a project was created with did not arrive", async () => {
    const { router } = open("/");
    await act(() =>
      router.navigate({
        to: "/$workspace/content",
        params: { workspace: "acme" },
        search: { project: "p1" },
        state: { upload: { failed: "No space left." } },
      }),
    );
    expect(await screen.findByTestId("action-error-alert")).toHaveTextContent("No space left.");
  });

  it("leads from a document to its page, in a language and at what waits there", async () => {
    const { asked, router, at } = open(LIST);
    expect(await opener()).toHaveAttribute(
      "href",
      "/acme/p/p1/s/main/at/content/emails/welcome.html",
    );
    expect(await href(/^welcome\.html in Norwegian/)).toBe(
      "/acme/p/p1/s/main/at/content/emails/welcome.html?edition=nb",
    );
    const waits = await link(/^3 blocks of welcome\.html waiting for approval in Norwegian/);
    expect(waits).toHaveAttribute(
      "href",
      "/acme/p/p1/s/main/at/content/emails/welcome.html?edition=nb&show=waiting",
    );
    expect(asked).toEqual([{ limit: 50, offset: 0 }]);
    await userEvent.click(waits);
    expect(await screen.findByText("The document")).toBeInTheDocument();
    act(() => router.history.back());
    await waitFor(() => expect(at().href).toBe(LIST));
  });

  it("reads what its address names", async () => {
    const { asked } = open(`${LIST}&collection=&locale=de&show=waiting`);
    await opener();
    expect(asked).toEqual([
      { collection: "", locale: "de", standing: "waiting", limit: 50, offset: 0 },
    ]);
  });

  it("leaves out a language the project does not have, and what was asked of it", async () => {
    const { asked } = open(`${LIST}&locale=fi&show=waiting`);
    await opener();
    expect(asked).toEqual([{ limit: 50, offset: 0 }]);
  });

  it("is in the only language of a project from the start", async () => {
    const { asked, at } = open(LIST, { languages: ["nb"] });
    expect(await opener()).toHaveAttribute(
      "href",
      "/acme/p/p1/s/main/at/content/emails/welcome.html?edition=nb",
    );
    expect(asked).toEqual([{ locale: "nb", limit: 50, offset: 0 }]);
    expect(at().href).toBe(LIST);
    await userEvent.click(await screen.findByRole("button", { name: /^Waiting for approval ?3$/ }));
    await waitFor(() => expect(at().href).toBe(`${LIST}&locale=nb&show=waiting`));
  });

  it("keeps its filters in the address, and the words looked for out of every one", async () => {
    const { asked, urls, at, router } = open(LIST);
    await userEvent.click(await screen.findByRole("combobox", { name: "Language" }));
    await userEvent.click(screen.getByRole("option", { name: /Norwegian/ }));
    await userEvent.click(await screen.findByRole("button", { name: /^Waiting for approval ?3$/ }));
    const narrowed = `${LIST}&locale=nb&show=waiting`;
    await waitFor(() => expect(at().href).toBe(narrowed));

    await userEvent.type(
      screen.getByRole("searchbox", { name: "Find a document" }),
      "merger{Enter}",
    );
    await waitFor(() =>
      expect(asked[asked.length - 1]).toEqual({
        text: "merger",
        locale: "nb",
        standing: "waiting",
        limit: 50,
        offset: 0,
      }),
    );
    expect(at().href).toBe(narrowed);
    expect(at().state.find).toBe("merger");
    for (const url of urls) expect(url).not.toContain("merger");
    // A filter is no step of its own on the way back.
    act(() => router.history.back());
    await waitFor(() => expect(at().href).toBe("/"));
  });

  it("offers a reader who may not manage files no way to change what is there", async () => {
    open(LIST);
    await userEvent.click(
      await screen.findByRole("button", { name: "Actions for content/emails/welcome.html" }),
    );
    expect(screen.getAllByRole("menuitem").map((i) => i.textContent)).toEqual(["Preview"]);
    expect(screen.queryByRole("button", { name: "Upload" })).toBeNull();
  });

  describe("for a member who manages files", () => {
    const may: PermissionName[] = ["view_content", "manage_files"];
    const upload = async () => {
      await screen.findByRole("button", { name: "Upload" });
      fireEvent.change(document.querySelector("[data-slot='upload-files']")!, {
        target: { files: [new File(["x"], "a.bin")] },
      });
    };

    it("adds a file to the picked collection, and says which one was not read", async () => {
      const { sent } = open(`${LIST}&collection=c1`, { may });
      await upload();
      expect(await screen.findByText("1 file was not added")).toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("a.bin: unknown format");
      expect(sent).toEqual([
        { method: "POST", to: expect.stringMatching(/\/p1\/collections\/main\/c1\/items$/) },
      ]);
    });

    it("says why the server refused one", async () => {
      open(LIST, { may, refuse: "the project is full" });
      await upload();
      expect(await screen.findByText("the project is full")).toBeInTheDocument();
    });

    it("adds none to a connected collection, and removes none of its documents", async () => {
      open(`${LIST}&collection=c2`, { may });
      const actions = await screen.findByRole("button", {
        name: "Actions for content/app/search.json",
      });
      await userEvent.click(actions);
      expect(screen.getAllByRole("menuitem").map((i) => i.textContent)).toEqual(["Preview"]);
      expect(screen.queryByRole("button", { name: "Upload" })).toBeNull();
    });

    it("removes a document once that is confirmed", async () => {
      const { sent } = open(LIST, { may });
      const act = async () => {
        await userEvent.click(
          await screen.findByRole("button", { name: "Actions for content/emails/welcome.html" }),
        );
        await userEvent.click(screen.getByRole("menuitem", { name: "Remove" }));
        await screen.findByText("Remove welcome.html?");
      };
      await act();
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(sent).toEqual([]);
      await act();
      await userEvent.click(screen.getByRole("button", { name: "Remove" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      expect(sent[0].method).toBe("DELETE");
      expect(decodeURIComponent(sent[0].to)).toContain("content/emails/welcome.html");
    });
  });
});

describe("the list while every project is picked", () => {
  it("lists the projects, each opening its documents with the filters kept", async () => {
    open("/acme/content?locale=nb&collection=c1");
    expect(await href("Travel")).toBe("/acme/content?locale=nb&project=p1");
    expect(await href("Shop")).toBe("/acme/content?locale=nb&project=p2");
  });

  it("opens the only project there is", async () => {
    const { at } = open("/acme/content", { projects: [project] });
    await opener();
    expect(at().href).toBe(LIST);
  });
});
