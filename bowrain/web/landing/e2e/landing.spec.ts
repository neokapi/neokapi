import { test, expect, type Page } from "@playwright/test";

// The page follows one sentence through the loop and converts on one link.
// Both break without failing anything else: a reordered import tells the story
// out of order, and a refactor that moves the capture off the click path drops
// every conversion.

/** Every section carries an id, in reading order, so a CTA attributes to it. */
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

test.describe("the prices", () => {
  // A browser in English on a computer in Norway.
  test.use({ locale: "en-GB", timezoneId: "Europe/Oslo" });

  test("show a private person the price with the VAT of their country", async ({ page }) => {
    await page.goto("/");
    const pricing = page.locator("#pricing");
    await expect(pricing).toContainText("$20");
    await expect(pricing).toContainText("plus VAT where it applies");

    await pricing.getByText("Private persons").click();
    await expect(pricing.getByLabel("Country")).toHaveValue("NO");
    await expect(pricing).toContainText("$25");
    await expect(pricing).toContainText("with 25% VAT (Norway)");

    await pricing.getByLabel("Country").selectOption({ label: "Germany" });
    await expect(pricing).toContainText("$23.80");

    await pricing.getByText("Companies").click();
    await expect(pricing).toContainText("$20");
    await expect(pricing.getByLabel("Country")).toHaveCount(0);
  });
});

test.describe("signup attribution", () => {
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
