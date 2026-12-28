// Moving between the tabs, over the app's own routes: each tab opens on its
// first screen, a link lands in the tab that holds what it names, and a
// workspace may carry the name of a tab.
import { ApiError } from "@neokapi/bowrain-client";
import { fireEvent, waitFor, within } from "@testing-library/react-native";
import { router, Stack } from "expo-router";
import {
  act,
  renderRouter,
  screen as rendered,
  type RenderRouterResult,
} from "expo-router/testing-library";
import type { ReactNode } from "react";
import { Text } from "react-native";

import TabsLayout from "../app/(tabs)/_layout";
import * as contextLayout from "../app/(tabs)/(context)/_layout";
import Context from "../app/(tabs)/(context)/context";
import * as homeLayout from "../app/(tabs)/(home)/_layout";
import Projects from "../app/(tabs)/(home)/[ws]/index";
import ProjectHome from "../app/(tabs)/(home)/[ws]/[project]/index";
import Home from "../app/(tabs)/(home)/workspaces";
import * as contentLayout from "../app/(tabs)/content/_layout";
import Content from "../app/(tabs)/content/index";
import ContentDocument from "../app/(tabs)/content/[ws]/[project]/document";
import ContextNode from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import * as reviewLayout from "../app/(tabs)/review/_layout";
import ReviewInbox from "../app/(tabs)/review/index";
import * as settingsLayout from "../app/(tabs)/settings/_layout";
import { ProjectPicker } from "../components/ProjectPicker";
import { badgeOf } from "../lib/home";
import { openNode } from "../lib/explore";
import { appPathForLink } from "../lib/exploreLink";
import { forgetOpened, loadLastOpened, rememberOpened } from "../lib/lastOpened";
import { getRecentProject, setRecentProject } from "../lib/recentProject";
import { withTestProviders } from "./testProviders";
import { IPAD, IPAD_HALF, IPAD_TURNED, PHONE, resizeTo } from "./window";

/** Every call to a client method, and the answers the test gives. */
const mockCalls: string[] = [];
const mockAnswers: Record<string, unknown> = {};
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) =>
        method === "with"
          ? () => receiver
          : method === "follow"
            ? () => () => undefined
            : () => {
                mockCalls.push(method);
                if (!(method in mockAnswers)) return new Promise(() => undefined);
                const answer = mockAnswers[method];
                return Promise.resolve(typeof answer === "function" ? answer() : answer);
              },
    },
  );
  return {
    useAuth: () => ({ client, session: { serverUrl: "https://h" } }),
    useSignedInUserId: () => "u1",
  };
});

const page = (name: string) => () => <Text>{`the ${name} page`}</Text>;
const routes = {
  "(tabs)/_layout": TabsLayout,
  "(tabs)/(home)/_layout": homeLayout,
  "(tabs)/(home)/workspaces": Home,
  "(tabs)/(home)/[ws]/index": Projects,
  "(tabs)/(home)/[ws]/[project]/index": ProjectHome,
  "(tabs)/(home)/[ws]/[project]/activity": page("activity"),
  "(tabs)/(home)/activity/[ws]/[project]/[entry]": page("entry"),
  "(tabs)/(home)/activity/[ws]/[project]/touched": page("touched"),
  "(tabs)/review/_layout": reviewLayout,
  "(tabs)/review/index": ReviewInbox,
  "(tabs)/review/[ws]/[project]/[locale]": page("collections"),
  "(tabs)/content/_layout": contentLayout,
  "(tabs)/content/index": Content,
  "(tabs)/content/[ws]/[project]/document": page("document"),
  "(tabs)/(context)/_layout": contextLayout,
  "(tabs)/(context)/context": Context,
  "(tabs)/(context)/explore/[ws]/[project]/node": page("node"),
  "(tabs)/(context)/explore/[ws]/[project]/similar": page("similar"),
  "(tabs)/(context)/explore/[ws]/[project]/period": page("period"),
  "(tabs)/(context)/explore/[ws]/[project]/document": page("document in Context"),
  "(tabs)/(context)/pinned/[ws]/[project]/[cid]": page("collection"),
  "(tabs)/(context)/pinned/[ws]/[project]/preview": page("preview"),
  "(tabs)/settings/_layout": settingsLayout,
  "(tabs)/settings/index": page("settings"),
  "(tabs)/settings/name": page("name"),
  "[ws]/[project]/[locale]": page("deck"),
};

/** What is rendered, with the router's own reads beside it. */
const screen = new Proxy({} as RenderRouterResult, {
  get: (_target, key) => rendered[key as keyof typeof rendered],
});

/** The routes with the pages a link opens, in place of their stand-ins. */
const linked = {
  ...routes,
  "(tabs)/content/[ws]/[project]/document": ContentDocument,
  "(tabs)/(context)/explore/[ws]/[project]/node": ContextNode,
};

/** The same with the sheet that picks a project over them. */
const withSheet = {
  ...linked,
  _layout: () => <Stack screenOptions={{ headerShown: false }} />,
  pick: ProjectPicker,
};

const start = (initialUrl: string, pages: typeof routes = routes) =>
  renderRouter(pages, {
    initialUrl,
    wrapper: ({ children }: { children: ReactNode }) => withTestProviders(children),
  });
const go = (move: () => void) => act(async () => move());

/** The route on view, and the part of the tab it names. */
const here = () => ({ path: screen.getPathname(), part: screen.getSearchParams().part });

const project = {
  id: "p1",
  name: "Website",
  target_languages: ["nb"],
  default_source_language: "en",
};
const language = {
  workspace: "content",
  workspace_name: "Content team",
  project: "p1",
  project_name: "Website",
  stream: "main",
  locale: "nb",
  waiting: 120,
  fast: 120,
  closer: 0,
  desk: 0,
  unclassified: 0,
};

beforeEach(() => {
  mockCalls.length = 0;
  for (const k of Object.keys(mockAnswers)) delete mockAnswers[k];
  Object.assign(mockAnswers, {
    workspaces: [{ id: "w1", name: "Content team", slug: "content" }],
    projects: [project],
    permissions: { permissions: ["view", "review"], languages: [] },
    reviewHome: { context: [], languages: [language], sources: [], projects: [] },
    reviewPlan: { next: null, steps: [], waiting: [] },
    feed: { entries: [] },
    documents: { documents: [], total: 0, base: "", collections: [] },
  });
  setRecentProject(null);
  forgetOpened();
});

describe("a workspace named after a tab", () => {
  it.each(["review", "content"])("opens from Home when it is called %s", async (slug) => {
    mockAnswers.workspaces = [{ id: "w1", name: "A team", slug }];
    await start("/workspaces");
    await fireEvent.press(await screen.findByTestId(`workspace-${slug}`));
    // The tab's first screen has this address too; the one on view is Home's.
    expect(here().path).toBe(`/${slug}`);
    expect(screen.getSegments()).toEqual(["(tabs)", "(home)", "[ws]"]);
    expect(await screen.findByTestId("project-p1")).toBeTruthy();
  });

  it("opens the languages of its project in Content", async () => {
    await start("/workspaces");
    await fireEvent.press(await screen.findByTestId("workspace-content"));
    await fireEvent.press(await screen.findByTestId("project-p1"));
    await fireEvent.press(await screen.findByTestId("project-languages"));
    expect(here()).toEqual({ path: "/content", part: "languages" });
    expect(screen.getSegments()).toEqual(["(tabs)", "content"]);
    expect(await screen.findByTestId("language-nb")).toBeTruthy();
  });
});

describe("the Content tab", () => {
  it("asks for the documents when it is first on view, not when the app starts", async () => {
    setRecentProject({ ws: "content", project: "p1", name: "Website" });
    await start("/workspaces");
    await screen.findByTestId("workspace-content");
    expect(mockCalls).not.toContain("documents");
    await go(() => router.navigate("/content"));
    expect(mockCalls).toContain("documents");
  });

  it("goes back to its first screen when a project's languages are opened over a document", async () => {
    setRecentProject({ ws: "content", project: "p1", name: "Website" });
    await start("/content/acme/p-1/document?item=a.md");
    expect(await screen.findByText("the document page")).toBeTruthy();
    await go(() => router.navigate("/content/p1"));
    await fireEvent.press(await screen.findByTestId("project-languages"));
    expect(here()).toEqual({ path: "/content", part: "languages" });
    expect(router.canDismiss()).toBe(false);
  });

  it("asks for a project before one is open, and shows the one chosen", async () => {
    await start("/content");
    // Content and Context both ask, and one choice answers for both.
    expect(await screen.findAllByText("Open a project first")).toHaveLength(2);
    await fireEvent.press((await screen.findAllByTestId("pick-p1"))[0]);
    expect(screen.queryByText("Open a project first")).toBeNull();
    expect(await screen.findByTestId("document-list")).toBeTruthy();
    expect(screen.getAllByLabelText("Project: Website")).toHaveLength(2);
  });
});

describe("a link from the web", () => {
  it("opens a document in Content, with the tab's first screen under it", async () => {
    const link = "https://app.bowrain.cloud/acme/p/p-1/s/main/at/docs/a.md?block=u-1";
    await start(appPathForLink(link)!);
    expect(here().path).toBe("/content/acme/p-1/document");
    expect(screen.getSearchParams()).toEqual({
      ws: "acme",
      project: "p-1",
      item: "docs/a.md",
      unit: "u-1",
    });
    await go(() => router.back());
    expect(here().path).toBe("/content");
  });

  it("opens a page of the explorer in Context, with the map under it", async () => {
    const link =
      "https://app.bowrain.cloud/acme/context/explorer?project=p&view=focus&node=term:c1";
    await start(appPathForLink(link)!);
    expect(here().path).toBe("/explore/acme/p/node");
    await go(() => router.back());
    expect(here().path).toBe("/context");
  });
});

describe("a link from the web with no project open", () => {
  const first = "Open a project first";
  const pages = [
    { tab: "content", path: "/content/content/p1/document?item=docs/a.md", list: "document-list" },
    { tab: "context", path: "/explore/content/p1/node?ref=concept:c1", list: "explore-scroll" },
  ];
  afterEach(() => resizeTo(PHONE));

  it.each(pages)("opens the project of the link in $tab", async ({ tab, path, list }) => {
    await start(path, linked);
    await waitFor(() =>
      expect(getRecentProject()).toEqual({ ws: "content", project: "p1", name: "Website" }),
    );
    await go(() => router.back());
    expect(here().path).toBe(`/${tab}`);
    expect(await screen.findByTestId(list)).toBeTruthy();
    expect(screen.queryByText(first)).toBeNull();
  });

  it.each(pages)(
    "never asks for a project beside the page in $tab",
    async ({ tab, path, list }) => {
      await resizeTo(IPAD);
      let answer: (projects: unknown) => void = () => undefined;
      mockAnswers.projects = () => new Promise((resolve) => (answer = resolve));
      await start(path, linked);
      const beside = () => within(screen.getByTestId(`list-${tab}`));
      expect(beside().getByTestId("loading-rows")).toBeTruthy();
      expect(beside().queryByText(first)).toBeNull();
      await go(() => answer([project]));
      expect(await beside().findByTestId(list)).toBeTruthy();
      expect(beside().getByLabelText("Project: Website")).toBeTruthy();
    },
  );

  it("lists the projects when the person has no access to the one of the link", async () => {
    await start("/content/content/p9/document?item=docs/a.md", linked);
    await waitFor(() => expect(mockCalls).toContain("projects"));
    await act(async () => undefined);
    await go(() => router.back());
    expect((await screen.findAllByText(first)).length).toBeGreaterThan(0);
    expect(getRecentProject()).toBeNull();
  });

  it("leaves the project that is open", async () => {
    const open = { ws: "content", project: "p2", name: "Docs" };
    setRecentProject(open);
    await start(pages[0].path, linked);
    expect(getRecentProject()).toEqual(open);
  });

  it("does not open the project again after signing out", async () => {
    await start(pages[0].path, linked);
    await waitFor(() => expect(getRecentProject()).not.toBeNull());
    await act(async () => setRecentProject(null));
    expect(getRecentProject()).toBeNull();
  });
});

describe("the parts of a tab", () => {
  it("are in the route, so each can be opened by name", async () => {
    setRecentProject({ ws: "content", project: "p1", name: "Website" });
    await start("/workspaces?part=activity");
    expect(await screen.findByTestId("home-part-activity")).toHaveProp("accessibilityState", {
      selected: true,
    });
    await fireEvent.press(screen.getByTestId("home-part-overview"));
    expect(here()).toEqual({ path: "/workspaces", part: "overview" });
    expect(await screen.findByTestId("workspace-content")).toBeTruthy();
  });
});

describe("a tab in a wide window", () => {
  const list = (tab: string) => within(screen.getByTestId(`list-${tab}`));
  beforeEach(() => resizeTo(IPAD));
  afterEach(() => resizeTo(PHONE));

  it("has the workspaces beside what is opened from them, and Back in the detail", async () => {
    mockAnswers.workspaces = [
      { id: "w1", name: "Content team", slug: "content" },
      { id: "w2", name: "Shop team", slug: "shop" },
    ];
    await start("/workspaces");
    await fireEvent.press(await list("home").findByTestId("workspace-content"));
    expect(here().path).toBe("/content");
    expect(await screen.findByTestId("project-p1")).toBeTruthy();
    // A second one takes the place of the first, so Back leaves the detail empty.
    await fireEvent.press(list("home").getByTestId("workspace-shop"));
    expect(here().path).toBe("/shop");
    await fireEvent.press(screen.getByTestId("detail-back"));
    expect(here().path).toBe("/workspaces");
    expect(screen.queryByTestId("detail-back")).toBeNull();
  });

  it("marks the row that is open beside the list", async () => {
    mockAnswers.workspaces = [
      { id: "w1", name: "Content team", slug: "content" },
      { id: "w2", name: "Shop team", slug: "shop" },
    ];
    mockAnswers.documents = {
      documents: ["docs/a.md", "docs/b & c.md"].map((item) => ({
        id: item,
        item,
        path: item,
        locales: ["nb"],
      })),
      base: "docs/",
      total: 2,
      collections: [],
    };
    mockAnswers.pinnedCollections = [
      { id: "c1", name: "Launch", items: [] },
      { id: "c2", name: "Legal", items: [] },
    ];
    setRecentProject({ ws: "content", project: "p1", name: "Website" });
    const marked = (tab: string, ids: string[]) =>
      ids.filter((id) => list(tab).getByTestId(id).props.accessibilityState?.selected);

    const workspaces = ["workspace-content", "workspace-shop"];
    await start("/workspaces");
    await list("home").findByTestId("workspace-shop");
    expect(marked("home", workspaces)).toEqual([]);
    for (const id of workspaces) {
      await fireEvent.press(list("home").getByTestId(id));
      expect(marked("home", workspaces)).toEqual([id]);
    }
    // Deeper in the workspace its row is still the open one.
    await fireEvent.press(await screen.findByTestId("project-p1"));
    expect(marked("home", workspaces)).toEqual(["workspace-shop"]);

    const documents = ["document-docs/a.md", "document-docs/b & c.md"];
    await go(() => router.navigate("/content?part=documents"));
    await list("content").findByTestId(documents[1]);
    // The first document is beside the list before one is chosen.
    expect(marked("content", documents)).toEqual([documents[0]]);
    await fireEvent.press(list("content").getByTestId(documents[1]));
    expect(marked("content", documents)).toEqual([documents[1]]);
    await fireEvent.press(screen.getByTestId("detail-back"));
    expect(marked("content", documents)).toEqual([documents[0]]);

    const collections = ["pinned-collection-c1", "pinned-collection-c2"];
    await go(() => router.navigate("/context?part=pinned"));
    await list("context").findByTestId(collections[0]);
    await fireEvent.press(list("context").getByTestId(collections[0]));
    expect(marked("context", collections)).toEqual([collections[0]]);
  });

  describe("before something is opened from its list", () => {
    const website = { ws: "content", project: "p1", name: "Website" };
    const files = ["docs/a.md", "docs/b.md", "docs/c.md"];
    const shows = (item: string) =>
      waitFor(() => {
        const page = within(screen.getByTestId("explore-document-page"));
        expect(page.getByText(item)).toBeTruthy();
      });
    beforeEach(() => {
      setRecentProject(website);
      mockAnswers.documents = {
        documents: files.map((item) => ({ id: item, item, path: item, locales: ["nb"] })),
        base: "docs/",
        total: files.length,
        collections: [],
      };
    });

    it("has the first document of the list", async () => {
      await start("/content", linked);
      await shows("docs/a.md");
    });

    it("has the document opened the last time, and Back leads to it", async () => {
      rememberOpened("content", { ws: "content", project: "p1", item: files[1], locales: ["nb"] });
      loadLastOpened();
      await start("/content", linked);
      await shows("docs/b.md");
      await fireEvent.press(await list("content").findByTestId("document-docs/c.md"));
      expect(screen.getSearchParams().item).toBe("docs/c.md");
      await fireEvent.press(screen.getByTestId("detail-back"));
      await shows("docs/b.md");
    });

    it("has the first document when the last one is gone, or was in another project", async () => {
      const gone = { refusal: { code: "not_found", field: "doc", message: "gone" } };
      mockAnswers.readPassage = () => Promise.reject(new ApiError(404, "gone", gone));
      rememberOpened("content", { ws: "content", project: "p1", item: "docs/old.md", locales: [] });
      loadLastOpened();
      await start("/content", linked);
      await shows("docs/a.md");
      expect(screen.queryByText("docs/old.md")).toBeNull();
      await screen.unmount();

      rememberOpened("content", { ws: "shop", project: "p7", item: "docs/x.md", locales: [] });
      loadLastOpened();
      await start("/content", linked);
      await shows("docs/a.md");
    });

    it("has the page of Context opened the last time, or asks for one", async () => {
      const ask = "Choose something from the map to see it here";
      await start("/context", linked);
      expect(screen.getByText(ask)).toBeTruthy();
      // Back from the first page leads to where the person was.
      await go(() => openNode("content", "p1", { kind: "concept", id: "c1", label: "berth" }));
      expect(await screen.findByTestId("explore-node")).toBeTruthy();
      await fireEvent.press(screen.getByTestId("detail-back"));
      expect(screen.getByText(ask)).toBeTruthy();
      await screen.unmount();

      loadLastOpened();
      await start("/context", linked);
      expect(await screen.findByTestId("explore-node")).toBeTruthy();
      expect(here().path).toBe("/context");
      await screen.unmount();

      mockAnswers.contextNeighbours = () => Promise.reject(new ApiError(404, "gone", {}));
      loadLastOpened();
      await start("/context", linked);
      expect(await screen.findByText(ask)).toBeTruthy();
      expect(screen.queryByTestId("explore-node")).toBeNull();
    });

    it("stays as it is when its own row is pressed", async () => {
      await start("/content", linked);
      await shows("docs/a.md");
      await fireEvent.press(await list("content").findByTestId("document-docs/a.md"));
      expect(here().path).toBe("/content");
      expect(screen.queryByTestId("detail-back")).toBeNull();
    });

    it("has no document to choose where the project has none", async () => {
      mockAnswers.documents = { documents: [], total: 0, base: "", collections: [] };
      await start("/content", linked);
      expect(await list("content").findByText("No documents yet")).toBeTruthy();
      expect(await screen.findByTestId("no-document")).toBeTruthy();
      expect(screen.queryByText("Choose a document to read it here")).toBeNull();
    });

    it("changes with the project, in Content and in Context", async () => {
      mockAnswers.projects = [project, { ...project, id: "p2", name: "Handbook" }];
      await start("/context", withSheet);
      await go(() => openNode("content", "p1", { kind: "concept", id: "c1", label: "berth" }));
      expect(await screen.findByTestId("explore-node")).toBeTruthy();
      await go(() => router.push("/content/content/p1/document?item=docs/c.md"));
      expect(await screen.findByText("docs/c.md")).toBeTruthy();

      await fireEvent.press(list("content").getByTestId("project-button"));
      await fireEvent.press(await screen.findByTestId("pick-p2"));
      expect(getRecentProject()?.project).toBe("p2");
      expect(here().path).toBe("/content");
      await shows("docs/a.md");
      expect(screen.queryByText("docs/c.md")).toBeNull();
      expect(screen.queryByTestId("explore-node")).toBeNull();
      const row = list("content").getByTestId("document-docs/a.md");
      expect(row.props.accessibilityState?.selected).toBe(true);
    });

    it("keeps the page of Context when the same thing is chosen again", async () => {
      const berth = { id: "c1", domain: "", terms: [{ text: "berth", locale: "en" }] };
      mockAnswers.searchConcepts = [berth];
      rememberOpened("context", {
        ws: "content",
        project: "p1",
        ref: "concept:c1",
        label: "berth",
      });
      loadLastOpened();
      await start("/context", linked);
      expect(await screen.findByTestId("explore-node")).toBeTruthy();
      await fireEvent.changeText(list("context").getByTestId("explore-search"), "berth");
      const row = await list("context").findByTestId("explore-term-c1");
      expect(row.props.accessibilityState?.selected).toBe(true);
      await fireEvent.press(row);
      expect(here().path).toBe("/context");
      expect(screen.queryByTestId("detail-back")).toBeNull();
    });

    it("is the list alone in a narrow window", async () => {
      await start("/content", linked);
      await shows("docs/a.md");
      await resizeTo(IPAD_HALF);
      expect(screen.queryByTestId("explore-document-page")).toBeNull();
      const rows = screen.getAllByTestId(/^document-docs/);
      expect(rows.filter((r) => r.props.accessibilityState?.selected)).toEqual([]);
    });
  });

  it("keeps what is open when the window gets narrow, and when it is wide again", async () => {
    await start("/workspaces");
    await fireEvent.press(await list("home").findByTestId("workspace-content"));
    await fireEvent.press(await screen.findByTestId("project-p1"));
    expect(here().path).toBe("/content/p1");
    await resizeTo(IPAD_HALF);
    expect(here().path).toBe("/content/p1");
    expect(screen.queryByTestId("list-home")).toBeNull();
    expect(screen.queryByTestId("detail-back")).toBeNull();
    await resizeTo(IPAD_TURNED);
    expect(here().path).toBe("/content/p1");
    expect(list("home").getByTestId("workspace-content")).toBeTruthy();
  });

  it("shows the part a link opens in the list, and keeps the one chosen there", async () => {
    setRecentProject({ ws: "content", project: "p1", name: "Website" });
    await start("/content/p1");
    await fireEvent.press(await screen.findByTestId("project-languages"));
    expect(here()).toEqual({ path: "/content", part: "languages" });
    expect(await list("content").findByTestId("language-nb")).toBeTruthy();
    await fireEvent.press(list("content").getByTestId("content-part-documents"));
    expect(await list("content").findByTestId("document-list")).toBeTruthy();
    expect(screen.getByTestId("no-document")).toBeTruthy();
    await resizeTo(PHONE);
    expect(here()).toEqual({ path: "/content", part: "documents" });
    expect(await screen.findByTestId("document-list")).toBeTruthy();
  });
});

describe("the number on Review", () => {
  it("is none when nothing waits, and 99+ past 99", () => {
    expect([0, 1, 99, 100, 4027].map(badgeOf)).toEqual([undefined, "1", "99", "99+", "99+"]);
  });
});
