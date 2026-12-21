import { describe, it, expect } from "vite-plus/test";
import ctrlConfig from "../neokapi-i18n.config.json" with { type: "json" };
import appConfig from "../../../packages/app/neokapi-i18n.config.json" with { type: "json" };

// ctrl renders the shared app components. A key hashes the resolved JSX path,
// so a componentMap entry that differs from the app's gives ctrl keys its
// catalog never holds, and those strings show the source language.
describe("ctrl extract config", () => {
  it("holds the app's componentMap", () => {
    expect(ctrlConfig.componentMap).toEqual(appConfig.componentMap);
  });

  it("names no render-location map", () => {
    expect("renderLocations" in ctrlConfig).toBe(false);
  });
});
