import { test, expect } from "@playwright/test";

// The terms and the privacy policy. Stripe, app stores and people open them by
// their address, so a direct request has to return the text of the page itself.

const PAGES = [
  { path: "/terms", title: "Terms of service", section: "withdrawal" },
  { path: "/privacy", title: "Privacy policy", section: "recipients" },
];

for (const { path, title, section } of PAGES) {
  test.describe(path, () => {
    test("returns its text without a script", async ({ request }) => {
      const body = await (await request.get(path)).text();
      expect(body).toContain(`<h1>${title}</h1>`);
      expect(body).toContain(`id="${section}"`);
      expect(body).toContain(`<link rel="canonical" href="https://bowrain.cloud${path}" />`);
      expect(body).not.toContain("hreflang");
    });

    test("opens with and without a slash at the end, at a section", async ({ page }) => {
      for (const address of [path, `${path}/`]) {
        await page.goto("about:blank");
        await page.goto(`${address}#${section}`);
        await expect(page).toHaveTitle(`${title} | Bowrain`);
        await expect(page.locator(`#${section}`)).toBeInViewport();
        await expect(page.getByRole("contentinfo")).toBeAttached();
      }
    });

    test("opens from the footer of the front page", async ({ page }) => {
      await page.goto("/");
      const name = path === "/terms" ? "Terms" : "Privacy";
      await page.getByRole("contentinfo").getByRole("link", { name, exact: true }).click();
      await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible();
    });

    test("fits a phone without scrolling sideways", async ({ page }) => {
      await page.setViewportSize({ width: 360, height: 800 });
      await page.goto(path);
      await expect(page.getByRole("contentinfo")).toBeAttached();
      const [content, viewport] = await page.evaluate(() => [
        document.documentElement.scrollWidth,
        window.innerWidth,
      ]);
      expect(content).toBeLessThanOrEqual(viewport);
    });

    test("prints black on white without the bars, also from the dark mode", async ({ page }) => {
      await page.goto(`${path}?mode=dark`);
      await expect(page.locator("html")).toHaveClass(/dark/);
      const text = page.locator("article p").nth(1);
      await expect(text).not.toHaveCSS("color", "rgb(0, 0, 0)");

      await page.emulateMedia({ media: "print" });
      await expect(page.getByRole("contentinfo")).toBeHidden();
      await expect(page.locator("#nav")).toBeHidden();
      await expect(page.locator("body")).toHaveCSS("background-color", "rgb(255, 255, 255)");
      await expect(page.locator("article h2").first()).toHaveCSS("color", "rgb(0, 0, 0)");
    });
  });
}

test("the bar at the top leads back to the sections of the front page", async ({ page }) => {
  await page.goto("/terms");
  await page.getByRole("navigation").getByRole("link", { name: "Pricing" }).click();
  await expect(page.locator("#pricing h2")).toBeInViewport();
});
