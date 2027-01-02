import { test, expect, type Page } from "@playwright/test";

// The page follows one sentence through the loop and leads to the app with one
// link. Both break without failing anything else: a reordered import tells the
// story out of order, and a link can lose the campaign that it came from.

/** Every section has an id, in reading order, for the links in the bar at the top. */
const SECTIONS = ["hero", "loop", "apps", "sources", "open-source", "pricing"];

/**
 * Collect the app-host URLs the page tries to open, and stop them: following
 * one would leave the page under test. Document requests only: the identity
 * probe in useAuthStatus hits the same host on mount and is not a conversion.
 */
async function blockAppNavigation(page: Page): Promise<string[]> {
  const attempted: string[] = [];
  await page.route("**://app.bowrain.cloud/**", (route) => {
    if (route.request().resourceType() === "document") attempted.push(route.request().url());
    return route.abort();
  });
  return attempted;
}

test.describe("the page", () => {
  test("tells its sections in order, and every section carries an id", async ({ page }) => {
    await page.goto("/");
    const order = await page.$$eval("section", (nodes) => nodes.map((n) => n.id));
    expect(order).toEqual(SECTIONS);
  });

  test("the nav anchors resolve to sections that exist", async ({ page }) => {
    await page.goto("/");
    const hrefs = await page.$$eval("nav a[href^='#'], #hero a[href^='#']", (nodes) =>
      nodes.map((n) => n.getAttribute("href")!).filter((h) => h !== "#"),
    );
    expect(hrefs.length).toBeGreaterThan(0);
    for (const href of new Set(hrefs)) {
      await expect(page.locator(`section${href}`)).toHaveCount(1);
    }
  });

  test("opens at the section in the address", async ({ page }) => {
    for (const width of [390, 1280]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("about:blank");
      await page.goto("/#pricing");
      await expect(page.locator("#pricing h2")).toBeInViewport();
      await expect(page.locator("#pricing .reveal").first()).toHaveClass(/is-visible/);
    }
  });

  test("shows the sentence on its page in the hero, with the word marked", async ({ page }) => {
    await page.goto("/");
    const line = page.locator("#hero [data-block-id='invoices']");
    await expect(line).toHaveText("Login to see your invoices, then download them.");
    await expect(line.locator("mark")).toHaveText("Login");
  });

  test("follows the sentence from draft to translation to the next draft", async ({ page }) => {
    await page.goto("/");
    const moments = page.locator("#loop > div > ol > li");
    await expect(moments).toHaveCount(5);
    await expect(moments.nth(0).locator("mark")).toHaveText("Login");
    await expect(moments.nth(1).locator("mark")).toHaveText("Login");
    await expect(moments.nth(1)).toContainText("Keep");
    await expect(moments.nth(2).locator("ins")).toHaveText(["Sign in", "Sign in", "Sign in"]);
    await expect(moments.nth(3).locator("mark")).toHaveText("Logg på");
    await expect(moments.nth(3)).toContainText("Approve");
    await expect(moments.nth(4).locator("mark")).toHaveText("Sign in");
  });

  /** Scrolls until the phone of the fourth moment has its centre at a share of the window. */
  async function phoneAt(page: Page, share: number) {
    const card = page.locator("#loop > div > ol > li").nth(3).locator(".swipe-card");
    await card.evaluate((el, at) => {
      const { top, height } = el.closest("[data-swipe-phone]")!.getBoundingClientRect();
      window.scrollBy({ top: top + height / 2 - window.innerHeight * at, behavior: "instant" });
    }, share);
    return card;
  }

  test("turns the card from reject to approve while the page scrolls", async ({ page }) => {
    await page.goto("/");
    for (const { share, seen, hidden } of [
      { share: 0.8, seen: "Reject", hidden: "Approve" },
      { share: 0.45, seen: "Approve", hidden: "Reject" },
    ]) {
      const card = await phoneAt(page, share);
      await expect(card.getByText(seen, { exact: true })).toHaveCSS("opacity", "1");
      await expect(card.getByText(hidden, { exact: true })).toHaveCSS("opacity", "0");
    }
  });

  test("shows the approved card to somebody who asked for less motion", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto("/");
    const card = await phoneAt(page, 0.8);
    await expect(card.getByText("Approve", { exact: true })).toHaveCSS("opacity", "1");
    await expect(card.getByText("Reject", { exact: true })).toHaveCSS("opacity", "0");
  });

  test("fits a phone without scrolling sideways", async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 800 });
    await page.goto("/");
    const [content, viewport] = await page.evaluate(() => [
      document.documentElement.scrollWidth,
      window.innerWidth,
    ]);
    expect(content).toBeLessThanOrEqual(viewport);
  });
});

// A browser in English, on computers in two countries.
for (const { place, timezoneId, vat } of [
  {
    place: "Norway",
    timezoneId: "Europe/Oslo",
    vat: ["without VAT, $11.25 with 25% VAT (Norway)", "without VAT, $61.25 with 25% VAT (Norway)"],
  },
  {
    place: "New York",
    timezoneId: "America/New_York",
    vat: Array(2).fill("plus VAT where it applies"),
  },
]) {
  test.describe(`the price in ${place}`, () => {
    test.use({ locale: "en-GB", timezoneId });

    test("is the same for everybody, with a line about VAT", async ({ page }) => {
      await page.goto("/");
      const pricing = page.locator("#pricing");
      await expect(pricing.getByText("$9", { exact: true })).toBeVisible();
      await expect(pricing.getByText("$49", { exact: true })).toBeVisible();
      await expect(pricing.getByText("a month for each workspace", { exact: true })).toHaveCount(2);
      await expect(pricing.getByText(/VAT (where it applies|\(.+\))$/)).toHaveText(vat);
      await expect(pricing.getByRole("radio")).toHaveCount(0);
      await expect(pricing.getByRole("combobox")).toHaveCount(0);
    });
  });
}

// The page has no consent banner, and the privacy policy says why: it stores
// nothing that the visitor did not choose, and no script counts visits.
test.describe("a first visit", () => {
  // Libraries that count visits send nothing from a browser that says a script
  // drives it, so this one does not.
  test.use({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0.0.0 Safari/537.36" });

  for (const path of ["/", "/privacy.html"]) {
    test(`stores nothing and contacts no other service at ${path}`, async ({ page, context }) => {
      await page.addInitScript(() => {
        Object.defineProperty(Navigator.prototype, "webdriver", { get: () => false });
        Object.defineProperty(Navigator.prototype, "userAgentData", { get: () => undefined });
      });
      const others: string[] = [];
      await page.route(
        (url) => url.hostname !== "localhost",
        (route) => {
          others.push(route.request().url());
          return route.abort();
        },
      );
      await page.goto(path);
      await page.mouse.wheel(0, 4000);
      await page.locator("h2").last().scrollIntoViewIfNeeded();
      // Such a library sends its events together, some seconds after the page opens.
      await page.waitForTimeout(5_000);

      expect(others).toEqual([]);
      expect(await context.cookies()).toEqual([]);
      const stored = () => [...Object.keys(localStorage), ...Object.keys(sessionStorage)];
      expect(await page.evaluate(stored)).toEqual([]);
    });
  }
});

test.describe("links to the app", () => {
  test("carries inbound utm parameters across to the app", async ({ page }) => {
    const attempted = await blockAppNavigation(page);
    await page.goto("/?utm_source=newsletter&utm_campaign=r13&ref=ignored");

    await page.locator("#hero a[href^='https://app.bowrain.cloud']").first().click();
    await expect.poll(() => attempted.length).toBeGreaterThan(0);

    const url = new URL(attempted[0]);
    expect(url.searchParams.get("utm_source")).toBe("newsletter");
    expect(url.searchParams.get("utm_campaign")).toBe("r13");
    // Only utm_* is forwarded; arbitrary inbound query is not.
    expect(url.searchParams.get("ref")).toBeNull();
  });

  test("stamps a default source when the visitor arrived without one", async ({ page }) => {
    const attempted = await blockAppNavigation(page);
    await page.goto("/");

    await page.locator("#pricing a[href^='https://app.bowrain.cloud']").first().click();
    await expect.poll(() => attempted.length).toBeGreaterThan(0);
    expect(new URL(attempted[0]).searchParams.get("utm_source")).toBe("bowrain-landing");
  });
});

test("somebody who is signed in to the app gets a link back to it", async ({ page, context }) => {
  await context.addCookies([{ name: "bowrain_signed_in", value: "1", url: "http://localhost" }]);
  await page.route("**/api/v1/auth/whoami", (route) =>
    route.fulfill({
      headers: {
        "access-control-allow-origin": new URL(page.url()).origin,
        "access-control-allow-credentials": "true",
      },
      json: { authenticated: true, name: "Kari", email: "kari@example.com", avatar_url: "" },
    }),
  );
  const asked = page.waitForRequest("**/api/v1/auth/whoami");
  await page.goto("/");
  await asked;
  await expect(page.getByRole("link", { name: "Go to app" }).first()).toBeVisible();
});
