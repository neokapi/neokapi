import { describe, expect, it } from "vite-plus/test";
import knownRoutes from "../../../../../host/telemetry/routes.json";
import { desktopView, documentOf, documentView } from "../lib/screenTargets";
import {
  addressOf,
  analyticsRoute,
  analyticsRoutes,
  markedTab,
  needsProject,
  pageCommand,
  pageOf,
  PLACES,
  placeLabel,
  placeTabs,
  scopeOf,
  type Place,
  type TabFacts,
} from "../lib/places";

const LANGUAGES: TabFacts = { languages: true, contextOnly: false };
const SOURCE_ONLY: TabFacts = { languages: false, contextOnly: false };
const NO_FOLDER: TabFacts = { languages: false, contextOnly: true };

const labels = (place: Place, facts: TabFacts | null) =>
  placeTabs(place, facts).map((tab) => tab.label);

describe("the places", () => {
  it("are the five every Bowrain and Kapi app has, in their order", () => {
    expect(PLACES.map(placeLabel)).toEqual(["Home", "Review", "Content", "Context", "Settings"]);
  });

  it("list a project's pages", () => {
    expect(labels("home", LANGUAGES)).toEqual(["Overview"]);
    // One list holds everything that waits.
    expect(labels("review", LANGUAGES)).toEqual(["Review"]);
    expect(labels("content", LANGUAGES)).toEqual(["Documents", "Languages", "Checks"]);
    expect(labels("context", LANGUAGES)).toEqual([
      "Explore",
      "Terms",
      "Rules",
      "Voice",
      "Content memory",
    ]);
    expect(labels("settings", LANGUAGES)).toEqual([
      "General",
      "Files",
      "Assistants",
      "Flows",
      "Sharing",
    ]);
  });

  it("keep the pages about translations for a project with target languages", () => {
    expect(labels("review", SOURCE_ONLY)).toEqual(["Review"]);
    expect(labels("context", SOURCE_ONLY)).toEqual(["Explore", "Terms", "Rules", "Voice"]);
    // Languages stays: it is where the first one is added.
    expect(labels("content", SOURCE_ONLY)).toEqual(["Documents", "Languages", "Checks"]);
  });

  it("leave out what reads files on a project with no folder here", () => {
    // Activity is no tab, and it is what Home opens there.
    expect(labels("home", NO_FOLDER)).toEqual([]);
    expect(labels("review", NO_FOLDER)).toEqual(["Review"]);
    expect(labels("content", NO_FOLDER)).toEqual([]);
    expect(labels("context", NO_FOLDER)).toEqual(["Explore", "Terms", "Content memory"]);
    expect(labels("settings", NO_FOLDER)).toEqual(["Assistants", "Sharing"]);
  });

  it("hold the app's own pages with All projects picked", () => {
    expect(labels("home", null)).toEqual(["Overview"]);
    expect(labels("settings", null)).toEqual([
      "General",
      "AI Models",
      "Plugins",
      "Formats",
      "Languages",
    ]);
    expect(PLACES.filter(needsProject)).toEqual(["review", "content", "context"]);
  });
});

describe("an address", () => {
  it("names a place, a page and a detail, which may hold a colon", () => {
    expect(addressOf("content")).toEqual({ place: "content" });
    expect(addressOf("review:suggestions:conflict:01J")).toEqual({
      place: "review",
      page: "suggestions",
      detail: "conflict:01J",
    });
    expect(addressOf("nowhere:checks")).toEqual({ place: "home" });
  });

  it("picks All projects when it starts with all:", () => {
    expect(scopeOf("all:settings:credentials")).toEqual({
      all: true,
      view: "settings:credentials",
    });
    expect(scopeOf("settings")).toEqual({ all: false, view: "settings" });
  });

  it("opens the first page the project has when it names none, or one it lacks", () => {
    expect(pageOf(addressOf("content"), LANGUAGES)).toBe("documents");
    expect(pageOf(addressOf("context:memory"), SOURCE_ONLY)).toBe("explore");
    expect(pageOf(addressOf("home:overview"), NO_FOLDER)).toBe("activity");
    expect(pageOf(addressOf("home"), NO_FOLDER)).toBe("activity");
    expect(pageOf(addressOf("home:activity"), LANGUAGES)).toBe("activity");
    expect(pageOf(addressOf("content"), NO_FOLDER)).toBeUndefined();
    expect(pageOf(addressOf("settings:credentials"), null)).toBe("credentials");
    expect(pageOf(addressOf("review"), null)).toBeUndefined();
    // An address of translations opens the whole list where there are none.
    expect(pageOf(addressOf("review:translations"), LANGUAGES)).toBe("translations");
    expect(pageOf(addressOf("review:translations"), SOURCE_ONLY)).toBe("all");
  });

  it("marks the tab a page was reached from", () => {
    expect(markedTab("content", "document", false)).toBe("documents");
    expect(markedTab("settings", "reads", false)).toBe("assistants");
    expect(markedTab("content", "checks", false)).toBe("checks");
    // A run is started from more than one page.
    expect(markedTab("content", "run", false)).toBeUndefined();
  });

  it("carries a document, a place in it and the way back, whatever is in their names", () => {
    const at = { doc: "docs/a:b (1).md", block: "u-1/2", edition: "nb;tone=formal" };
    const back = "review:suggestions:suggested:01J";
    expect(documentOf(documentView(at, back))).toEqual({ at, back });
    expect(documentOf(documentView({ doc: "docs/a.md" }))).toEqual({ at: { doc: "docs/a.md" } });
    expect(documentOf(documentView({ doc: "docs/a.md" }, "content:checks"))).toEqual({
      at: { doc: "docs/a.md" },
      back: "content:checks",
    });
    expect(documentOf("content:documents")).toBeNull();
    expect(documentOf("content:document")).toBeNull();
    expect(documentOf("content:document:%E0%A4%A")).toBeNull();
  });

  it("holds no words of a text", () => {
    const view = desktopView({
      kind: "reader",
      path: "docs/a.md",
      at: { doc: "docs/a.md", block: "p1", words: "our secret plan" },
    });
    expect(view).toBe("content:document:docs%2Fa.md:p1");
  });

  it("answers for every target a project screen names, with a page that exists", () => {
    const targets = [
      desktopView({ kind: "overview" }),
      desktopView({ kind: "reader", path: "docs/a.md" }),
      desktopView({ kind: "rules" }),
      desktopView({ kind: "rules", row: "suggested:01J" }),
      desktopView({ kind: "kept" }),
      desktopView({ kind: "checks" }),
      desktopView({ kind: "blocks" }),
      desktopView({ kind: "setup" }),
      desktopView({ kind: "connect-assistant" }),
      desktopView({ kind: "share" }),
    ];
    for (const view of targets) {
      const address = addressOf(view);
      expect(pageOf(address, LANGUAGES), view).toBe(address.page);
    }
  });
});

describe("the pages the backend names", () => {
  // runerror.go writes a page's address into the button of a failed run.
  const source = Object.values(
    import.meta.glob<string>("../../../backend/runerror.go", {
      query: "?raw",
      import: "default",
      eager: true,
    }),
  )[0];
  const named = [...source.matchAll(/^\t\w+Page = "([^"]+)"$/gm)].map((m) => m[1]);

  it("reads them", () => expect(named).toHaveLength(2));

  it.each(named)("%s is one", (view) => {
    const { all, view: within } = scopeOf(view);
    const address = addressOf(within);
    expect(pageOf(address, all ? null : LANGUAGES)).toBe(address.page);
  });
});

describe("a page's command", () => {
  it("is the one that does its work in a terminal", () => {
    expect(pageCommand("home", "activity", LANGUAGES)).toBe("kapi context log");
    expect(pageCommand("home", "activity", null)).toBe("kapi context log");
    expect(pageCommand("settings", "sharing", LANGUAGES)).toBe("kapi context sync");
    // Terms and content memory search and look up: no one command is the page.
    expect(pageCommand("context", "terms", LANGUAGES)).toBeUndefined();
  });

  it("follows what the page shows with no folder here", () => {
    expect(pageCommand("context", "explore", NO_FOLDER)).toBe("kapi context atlas");
  });
});

describe("the route a page view is counted under", () => {
  it.each([
    ["home", "overview", false, "projects/map"],
    ["context", "terms", false, "projects/context"],
    ["settings", "flows", false, "projects/project-settings"],
    ["home", "overview", true, "home"],
    ["home", "activity", true, "history"],
    ["settings", "credentials", true, "app-settings"],
  ] as const)("%s:%s keeps the name it had", (place, page, all, route) => {
    expect(analyticsRoute(place, page, all)).toBe(route);
  });

  it.each([
    ["content", "documents", false, "projects/content-documents"],
    ["content", "document", false, "projects/content-document"],
    ["content", "languages", false, "projects/content-languages"],
    ["context", "rules", false, "projects/context-rules"],
    ["review", "all", false, "projects/review-queue"],
    ["review", "suggestions", false, "projects/review-queue"],
    ["review", "source", false, "projects/review-queue"],
    ["review", "translations", false, "projects/review-queue"],
    ["review", undefined, true, "all/review"],
  ] as const)("%s:%s is new and gets its own", (place, page, all, route) => {
    expect(analyticsRoute(place, page, all)).toBe(route);
  });

  // The backend counts a page whose route is not in routes.json as "other", so
  // a new page needs its route there.
  it("is in the list of the backend", () => {
    expect(knownRoutes).toEqual(analyticsRoutes());
  });
});
