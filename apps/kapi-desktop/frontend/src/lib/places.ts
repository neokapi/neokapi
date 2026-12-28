// The places of Kapi Desktop: Home, Review, Content, Context and Settings, the
// same names in the same order as the Bowrain web app. Every page belongs to
// one place, and this is the one list of them: the rail, the tabs under the
// top bar, the pages and the analytics read it.
//
// A page is addressed as "<place>:<page>", with a detail after it where the
// page takes one: "review:suggestions:<row>", "content:document:<path>". A
// place alone ("content") opens its first page. The row of tabs at the top of
// the window says which project a page is about: one project, or "All
// projects", where Home covers all of them and Settings holds the app's own.
// "all:" in front of an address picks "All projects" on the way:
// "all:settings:credentials".
//
// An address lives as long as the window. The session keeps the open projects
// and never a page, so an address can change without anything to migrate.
//
// The labels are functions because t() looks a label up when it is called: a
// constant would keep the language the module was loaded in.

import { t } from "@neokapi/i18n-react/runtime";

export type Place = "home" | "review" | "content" | "context" | "settings";

/** The places in the order of the rail. Settings sits apart, at its foot. */
export const PLACES: readonly Place[] = ["home", "review", "content", "context", "settings"];

/** What a tab says of itself, as far as it decides which pages it has. */
export interface TabFacts {
  /** The saved recipe declares a target language. */
  languages: boolean;
  /**
   * The workspace holds the project and no folder on this machine carries it,
   * so a page that reads files has nothing to read.
   */
  contextOnly: boolean;
}

interface PageSpec {
  /** The tab's name. A page without one is reached from another page. */
  label?: () => string;
  /** The page whose tab is marked while this one is open. */
  under?: string;
  /** The page reads the project's files. */
  needsFiles?: boolean;
  /** The page is about translations. */
  needsLanguages?: boolean;
  /** The command that does the page's work in a terminal. */
  command?: string;
}

const PROJECT_PAGES: Record<Place, Record<string, PageSpec>> = {
  home: {
    overview: { label: () => t("Overview"), needsFiles: true },
    activity: { under: "overview", command: "kapi context log" },
    setup: { under: "overview", needsFiles: true },
  },
  // One list, which an address can narrow to a kind.
  review: {
    all: { label: () => t("Review") },
    suggestions: { under: "all" },
    source: { under: "all", needsFiles: true },
    translations: { under: "all", needsFiles: true, needsLanguages: true },
  },
  content: {
    documents: { label: () => t("Documents"), needsFiles: true },
    languages: { label: () => t("Languages"), needsFiles: true },
    checks: { label: () => t("Checks"), needsFiles: true },
    document: { under: "documents", needsFiles: true },
    run: { needsFiles: true },
  },
  context: {
    explore: { label: () => t("Explore"), command: "kapi context <path>" },
    atlas: { under: "explore", command: "kapi context atlas" },
    terms: { label: () => t("Terms") },
    rules: { label: () => t("Rules"), command: "kapi rules list", needsFiles: true },
    voice: { label: () => t("Voice"), command: "kapi voice show", needsFiles: true },
    memory: { label: () => t("Content memory"), needsLanguages: true },
  },
  settings: {
    general: { label: () => t("General"), needsFiles: true },
    files: { label: () => t("Files"), needsFiles: true },
    assistants: { label: () => t("Assistants"), command: "kapi connect" },
    reads: { under: "assistants", command: "kapi connect", needsFiles: true },
    flows: { label: () => t("Flows"), needsFiles: true },
    sharing: { label: () => t("Sharing"), command: "kapi context sync" },
  },
};

/** The pages with "All projects" picked. The other places are about one project. */
const ALL_PAGES: Partial<Record<Place, Record<string, PageSpec>>> = {
  home: {
    overview: { label: () => t("Overview") },
    activity: { under: "overview", command: "kapi context log" },
  },
  settings: {
    general: { label: () => t("General") },
    credentials: { label: () => t("AI Models") },
    plugins: { label: () => t("Plugins") },
    formats: { label: () => t("Formats") },
    locales: { label: () => t("Languages") },
  },
};

/** The name of a place, on the rail and wherever a page names one. */
export function placeLabel(place: Place): string {
  switch (place) {
    case "home":
      return t("Home");
    case "review":
      return t("Review");
    case "content":
      return t("Content");
    case "context":
      return t("Context");
    case "settings":
      return t("Settings");
  }
}

/** An address taken apart. */
export interface Address {
  place: Place;
  /** The page, or undefined when the address names the place alone. */
  page?: string;
  /** What the page opens on: a row, a file, a session. */
  detail?: string;
}

/** Take an address apart. One that names no place is Home. */
export function addressOf(view: string): Address {
  const [place, page, ...rest] = view.split(":");
  if (!(PLACES as readonly string[]).includes(place)) return { place: "home" };
  return {
    place: place as Place,
    ...(page ? { page } : {}),
    ...(rest.length > 0 ? { detail: rest.join(":") } : {}),
  };
}

const ALL = "all:";

/** Whether an address picks "All projects", and the address without that. */
export function scopeOf(view: string): { all: boolean; view: string } {
  return view.startsWith(ALL) ? { all: true, view: view.slice(ALL.length) } : { all: false, view };
}

/** The place needs a project: "All projects" has no page of its own there. */
export function needsProject(place: Place): boolean {
  return !ALL_PAGES[place];
}

export interface PlaceTab {
  id: string;
  label: string;
}

function has(spec: PageSpec, facts: TabFacts): boolean {
  if (facts.contextOnly) return !spec.needsFiles;
  return !spec.needsLanguages || facts.languages;
}

/** The tabs of a place, for the project a tab holds or for all of them (null). */
export function placeTabs(place: Place, facts: TabFacts | null): PlaceTab[] {
  const pages = facts ? PROJECT_PAGES[place] : (ALL_PAGES[place] ?? {});
  return Object.entries(pages)
    .filter(([, spec]) => spec.label && (!facts || has(spec, facts)))
    .map(([id, spec]) => ({ id, label: spec.label!() }));
}

/**
 * The page an address opens. A place alone, or a page this tab does not have,
 * opens the place's first page: the first tab, or, where no page is a tab, the
 * first page there is. Undefined when the place has none here.
 */
export function pageOf({ place, page }: Address, facts: TabFacts | null): string | undefined {
  const pages = facts ? PROJECT_PAGES[place] : (ALL_PAGES[place] ?? {});
  const spec = page ? pages[page] : undefined;
  if (spec && (!facts || has(spec, facts))) return page;
  return (
    placeTabs(place, facts)[0]?.id ??
    Object.keys(pages).find((id) => !facts || has(pages[id], facts))
  );
}

/** The tab marked while a page is open, or undefined when none is. */
export function markedTab(place: Place, page: string, all: boolean): string | undefined {
  const spec = (all ? ALL_PAGES : PROJECT_PAGES)[place]?.[page];
  return spec?.under ?? (spec?.label ? page : undefined);
}

/** The command that does a page's work in a terminal, when there is one. */
export function pageCommand(
  place: Place,
  page: string,
  facts: TabFacts | null,
): string | undefined {
  // Without the files Explore shows the atlas.
  if (facts?.contextOnly && page === "explore") return PROJECT_PAGES.context.atlas.command;
  return (facts ? PROJECT_PAGES : ALL_PAGES)[place]?.[page]?.command;
}

/**
 * The route a page view is counted under.
 *
 * A page that only moved keeps the route it had, so its count goes on. A page
 * that is new, or that takes over from two old ones, gets a name of its own:
 * reusing an old name there would compare two different things.
 */
export function analyticsRoute(place: Place, page: string | undefined, all: boolean): string {
  if (all) {
    if (place === "home") return page === "activity" ? "history" : "home";
    return place === "settings" ? "app-settings" : `all/${place}`;
  }
  const route = PROJECT_ROUTES[`${place}:${page}`];
  return `projects/${route ?? (page ? `${place}-${page}` : place)}`;
}

/**
 * Every route that a page view can have, sorted. host/telemetry/routes.json has
 * the same list, and the backend counts a page with another route as "other".
 */
export function analyticsRoutes(): string[] {
  const routes = new Set<string>();
  for (const place of PLACES) {
    for (const page of Object.keys(PROJECT_PAGES[place])) {
      routes.add(analyticsRoute(place, page, false));
    }
    routes.add(analyticsRoute(place, undefined, true));
    for (const page of Object.keys(ALL_PAGES[place] ?? {})) {
      routes.add(analyticsRoute(place, page, true));
    }
  }
  return [...routes].sort();
}

/** The pages that were there before the places, by the route they had. */
const PROJECT_ROUTES: Readonly<Record<string, string>> = {
  "home:overview": "map",
  "home:activity": "project-settings",
  "home:setup": "setup",
  "review:all": "review-queue",
  "review:suggestions": "review-queue",
  "review:source": "review-queue",
  "review:translations": "review-queue",
  "content:checks": "checks",
  "content:run": "runner",
  "context:explore": "context",
  "context:atlas": "context",
  "context:terms": "context",
  "context:voice": "context",
  "context:memory": "context",
  "settings:general": "project-settings",
  "settings:files": "project-settings",
  "settings:assistants": "project-settings",
  "settings:reads": "project-settings",
  "settings:flows": "project-settings",
  "settings:sharing": "project-settings",
};
