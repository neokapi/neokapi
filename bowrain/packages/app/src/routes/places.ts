import type { Place } from "@neokapi/ui";

/**
 * Where each page of a place is, by the ids the shell draws (places in
 * @neokapi/ui). places.test.ts holds the two in step: a tab without an address
 * would be a dead click.
 */
export const pageTargets = {
  home: {
    overview: "/$workspace",
    activity: "/$workspace/activity",
    tasks: "/$workspace/tasks",
    runs: "/$workspace/runs",
  },
  review: {
    translations: "/$workspace/review",
    suggestions: "/$workspace/review/suggestions",
    changes: "/$workspace/review/changes",
    "voice-rules": "/$workspace/review/voice-rules",
  },
  content: {
    documents: "/$workspace/content",
    languages: "/$workspace/content/languages",
  },
  context: {
    explorer: "/$workspace/context/explorer",
    terms: "/$workspace/context/terms",
    rules: "/$workspace/context/rules",
    voice: "/$workspace/context/voice",
    memory: "/$workspace/context/memory",
  },
  settings: {
    general: "/$workspace/settings",
    people: "/$workspace/settings/people",
    connections: "/$workspace/settings/connections",
    automations: "/$workspace/settings/automations",
    billing: "/$workspace/settings/billing",
  },
} as const satisfies Record<Place, Record<string, `/$workspace${string}`>>;

type Targets = typeof pageTargets;
export type PageTarget = { [P in Place]: Targets[P][keyof Targets[P]] }[Place];

/** The address of a page, or of a place's first page. */
export function pageTarget(place: Place, tab?: string): PageTarget {
  const pages = pageTargets[place] as Record<string, PageTarget>;
  return (tab !== undefined && pages[tab]) || Object.values(pages)[0];
}

/** The place and page a path is on. Empty on a page outside the places. */
export function pageFromPath(pathname: string, workspace: string): { place?: Place; tab?: string } {
  const [head = "", next = ""] = pathname.slice(`/${workspace}`.length).split("/").slice(1);
  switch (head) {
    case "":
      return { place: "home", tab: "overview" };
    case "activity":
    case "tasks":
    case "runs":
      return { place: "home", tab: head };
    case "review":
      return { place: "review", tab: next || "translations" };
    case "content":
      return { place: "content", tab: next || "documents" };
    // A document. Its address names the project and stream before the item.
    case "p":
      return { place: "content", tab: "documents" };
    case "context":
      // The scan drafts a voice profile, and Voice is where it is started.
      return { place: "context", tab: next === "scan" ? "voice" : next || "explorer" };
    case "settings":
      // The archive is a page of General.
      return { place: "settings", tab: next === "archived" ? "general" : next || "general" };
    default:
      return {};
  }
}
