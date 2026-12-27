// Moving between the tabs, over the app's own routes: each tab opens on its
// first screen, a link lands in the tab that holds what it names, and a
// workspace may carry the name of a tab.
import { fireEvent, within } from "@testing-library/react-native";
import { router } from "expo-router";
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
import * as reviewLayout from "../app/(tabs)/review/_layout";
import ReviewInbox from "../app/(tabs)/review/index";
import * as settingsLayout from "../app/(tabs)/settings/_layout";
import { badgeOf } from "../lib/home";
import { appPathForLink } from "../lib/exploreLink";
import { setRecentProject } from "../lib/recentProject";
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
                return method in mockAnswers
                  ? Promise.resolve(mockAnswers[method])
                  : new Promise(() => undefined);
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

const start = (initialUrl: string) =>
  renderRouter(routes, {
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
    await fireEvent.press(list("content").getByTestId(documents[1]));
    expect(marked("content", documents)).toEqual([documents[1]]);
    await fireEvent.press(screen.getByTestId("detail-back"));
    expect(marked("content", documents)).toEqual([]);

    const collections = ["pinned-collection-c1", "pinned-collection-c2"];
    await go(() => router.navigate("/context?part=pinned"));
    await list("context").findByTestId(collections[0]);
    await fireEvent.press(list("context").getByTestId(collections[0]));
    expect(marked("context", collections)).toEqual([collections[0]]);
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
    expect(screen.getByText("Choose a document to read it here")).toBeTruthy();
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
