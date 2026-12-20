import { routePattern } from "../lib/routePattern";

describe("routePattern", () => {
  it("names a screen by its route, groups left out", () => {
    expect(routePattern(["(tabs)", "(home)", "[ws]", "[project]"])).toBe("[ws]/[project]");
    expect(routePattern(["[ws]", "[project]", "[locale]"])).toBe("[ws]/[project]/[locale]");
    expect(routePattern(["(tabs)", "review"])).toBe("review");
    expect(routePattern([])).toBe("");
  });
});
