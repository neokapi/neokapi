// @vitest-environment jsdom
import { beforeAll, beforeEach, describe, expect, it } from "vite-plus/test";
import { forwardCampaign } from "./appLinks";

function link(href: string): HTMLAnchorElement {
  const anchor = document.createElement("a");
  anchor.href = href;
  document.body.append(anchor);
  return anchor;
}

/** Selects the link without letting jsdom attempt the navigation. Returns where it leads. */
function follow(anchor: HTMLAnchorElement): URL {
  const event = new MouseEvent("click", { bubbles: true, cancelable: true });
  anchor.addEventListener("click", (e) => e.preventDefault(), { once: true });
  anchor.dispatchEvent(event);
  return new URL(anchor.href);
}

describe("links to the app", () => {
  // The listener is installed once per page load.
  beforeAll(forwardCampaign);

  beforeEach(() => {
    document.body.replaceChildren();
    window.history.replaceState({}, "", "/");
  });

  it("get the campaign parameters of the page, and no other parameter", () => {
    window.history.replaceState({}, "", "/?utm_source=newsletter&utm_campaign=r13&ref=ignored");

    const opened = follow(link("https://app.bowrain.cloud/signup"));

    expect(opened.searchParams.get("utm_source")).toBe("newsletter");
    expect(opened.searchParams.get("utm_campaign")).toBe("r13");
    expect(opened.searchParams.get("ref")).toBeNull();
  });

  it("get this site as their source when the page has none", () => {
    const opened = follow(link("https://app.bowrain.cloud/signup"));

    expect(opened.searchParams.get("utm_source")).toBe("bowrain-landing");
  });

  it("keep a source of their own", () => {
    window.history.replaceState({}, "", "/?utm_source=newsletter");

    const opened = follow(link("https://app.bowrain.cloud/signup?utm_source=partner"));

    expect(opened.searchParams.get("utm_source")).toBe("partner");
  });

  it("leave links to other places alone", () => {
    window.history.replaceState({}, "", "/?utm_source=newsletter");

    expect(follow(link("https://github.com/neokapi/neokapi")).search).toBe("");
    expect(follow(link("#how")).searchParams.get("utm_source")).toBe("newsletter");
  });
});
