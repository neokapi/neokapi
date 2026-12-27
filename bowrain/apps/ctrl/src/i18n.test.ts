import { __t, setTranslations } from "@neokapi/i18n-react/runtime";
import { afterEach, describe, expect, it, vi } from "vitest";
import { applyStoredLocale } from "./i18n";

describe("applyStoredLocale", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    localStorage.clear();
    setTranslations("en", {});
  });

  it("loads a changed file that the browser has in its cache", async () => {
    // The file has the same name in every deployment, and the CDN sends it with
    // a header that keeps it in the browser for a year.
    const server = { key: "Kunder" };
    let kept: string | undefined;
    vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => {
      if (kept === undefined || init?.cache === "no-cache") kept = JSON.stringify(server);
      return new Response(kept);
    });
    localStorage.setItem("bowrain.ui-locale", "nb");
    await applyStoredLocale();
    server.key = "Kundeliste";
    await applyStoredLocale();
    expect(__t("key", "Customers")).toBe("Kundeliste");
  });

  it("ends after a short time when the file takes too long", async () => {
    vi.stubGlobal("fetch", () => new Promise(() => {}));
    localStorage.setItem("bowrain.ui-locale", "nb");
    await applyStoredLocale();
    expect(__t("key", "Customers")).toBe("Customers");
  });

  it("keeps the English texts when the file does not load", async () => {
    vi.stubGlobal("fetch", async () => new Response("<Error/>", { status: 403 }));
    localStorage.setItem("bowrain.ui-locale", "nb");
    await applyStoredLocale();
    expect(__t("key", "Customers")).toBe("Customers");
  });
});
