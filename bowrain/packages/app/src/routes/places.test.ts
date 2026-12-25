import { describe, it, expect } from "vite-plus/test";
import { places, type Place } from "@neokapi/ui";
import { pageFromPath, pageTarget, pageTargets } from "./places";

const drawn = places().flatMap((p) => p.tabs.map((tab): [Place, string] => [p.id, tab.id]));

describe("the pages of the places", () => {
  it("offers at most five tabs in a place", () => {
    for (const place of places()) {
      expect(place.tabs.length, place.id).toBeLessThanOrEqual(5);
    }
  });

  it("draws a tab for every address, and an address for every tab", () => {
    const addressed = Object.entries(pageTargets).flatMap(([place, tabs]) =>
      Object.keys(tabs).map((tab) => `${place}/${tab}`),
    );
    expect(drawn.map(([place, tab]) => `${place}/${tab}`).sort()).toEqual(addressed.sort());
  });

  it.each(drawn)("lights %s/%s on its own address", (place, tab) => {
    const path = pageTarget(place, tab).replace("$workspace", "acme");
    expect(pageFromPath(path, "acme")).toEqual({ place, tab });
  });

  it("opens a place on its first page", () => {
    expect(pageTarget("review")).toBe("/$workspace/review");
    expect(pageTarget("context")).toBe("/$workspace/context/explorer");
    // A page the place no longer has.
    expect(pageTarget("context", "profiles")).toBe("/$workspace/context/explorer");
  });
});

describe("pageFromPath", () => {
  it.each([
    ["/acme/", "home", "overview"],
    ["/acme/activity/e-1", "home", "overview"],
    ["/acme/activity/e-1/led-to", "home", "overview"],
    ["/acme/runs/run-1", "home", "overview"],
    ["/acme/review", "review", "queue"],
    ["/acme/p/proj-1/s/main/at/docs/review.md", "content", "documents"],
    ["/acme/context/terms/c-1", "context", "terms"],
    ["/acme/context/explorer/pinned", "context", "explorer"],
    ["/acme/context/voice/applies/fr", "context", "voice"],
    ["/acme/context/scan/job-1", "context", "voice"],
    ["/acme/settings/archived", "settings", "general"],
    ["/acme/settings/people/audit-log", "settings", "people"],
    ["/acme/settings/connections/assistant", "settings", "connections"],
  ])("keeps the tab lit below it: %s", (path, place, tab) => {
    expect(pageFromPath(path, "acme")).toEqual({ place, tab });
  });

  it("lights nothing on a page outside the places", () => {
    expect(pageFromPath("/acme/user-settings", "acme")).toEqual({});
  });

  it("reads past a workspace named like a place", () => {
    expect(pageFromPath("/review/content", "review")).toEqual({
      place: "content",
      tab: "documents",
    });
  });
});
